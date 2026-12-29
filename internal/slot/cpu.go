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

type cpuRule struct {
	maxLoad  float64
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
		MaxLoad  float64 `toml:"max_load"`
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
	rule := &cpuRule{maxLoad: raw.MaxLoad, niceness: raw.Niceness, cores: map[string]float64{}}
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
	if !positive(r.maxLoad) {
		return errors.New("max_load must be a number above 0")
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
	home    string
	machine Machine
	load    func() (float64, error)
	now     func() time.Time
	// record keeps this load reading for the next estimate. A query leaves it unset.
	record bool
}

// loadSeen is the load one pass read. Every pass reads it, so that a reading old enough to
// estimate from is there when a place comes free. The rest of the rule is read only by a pass that
// has a place free for it: it costs too much for every waiter on every pass.
type loadSeen struct {
	read bool
	now  float64
	err  error
}

func (g *cpuGate) observe() loadSeen {
	var seen loadSeen
	if g == nil {
		return seen
	}
	if _, err := os.Lstat(filepath.Join(g.home, cpuFile)); err == nil {
		seen.read = true
		seen.now, seen.err = g.loadNow()
	}
	return seen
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
	cpuLow    bool
	loadNow   float64
	coresHeld float64
	coresOwn  float64
	maxLoad   float64
}

// cpuBlocker lets a class with nothing running start a run whatever the load, so work outside wk
// cannot stop every run. The class's admit lock lets only one pass at a time take that exception.
func (q queue) cpuBlocker(load loadSeen, st *waitState) blocker {
	if q.cpu == nil {
		return ""
	}
	rule, err := loadCPURule(q.cpu.home, q.cpu.machine)
	st.cpuChecked, st.cpuRuleErr = true, err
	if rule == nil {
		return ""
	}
	st.niceness = rule.niceness
	// The file can appear after this pass looked at the load.
	if !load.read {
		load = q.cpu.observe()
	}
	if load.err != nil {
		st.cpuErr = load.err
		return ""
	}
	if len(st.holders) == 0 {
		return ""
	}
	others, err := q.cpu.coresHeldOutside(q.class, rule)
	if err != nil {
		st.cpuErr = err
		return ""
	}
	own := rule.coresOf(q.class)
	held := others + float64(len(st.holders))*own
	if max(load.now, held)+own <= rule.maxLoad {
		return ""
	}
	st.cpuState = cpuState{cpuLow: true, loadNow: load.now, coresHeld: held, coresOwn: own, maxLoad: rule.maxLoad}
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
