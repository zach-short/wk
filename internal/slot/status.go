package slot

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Status is what `wk slots` prints (SB-18). Its JSON is the document `wk slots --json` gives
// the live proof's sampler.
type Status struct {
	MachineFile string        `json:"machine_file"`
	Found       bool          `json:"found"`
	Dir         string        `json:"dir"`
	Order       string        `json:"order"`
	Now         time.Time     `json:"now"`
	LimitsError string        `json:"limits_error,omitempty"`
	CPUError    string        `json:"cpu_error,omitempty"`
	Classes     []ClassStatus `json:"classes"`
	Missed      LogSummary    `json:"missed"`
	Errors      LogSummary    `json:"errors"`
	Machine     MachineNow    `json:"machine"`
}

// MachineNow is what the whole Mac does at this moment, whoever started it. A reading that
// failed is null.
type MachineNow struct {
	Cores          int      `json:"cores"`
	BusyCores      *float64 `json:"busy_cores"`
	MemoryPressure *int     `json:"memory_pressure"` // 1 normal, 2 warning, 4 critical
	FreeMB         *int     `json:"free_mb"`
}

type ClassStatus struct {
	Name     string        `json:"name"`
	Capacity int           `json:"capacity"`
	Places   []PlaceStatus `json:"places"`
	Waiters  []Occupant    `json:"waiters"`
	LastRuns []RunRecord   `json:"last_runs"`

	OnePerCheckout bool      `json:"one_per_checkout"`
	NewRun         Admission `json:"new_run"`
}

type PlaceStatus struct {
	Index  int       `json:"index"`
	Holder *Occupant `json:"holder"`
}

type Occupant struct {
	PID       int       `json:"pid"`
	Workspace string    `json:"workspace"`
	Command   string    `json:"command"`
	Since     time.Time `json:"since"`
	Seconds   float64   `json:"seconds"`
	// Orphaned means the wk run that took the place is gone and its command, CommandPID, still
	// runs. PID stays that of the gone wk run, which is what wk stop takes.
	Orphaned   bool `json:"orphaned,omitempty"`
	CommandPID int  `json:"command_pid,omitempty"`
	// BlockedBy is set only for a waiter outside the queue.
	BlockedBy blocker `json:"blocked_by,omitempty"`
	checkout  string
}

type RunRecord struct {
	Time         time.Time `json:"time"`
	Class        string    `json:"class"`
	PID          int       `json:"pid"`
	Exit         string    `json:"exit"`
	WaitSeconds  float64   `json:"wait_seconds"`
	RunSeconds   float64   `json:"run_seconds"`
	Workspace    string    `json:"workspace"`
	Command      string    `json:"command"`
	Cached       bool      `json:"cached,omitempty"`
	SavedSeconds float64   `json:"saved_seconds,omitempty"`
	CPUSeconds   *float64  `json:"cpu_seconds,omitempty"`
	MaxRSSMB     *int      `json:"max_rss_mb,omitempty"`

	Blocked map[blocker]float64 `json:"blocked_seconds,omitempty"`
}

type LogSummary struct {
	Last24h int    `json:"last_24h"`
	Newest  string `json:"newest,omitempty"`
}

const lastRunsShown = 5

func ReadStatus(home string) (Status, error) {
	return readStatus(home, probes{memFree: vmStatFreeMB,
		cpu: cpuGate{busy: iostatBusy, pressure: memoryPressure, now: time.Now}})
}

func readStatus(home string, p probes) (Status, error) {
	m, found, err := LoadMachine(home)
	if err != nil {
		return Status{}, err
	}
	s := Status{MachineFile: machinePath(home), Found: found, Dir: m.Dir, Order: m.Order, Now: time.Now(), Classes: []ClassStatus{}}
	if m.LimitsErr != nil {
		s.LimitsError = m.LimitsErr.Error()
	}
	if _, err := loadCPURule(home, m); err != nil {
		s.CPUError = err.Error()
	}
	p.cpu.home, p.cpu.machine = home, m
	// A status keeps no reading on disk, so the header and every class share this one.
	p.cpu.busy = sync.OnceValues(p.cpu.busy)
	s.Machine = p.machineNow()
	disk := diskRefuses(home, p.diskFree)
	runs, err := readRuns(filepath.Join(m.Dir, runsLog))
	if err != nil {
		return Status{}, err
	}
	for _, name := range m.classNames() {
		cs, err := readClass(m, name, s.Now, p, disk)
		if err != nil {
			return Status{}, err
		}
		cs.LastRuns = lastRuns(runs, name)
		s.Classes = append(s.Classes, cs)
	}
	if s.Missed, err = summarizeLog(filepath.Join(m.Dir, "missed.log"), s.Now); err != nil {
		return Status{}, err
	}
	s.Errors, err = summarizeLog(filepath.Join(m.Dir, errorsLog), s.Now)
	return s, err
}

