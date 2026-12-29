package slot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"

	"github.com/zach-short/wk/internal/disk"
)

// cpuFile has the same constraint on its name as checkoutLimitsFile.
const cpuFile = "cpu.conf"

const maxNiceness = 19

// normalPressure is the highest memory pressure level at which wk still starts runs.
const normalPressure = 1

type cpuRule struct {
	maxBusy  float64
	niceness int
	cores    map[string]float64
}

// coresOf is 1 for a class the file does not give.
func (r *cpuRule) coresOf(class string) float64 {
	if c, ok := r.cores[class]; ok {
		return c
	}
	return 1
}

// loadCPURule gives no rule and no error when there is no file.
func loadCPURule(home string, m Machine) (*cpuRule, error) {
	path := filepath.Join(home, cpuFile)
	var raw struct {
		MaxBusy  float64 `toml:"max_busy_cores"`
		Niceness int     `toml:"niceness"`
		Slots    map[string]struct {
			Cores *float64 `toml:"cores"`
		} `toml:"slots"`
	}
	md, err := toml.DecodeFile(path, &raw)
	if errors.Is(err, fs.ErrNotExist) {
		err = danglingLink(path)
		if err == nil {
			return nil, nil
		}
	}
	if err == nil {
		err = unknownKeys(&md)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	rule := &cpuRule{maxBusy: raw.MaxBusy, niceness: raw.Niceness, cores: map[string]float64{}}
	for name, class := range raw.Slots {
		if _, ok := m.Classes[name]; !ok {
			return nil, fmt.Errorf("%s: slots.%s: no such class in %s", path, name, machineFile)
		}
		if class.Cores != nil {
			rule.cores[name] = *class.Cores
		}
	}
	if err := rule.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rule, nil
}

func (r *cpuRule) validate() error {
	if !positive(r.maxBusy) {
		return errors.New("max_busy_cores must be a number above 0")
	}
	if r.niceness < 0 || r.niceness > maxNiceness {
		return fmt.Errorf("niceness %d must be 0 to %d", r.niceness, maxNiceness)
	}
	for name, cores := range r.cores {
		if !positive(cores) {
			return fmt.Errorf("slots.%s.cores must be a number above 0", name)
		}
	}
	return nil
}

func positive(f float64) bool { return f > 0 && !math.IsInf(f, 1) }

type cpuGate struct {
	home     string
	machine  Machine
	busy     func() (float64, error)
	pressure func() (int, error)
	now      func() time.Time
	// record shares a reading with later passes. A query leaves it unset.
	record bool
}

// machineSeen is what one pass read of the whole Mac. It is read before the class's lock is taken,
// because the CPU reading can take a second.
type machineSeen struct {
	read        bool
	busy        float64
	busyErr     error
	pressure    int
	pressureErr error
}

func (g *cpuGate) observe() machineSeen {
	var seen machineSeen
	if g == nil {
		return seen
	}
	if g.ruled() {
		seen.read = true
		seen.busy, seen.busyErr = g.busyNow()
		seen.pressure, seen.pressureErr = g.pressure()
	}
	return seen
}

// ruled reports whether cpu.conf is there, readable or not.
func (g *cpuGate) ruled() bool {
	_, err := os.Lstat(filepath.Join(g.home, cpuFile))
	return err == nil
}

func (g *cpuGate) coresHeldOutside(class string, rule *cpuRule) (float64, error) {
	var cores float64
	for _, name := range g.machine.classNames() {
		if name == class {
			continue
		}
		holders, err := newQueue(g.machine, name, nil).recordedHolders()
		if err != nil {
			return 0, err
		}
		cores += float64(len(holders)) * rule.coresOf(name)
	}
	return cores, nil
}

// recordedHolders takes and probes no lock, so a stopped or hung run of this class holds nobody
// else up. It goes by the place files, which can be a write behind the locks.
func (q queue) recordedHolders() ([]record, error) {
	indices, err := q.placeIndices()
	if err != nil {
		return nil, err
	}
	var holders []record
	for _, i := range indices {
		data, err := os.ReadFile(q.placePath(i))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var rec record
		// A file read half-written counts as nothing for this one pass.
		if json.Unmarshal(data, &rec) == nil && (rec.writerAlive() || rec.commandAlive()) {
			holders = append(holders, rec)
		}
	}
	return holders, nil
}

// writerAlive is false for a pid that was given again to a process younger than the record.
func (rec record) writerAlive() bool {
	owner, ok := disk.OwnerOf(rec.PID)
	return ok && !owner.Start.After(rec.Start)
}

// cpuState is what a waiter prints when the CPU rule holds it back.
type cpuState struct {
	cpuLow       bool
	busyNow      float64
	coresHeld    float64
	coresOwn     float64
	maxBusy      float64
	pressureHigh bool
}

// cpuBlocker lets a class with nothing running start a run whatever the CPU does, so work outside
// wk cannot stop every run. The class's admit lock lets only one pass at a time take that
// exception. Under memory pressure only a Mac on which wk runs nothing gets one.
func (q queue) cpuBlocker(seen machineSeen, st *waitState) blocker {
	if q.cpu == nil {
		return ""
	}
	rule, err := loadCPURule(q.cpu.home, q.cpu.machine)
	st.cpuChecked, st.cpuRuleErr = true, err
	if rule == nil {
		return ""
	}
	st.niceness = rule.niceness
	// The file can appear after this pass looked at the machine.
	if !seen.read {
		seen = q.cpu.observe()
	}
	st.cpuErr = errors.Join(seen.busyErr, seen.pressureErr)
	others, err := q.cpu.coresHeldOutside(q.class, rule)
	if err != nil {
		st.cpuErr = err
		return ""
	}
	if seen.pressure > normalPressure && (len(st.holders) > 0 || others > 0) {
		st.cpuState = cpuState{pressureHigh: true}
		return blockedByMemory
	}
	if len(st.holders) == 0 || seen.busyErr != nil {
		return ""
	}
	own := rule.coresOf(q.class)
	held := others + float64(len(st.holders))*own
	if max(seen.busy, held)+own <= rule.maxBusy {
		return ""
	}
	st.cpuState = cpuState{cpuLow: true, busyNow: seen.busy, coresHeld: held, coresOwn: own, maxBusy: rule.maxBusy}
	return blockedByCPU
}

// lowerPriority changes wk run itself, which the command and all it starts inherit from their
// first instruction. It never raises a priority.
func lowerPriority(niceness int) error {
	if niceness == 0 {
		return nil
	}
	current, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil || current >= niceness {
		return err
	}
	return unix.Setpriority(unix.PRIO_PROCESS, 0, niceness)
}