func (p probes) machineNow() MachineNow {
	now := MachineNow{Cores: runtime.NumCPU()}
	if busy, ok := p.cpu.shownBusy(); ok {
		now.BusyCores = &busy
	}
	if level, err := p.cpu.pressure(); err == nil {
		now.MemoryPressure = &level
	}
	if mb, err := p.memFree(); err == nil {
		now.FreeMB = &mb
	}
	return now
}

func (n MachineNow) text() string {
	busy, free, pressure := "not read", "not read", "not read"
	if n.BusyCores != nil {
		busy = fmt.Sprintf("%.1f of %d", *n.BusyCores, n.Cores)
	}
	if n.FreeMB != nil {
		free = fmt.Sprintf("%d MB", *n.FreeMB)
	}
	if n.MemoryPressure != nil {
		pressure = strconv.Itoa(*n.MemoryPressure)
	}
	return fmt.Sprintf("cores busy %s, memory free %s, pressure level %s", busy, free, pressure)
}

func readClass(m Machine, name string, now time.Time, p probes, disk func(string) bool) (ClassStatus, error) {
	q := newQueue(m, name, p.memFree)
	q.cpu = &p.cpu
	cs := ClassStatus{Name: name, Capacity: q.capacity, Places: make([]PlaceStatus, q.capacity), Waiters: []Occupant{},
		OnePerCheckout: q.onePerCheckout}
	for i := range cs.Places {
		cs.Places[i].Index = i
	}
	load := p.cpu.observe()
	if _, err := os.Stat(q.dir); errors.Is(err, fs.ErrNotExist) {
		cs.NewRun = q.admission(load, q.capacity, waitState{}, disk)
		return cs, nil
	}
	read := func() error {
		if err := q.fill(&cs, now); err != nil {
			return err
		}
		holders, waiters := q.records(cs)
		cs.NewRun = q.admission(load, q.capacity-len(holders), waitState{holders: holders, standing: q.standing("", holders, waiters)}, disk)
		return nil
	}
	// No run has asked for a place where there is no admit.lock, and taking it would create it.
	locked := q.withAdmit
	if _, err := os.Stat(q.admitPath()); errors.Is(err, fs.ErrNotExist) {
		locked = func(fn func() error) error { return fn() }
	}
	if err := locked(read); err != nil {
		return cs, err
	}
	return cs, q.listSameRunWaiters(&cs, now)
}

// records reads again what fill found held, with the checkout each one belongs to.
func (q queue) records(cs ClassStatus) (holders, waiters []record) {
	for _, p := range cs.Places {
		if p.Holder != nil {
			holders = append(holders, readHolder(q.placePath(p.Index)))
		}
	}
	for _, w := range cs.Waiters {
		waiters = append(waiters, record{PID: w.PID, Checkout: w.checkout, Start: w.Since})
	}
	return holders, waiters
}

func (q queue) fill(cs *ClassStatus, now time.Time) error {
	if err := q.fillPlaces(cs, now); err != nil {
		return err
	}
	tickets, err := q.tickets()
	for _, t := range tickets {
		held, lockErr := heldElsewhere(t.path)
		if lockErr != nil {
			return lockErr
		}
		if held {
			cs.Waiters = append(cs.Waiters, readRecord(t.path).occupant(now))
		}
	}
	return err
}

// fillPlaces adds a place above the capacity only while a run holds it.
func (q queue) fillPlaces(cs *ClassStatus, now time.Time) error {
	indices, err := q.placeIndices()
	if err != nil {
		return err
	}
	for _, i := range indices {
		held, err := heldElsewhere(q.placePath(i))
		if err != nil {
			return err
		}
		rec := readRecord(q.placePath(i))
		orphaned := !held && rec.commandAlive()
		if !held && !orphaned {
			continue
		}
		o := rec.occupant(now)
		if orphaned {
			o.Orphaned, o.CommandPID = true, rec.Child.PID
		}
		if i < q.capacity {
			cs.Places[i].Holder = &o
		} else {
			cs.Places = append(cs.Places, PlaceStatus{Index: i, Holder: &o})
		}
	}
	return nil
}

func heldElsewhere(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func (rec record) occupant(now time.Time) Occupant {
	seconds := now.Sub(rec.Start).Round(100 * time.Millisecond).Seconds()
	return Occupant{PID: rec.PID, Workspace: rec.Workspace, Command: rec.Command, Since: rec.Start, Seconds: seconds, checkout: rec.Checkout}
}

func readLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}

func readRuns(path string) ([]RunRecord, error) {
	lines, err := readLog(path)
	var runs []RunRecord
	for _, line := range lines {
		if rr, ok := parseRun(line); ok {
			runs = append(runs, rr)
		}
	}
	return runs, err
}

func parseRun(line string) (RunRecord, bool) {
	fields := strings.Split(line, "\t")
	at, err := time.Parse(logTimeLayout, fields[0])
	if err != nil {
		return RunRecord{}, false
	}
	rr := RunRecord{Time: at}
	for _, f := range fields[1:] {
		key, value, _ := strings.Cut(f, "=")
		rr.set(key, value)
	}
	return rr, rr.Class != ""
}

func (rr *RunRecord) set(key, value string) {
	switch key {
	case "class":
		rr.Class = value
	case "pid":
		rr.PID, _ = strconv.Atoi(value)
	case "exit":
		rr.Exit = value
	case "wait":
		rr.WaitSeconds = durationSeconds(value)
	case "run":
		rr.RunSeconds = durationSeconds(value)
	case "dir":
		rr.Workspace = value
	case "cmd":
		rr.Command = value
	case "blocked":
		rr.Blocked = parseBlocked(value)
	case "cached":
		rr.Cached = value == "1"
	case "saved":
		rr.SavedSeconds = durationSeconds(value)
	case "cpu":
		if d, err := time.ParseDuration(value); err == nil {
			s := d.Seconds()
			rr.CPUSeconds = &s
		}
	case "rss":
		if mb, err := strconv.Atoi(value); err == nil {
			rr.MaxRSSMB = &mb
		}
	}
}

func durationSeconds(s string) float64 {
	d, _ := time.ParseDuration(s)
	return d.Seconds()
}

func lastRuns(runs []RunRecord, class string) []RunRecord {
	out := []RunRecord{}
	for _, rr := range runs {
		if rr.Class == class {
			out = append(out, rr)
		}
	}
	return out[max(0, len(out)-lastRunsShown):]
}

func summarizeLog(path string, now time.Time) (LogSummary, error) {
	lines, err := readLog(path)
	var sum LogSummary
	for _, line := range lines {
		stamp, _, _ := strings.Cut(line, "\t")
		at, perr := time.Parse(logTimeLayout, stamp)
		if perr == nil && now.Sub(at) <= 24*time.Hour {
			sum.Last24h++
			sum.Newest = line
		}
	}
	return sum, err
}

func (s Status) Text() string {
	var b strings.Builder
	if !s.Found {
		fmt.Fprintf(&b, "no machine file at %s: every wk run runs unslotted\n", s.MachineFile)
	} else {
		fmt.Fprintf(&b, "machine file %s: places under %s, order %s\n", s.MachineFile, s.Dir, s.Order)
	}
	if s.LimitsError != "" {
		fmt.Fprintf(&b, "checkout limits not applied: %s\n", s.LimitsError)
	}
	if s.CPUError != "" {
		fmt.Fprintf(&b, "cpu rule not applied: %s\n", s.CPUError)
	}
	fmt.Fprintf(&b, "%s\n", s.Machine.text())
	for _, cs := range s.Classes {
		cs.text(&b)
	}
	fmt.Fprintf(&b, "missed.log: %s\n", s.Missed.text())
	fmt.Fprintf(&b, "errors.log: %s\n", s.Errors.text())
	return b.String()
}

func (cs ClassStatus) text(b *strings.Builder) {
	limit := ""
	if cs.OnePerCheckout {
		limit = ", at most one per checkout"
	}
	fmt.Fprintf(b, "%s: %s%s\n", cs.Name, plural(cs.Capacity, "place"), limit)
	for _, p := range cs.Places {
		holder := "free"
		if p.Holder != nil {
			holder = p.Holder.text("for")
		}
		fmt.Fprintf(b, "  %s place %d: %s\n", cs.Name, p.Index, holder)
	}
	for i, w := range cs.Waiters {
		fmt.Fprintf(b, "  %s waiter %d: %s\n", cs.Name, i+1, w.text("waiting"))
	}
	if len(cs.LastRuns) > 0 {
		fmt.Fprintf(b, "  last %s runs:\n", cs.Name)
	}
	for _, rr := range cs.LastRuns {
		fmt.Fprintf(b, "    %s exit %s, waited %.1fs, ran %.1fs, pid %d in %s: %s\n",
			rr.Time.Format(logTimeLayout), rr.Exit, rr.WaitSeconds, rr.RunSeconds, rr.PID, rr.Workspace, rr.Command)
	}
}

func (o Occupant) text(how string) string {
	if o.PID == 0 {
		return "an unknown run"
	}
	age := time.Duration(o.Seconds * float64(time.Second)).Round(time.Second)
	note := ""
	if o.BlockedBy != "" {
		note = fmt.Sprintf(" (%s)", o.BlockedBy)
	}
	if o.Orphaned {
		note = fmt.Sprintf("; its wk run is gone and its command, pid %d, still runs", o.CommandPID)
	}
	return fmt.Sprintf("pid %d in %s, %s, %s %s%s", o.PID, o.Workspace, o.Command, how, age, note)
}

func (l LogSummary) text() string {
	if l.Last24h == 0 {
		return "no lines in the last 24 hours"
	}
	return fmt.Sprintf("%s in the last 24 hours, newest: %s", plural(l.Last24h, "line"), l.Newest)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
