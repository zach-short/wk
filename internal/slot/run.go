package slot

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zach-short/wk/internal/disk"
	"github.com/zach-short/wk/internal/proctree"
)

// RunOptions is one `wk run`. The three descriptors are *os.File so os/exec hands them to the
// command as they are: any other io type makes it copy through a pipe, which changes buffering
// and can lose bytes at exit.
type RunOptions struct {
	Class                 string
	Trim                  []string
	Keep                  bool
	TrimAllowed           bool
	Dir                   string
	Home                  string
	Stdin, Stdout, Stderr *os.File
	Env                   []string
	MemFree               func() (mb int, err error)
	DiskMB                int                        // what the command may write; 0 means its class's reserve in disk.toml
	DiskFree              func() (mb int, err error) // nil means ask the volume
	Scratch               bool                       // give the command the scratch volume, or do not start it
	Receipt               string                     // file that gets one JSON object when the run ends; relative to Dir
	Busy                  func() (float64, error)    // the cores busy on the whole Mac; nil means ask iostat
	Pressure              func() (int, error)        // the memory pressure level; nil means ask the kernel
	Now                   func() time.Time           // dates CPU readings; nil means time.Now
	ScratchProbe          disk.ProbeCommand          // nil means this program does the test write on the scratch volume
	Reap                  bool                       // end what the command leaves running
	Processes             proctree.Host              // nil means the Mac's own process table
}

const (
	exitUsage         = 2
	exitTempFail      = 75
	exitNotExecutable = 126
	exitNotFound      = 127
	heldEnv           = "WK_SLOT_HELD"
	// SayStartEnv, set to any value, makes wk run write "starting <command>" just before the
	// command starts, on every path that starts it. The landing worker sets it on a slotted gate,
	// because a gate's own output can print any line wk run writes, but cannot remove one: a
	// timeout without the line is a command that never ran (row 16's A2). The command never sees
	// it, so a wk run inside the command stays quiet (SB-10).
	SayStartEnv = "WK_RUN_SAY_START"
	defaultPath = "/usr/bin:/bin"
)

type runner struct {
	opts      RunOptions
	argv      []string
	env       []string
	dir       string
	stderr    io.Writer
	slotsDir  string
	held      *place
	waited    time.Duration
	joined    time.Duration
	clock     waitClock
	memWarned bool
	cpuWarned bool
	cpuSaid   string
	niceness  int
	diskWarn  bool
	paused    bool
	saidHeld  bool

	limitsSaid string
	sayStart   bool
	space      *space
	cache      *gateCache
	leading    *sameRun

	sigs         chan os.Signal
	diedOf       syscall.Signal
	heldAPlace   bool
	startedChild bool
	signaled     bool
	cachedHit    bool
	ran          time.Duration
	usage        *usage
	waitedAtEnd  time.Duration
	own          ownership
}

func Run(opts RunOptions, argv []string) int {
	r := newRunner(opts, argv)
	if err := r.checkArgs(); err != nil {
		r.say("%v", err)
		return exitUsage
	}
	// Deferred past the receipt, so that a second signal cannot end wk run before it is written.
	defer func() { signal.Stop(r.sigs) }()
	r.removeReceipt()
	o := outcome{code: r.run(), signal: r.diedOf}
	r.writeReceipt(o)
	return o.exit()
}

// run returns the exit status. A run that a signal ended also leaves the signal in diedOf.
func (r *runner) run() int {
	path, code := r.resolve()
	if code != 0 {
		return code
	}
	if r.cache = r.cacheLookup(); r.cache != nil && r.cache.hit != nil {
		return r.cachedPass(r.cache.hit)
	}
	sigs := catchSignals()
	r.sigs = sigs
	if code, ended := r.joinSameRun(sigs); ended {
		return code
	}
	defer func() { r.leading.release() }()
	if code, ended := r.admit(sigs); ended {
		return code
	}
	// A drive can go away during a wait, so only a run that waited tests the write again.
	if code, ended := r.needScratch(r.paused); ended {
		r.release()
		return code
	}
	if err := lowerPriority(r.niceness); err != nil {
		r.warn("niceness not applied: " + err.Error())
	}
	if sig := pendingSignal(sigs); sig != 0 {
		r.release()
		o := signalOutcome(sig)
		r.logRun(o, 0)
		return r.endBy(o)
	}
	if r.sayStart {
		r.say("starting %s", formatCommand(r.argv))
	}
	return r.finish(r.runChild(path, sigs))
}

func newRunner(opts RunOptions, argv []string) *runner {
	r := &runner{opts: opts, argv: argv, env: opts.Env, dir: opts.Dir, stderr: io.Discard, own: newOwnership()}
	if opts.Stderr != nil {
		r.stderr = opts.Stderr
	}
	if r.env == nil {
		r.env = os.Environ()
	}
	v, _ := envValue(r.env, SayStartEnv)
	r.sayStart = v != ""
	r.env = slices.DeleteFunc(slices.Clone(r.env), func(kv string) bool { return strings.HasPrefix(kv, SayStartEnv+"=") })
	if abs, err := filepath.Abs(r.dir); err == nil {
		r.dir = abs
	}
	return r
}

func (r *runner) say(format string, args ...any) {
	_, _ = fmt.Fprintf(r.stderr, "wk run: "+format+"\n", args...)
}

func (r *runner) checkArgs() error {
	if len(r.argv) == 0 {
		return errors.New("no command to run")
	}
	return checkTrim(r.opts.Trim)
}

func (r *runner) resolve() (string, int) {
	name := r.argv[0]
	path, err := lookPath(name, r.dir, r.pathEnv())
	switch {
	case err == nil:
		return path, 0
	case errors.Is(err, fs.ErrNotExist) && !strings.Contains(name, "/"):
		r.say("%s: command not found", name)
		return "", exitNotFound
	case errors.Is(err, fs.ErrNotExist):
		r.say("%s: no such file or directory", name)
		return "", exitNotFound
	}
	r.say("%s: %v", name, err)
	return "", exitNotExecutable
}

func (r *runner) pathEnv() string {
	if p, ok := envValue(r.env, "PATH"); ok {
		return p
	}
	return defaultPath
}

func envValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v, true
		}
	}
	return "", false
}

func lookPath(name, dir, pathEnv string) (string, error) {
	if strings.Contains(name, "/") {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		return name, executable(name)
	}
	for _, d := range filepath.SplitList(pathEnv) {
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		if p := filepath.Join(d, name); executable(p) == nil {
			return p, nil
		}
	}
	return "", fs.ErrNotExist
}

func executable(path string) error {
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case fi.IsDir():
		return errors.New("is a directory")
	case unix.Access(path, unix.X_OK) != nil:
		return errors.New("permission denied")
	}
	return nil
}

// caught are the signals wk run takes over so that a stop of the run reaches the command (SB-7).
// SIGTSTP, SIGCONT, SIGTTIN, SIGTTOU and SIGWINCH stay at their defaults, so job control stops
// and continues both processes together.
var caught = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

func catchSignals() chan os.Signal {
	c := make(chan os.Signal, 16)
	for _, s := range caught {
		if !signal.Ignored(s) {
			signal.Notify(c, s)
		}
	}
	// Caught and dropped: a write to a closed stderr then fails instead of killing wk run while
	// its command runs on, and the command still starts with the default disposition.
	signal.Notify(c, syscall.SIGPIPE)
	return c
}

func (r *runner) admit(sigs <-chan os.Signal) (code int, ended bool) {
	if code, ended := r.needScratch(true); ended {
		return code, true
	}
	if r.nested() {
		return 0, false
	}
	if code, ended := r.openSpace(); ended {
		return code, true
	}
	if r.opts.Class == "" {
		return r.spaceOnly(0, sigs)
	}
	m, found, err := LoadMachine(r.opts.Home)
	switch {
	case err != nil:
		r.unslotted(defaultSlotsDir(r.opts.Home), err.Error())
		return r.spaceOnly(0, sigs)
	case !found:
		r.say("running unslotted: no machine file at %s", machinePath(r.opts.Home))
		return r.spaceOnly(0, sigs)
	}
	r.noteFault(m.Dir, "checkout limits", m.LimitsErr, &r.limitsSaid)
	maxWait := time.Duration(m.MaxWaitSeconds) * time.Second
	if _, ok := m.Classes[r.opts.Class]; !ok {
		r.unslotted(m.Dir, fmt.Sprintf("no class %q in %s", r.opts.Class, machinePath(r.opts.Home)))
		return r.spaceOnly(maxWait, sigs)
	}
	q := newQueue(m, r.opts.Class, r.memFree())
	q.reload = r.reloadMachine(m)
	q.cpu = &cpuGate{home: r.opts.Home, machine: m, busy: r.busy(), pressure: r.pressure(), now: r.now(), record: true}
	return r.queueUp(q, m.Dir, maxWait, sigs)
}

func (r *runner) reloadMachine(lastGood Machine) func() Machine {
	return func() Machine {
		m, _, err := LoadMachine(r.opts.Home)
		if _, hasClass := m.Classes[r.opts.Class]; err == nil && hasClass {
			lastGood = m
		}
		return lastGood
	}
}

// noteFault reports each new fault of an optional file once, however many passes read it.
func (r *runner) noteFault(dir, what string, err error, last *string) {
	said := ""
	if err != nil {
		said = what + " not applied: " + err.Error()
	}
	if said != "" && said != *last {
		r.say("%s", said)
		r.logError(dir, said)
	}
	*last = said
}

func (r *runner) nested() bool {
	v, _ := envValue(r.env, heldEnv)
	return v != ""
}

func (r *runner) queueUp(q queue, dir string, maxWait time.Duration, sigs <-chan os.Signal) (int, bool) {
	q.space = r.space
	r.slotsDir = dir
	p, end, err := r.wait(q, maxWait, sigs)
	switch {
	case err != nil:
		r.slotsDir = ""
		r.unslotted(dir, err.Error())
		return r.spaceOnly(maxWait, sigs)
	case end != nil:
		r.logRun(*end, 0)
		return r.endBy(*end), true
	}
	r.held, r.heldAPlace = p, true
	return 0, false
}

func (r *runner) endBy(o outcome) int {
	r.diedOf = o.signal
	return o.code
}

func (r *runner) memFree() func() (int, error) {
	if r.opts.MemFree != nil {
		return r.opts.MemFree
	}
	return vmStatFreeMB
}

func (r *runner) busy() func() (float64, error) {
	if r.opts.Busy != nil {
		return r.opts.Busy
	}
	return iostatBusy
}

func (r *runner) pressure() func() (int, error) {
	if r.opts.Pressure != nil {
		return r.opts.Pressure
	}
	return memoryPressure
}

func (r *runner) now() func() time.Time {
	if r.opts.Now != nil {
		return r.opts.Now
	}
	return time.Now
}

func (r *runner) wait(q queue, maxWait time.Duration, sigs <-chan os.Signal) (*place, *outcome, error) {
	if err := q.prepare(); err != nil {
		return nil, nil, err
	}
	rec := r.record()
	t, err := q.enqueue(rec)
	if err != nil {
		return nil, nil, err
	}
	defer t.cancel()
	start := time.Now()
	for pass := 0; ; pass++ {
		p, st, err := q.tryAdmit(t, rec)
		r.waited = time.Since(start)
		if err != nil {
			return nil, nil, err
		}
		r.noteBlocked(st, p != nil)
		r.noteFault(r.slotsDir, "checkout limits", st.limitsErr, &r.limitsSaid)
		if st.cpuChecked {
			r.noteFault(r.slotsDir, "cpu rule", st.cpuRuleErr, &r.cpuSaid)
		}
		r.notePass(q, st, pass, p != nil)
		if p != nil {
			r.niceness = st.niceness
			return p, nil, nil
		}
		if end := r.pause(q, st, start, maxWait, sigs); end != nil {
			return nil, end, nil
		}
	}
}

func (r *runner) noteBlocked(st waitState, admitted bool) {
	if admitted {
		r.clock.stop(time.Now())
		return
	}
	r.clock.blocked(time.Now(), st.waitsFor())
}

func (r *runner) notePass(q queue, st waitState, pass int, admitted bool) {
	switch {
	case admitted && pass > 0:
		r.say("took a %s place after %s", q.class, r.waited.Round(100*time.Millisecond))
	case !admitted && (pass == 0 || st.ownHolder != nil && !r.saidHeld):
		r.sayWaiting(q, st)
		r.saidHeld = st.ownHolder != nil
	}
	if st.memErr != nil && !r.memWarned {
		r.warn("slots.min_free_mb not applied: " + st.memErr.Error())
		r.memWarned = true
	}
	if st.cpuErr != nil && !r.cpuWarned {
		r.warn("cpu rule not applied: " + st.cpuErr.Error())
		r.cpuWarned = true
	}
	if st.diskErr != nil && !r.diskWarn {
		r.warn("disk space not reserved: " + st.diskErr.Error())
		r.diskWarn = true
	}
}

func (r *runner) record() record {
	return record{PID: os.Getpid(), Workspace: r.dir, Command: formatCommand(r.argv), Start: time.Now(),
		Checkout: checkoutOf(r.dir)}
}

func (r *runner) sayWaiting(q queue, st waitState) {
	if st.ownHolder != nil {
		r.say("waiting for a %s place: this checkout already holds a place, %s; one checkout holds at most one of %d",
			q.class, st.ownHolder.describe(time.Now()), q.capacity)
		return
	}
	if st.ownWaiting {
		r.say("waiting for a %s place: an earlier run from this checkout is waiting; one checkout holds at most one of %d",
			q.class, q.capacity)
		return
	}
	if st.diskLow {
		r.say("waiting for a %s place: %s; wk disk plan lists what can go", q.class, st.disk.Why(st.diskNeed))
		return
	}
	if st.memLow && st.reserveMB > 0 {
		r.say("waiting for a %s place: %d MB free less a %d MB reserve for %s under %d s old, under slots.min_free_mb %d",
			q.class, st.memMB, st.reserveMB, plural(st.young, q.class+" run"), int(reserveYoung.Seconds()), q.minFreeMB)
		return
	}
	if st.memLow {
		r.say("waiting for a %s place: %d MB free, under slots.min_free_mb %d", q.class, st.memMB, q.minFreeMB)
		return
	}
	if st.pressureHigh {
		r.say("waiting for a %s place: the kernel reports memory pressure and other wk runs hold places (%s)", q.class, cpuFile)
		return
	}
	if st.maxBusy > 0 {
		r.say("waiting for a %s place: %.1f cores busy now, %g held by wk runs, %g more for this run would pass max_busy_cores %g (%s)",
			q.class, st.busyNow, st.coresHeld, st.coresOwn, st.maxBusy, cpuFile)
		return
	}
	if st.ahead > 0 && st.free > 0 {
		r.say("waiting for a %s place: places are free; %s ahead of this run",
			q.class, plural(st.ahead, "earlier run"))
		return
	}
	by := ""
	if len(st.holders) > 0 {
		parts := make([]string, len(st.holders))
		for i, h := range st.holders {
			parts[i] = h.describe(time.Now())
		}
		by = " by " + strings.Join(parts, ", ")
	}
	r.say("waiting for a %s place: %d of %d held%s; %d ahead of this run", q.class, len(st.holders), q.capacity, by, st.ahead)
}

func (rec record) describe(now time.Time) string {
	if rec.PID == 0 {
		return "an unknown run"
	}
	return fmt.Sprintf("pid %d in %s (%s, %s)", rec.PID, rec.Workspace, rec.Command, now.Sub(rec.Start).Round(time.Second))
}

func (r *runner) pause(q queue, st waitState, start time.Time, maxWait time.Duration, sigs <-chan os.Signal) *outcome {
	r.paused = true
	d := st.interval(q.capacity)
	if maxWait > 0 {
		left := maxWait - time.Since(start)
		if left <= 0 {
			r.say("gave up after %s waiting for a %s place (slots.max_wait_seconds)", maxWait, q.class)
			r.endWait(start)
			return &outcome{code: exitTempFail}
		}
		d = min(d, left)
	}
	end := rest(d, sigs)
	if end != nil {
		r.endWait(start)
	}
	return end
}

func (r *runner) endWait(start time.Time) {
	r.waitedAtEnd = time.Since(start)
	r.clock.stop(time.Now())
}

func (r *runner) totalWait() time.Duration { return r.joined + max(r.waited, r.waitedAtEnd) }

func (r *runner) unslotted(dir, reason string) {
	r.say("running unslotted: %s", reason)
	r.logError(dir, reason)
}

func (r *runner) warn(reason string) {
	r.say("%s", reason)
	dir := r.slotsDir
	if dir == "" {
		dir = defaultSlotsDir(r.opts.Home)
	}
	r.logError(dir, reason)
}

func (r *runner) logError(dir, reason string) {
	if !filepath.IsAbs(dir) {
		return
	}
	line := fmt.Sprintf("run\tpid=%d\tclass=%s\t%s", os.Getpid(), r.opts.Class, reason)
	if err := appendLog(dir, errorsLog, line); err != nil {
		r.say("cannot write %s: %v", filepath.Join(dir, errorsLog), err)
	}
}

func (r *runner) runChild(path string, sigs <-chan os.Signal) (*os.ProcessState, time.Duration, error) {
	cmd := r.command(path)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, 0, err
	}
	r.startedChild = true
	r.follow(cmd.Process)
	r.started(cmd.Process)
	done, supervised := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(supervised)
		r.supervise(cmd.Process, sigs, done)
	}()
	_ = cmd.Wait()
	ran := time.Since(start)
	close(done)
	<-supervised
	r.settle(outcomeOf(cmd.ProcessState), sigs)
	return cmd.ProcessState, ran, nil
}

func (r *runner) command(path string) *exec.Cmd {
	cmd := &exec.Cmd{Path: path, Args: r.argv, Dir: r.dir, Env: r.env}
	if r.held != nil {
		cmd.Env = append(slices.Clip(r.env), heldEnv+"="+r.opts.Class)
	}
	cmd.Env = proctree.AddMark(cmd.Env, r.own.mark)
	// A nil *os.File stored in the io interface would not be nil to os/exec.
	if r.opts.Stdin != nil {
		cmd.Stdin = r.opts.Stdin
	}
	if r.opts.Stdout != nil {
		cmd.Stdout = r.opts.Stdout
	}
	if r.opts.Stderr != nil {
		cmd.Stderr = r.opts.Stderr
	}
	return cmd
}

// relays leaves out SIGPIPE, and SIGINT and SIGQUIT from a terminal: the terminal already sent
// those to its whole foreground group, and a second SIGINT means "force quit" to some tools.
func relays(s os.Signal, stdin *os.File) bool {
	switch s {
	case syscall.SIGPIPE:
		return false
	case syscall.SIGINT, syscall.SIGQUIT:
		return !inForeground(stdin)
	}
	return true
}

func inForeground(f *os.File) bool {
	if f == nil {
		return false
	}
	pgrp, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}

func (r *runner) finish(ps *os.ProcessState, ran time.Duration, err error) int {
	if err != nil {
		r.release()
		r.say("%s: %v", r.argv[0], err)
		return exitNotExecutable
	}
	o := outcomeOf(ps)
	r.ran, r.usage = ran, usageOf(ps)
	r.trim()
	r.boundGoCache()
	r.release()
	r.logRun(o, ran)
	r.storePass(o, ran)
	return r.endBy(o)
}

func (r *runner) storePass(o outcome, ran time.Duration) {
	if r.cache == nil || o.code != 0 || o.signal != 0 || r.signaled {
		return
	}
	if err := r.cache.store(r.dir, r.argv, ran); err != nil {
		r.warn("gate cache not stored: " + err.Error())
	}
}

func (r *runner) release() {
	if err := r.space.release(); err != nil {
		r.warn("disk claim not given back: " + err.Error())
	}
	if r.held != nil {
		// Another class counts a record whose writer lives, and wk run lives on for a while.
		_ = os.Truncate(r.held.path, 0)
		// The shared CPU reading still counts this run.
		_ = os.Remove(filepath.Join(r.slotsDir, busyFile))
		_ = r.held.release()
		r.held = nil
	}
}

func (r *runner) logRun(o outcome, ran time.Duration) {
	if r.slotsDir == "" {
		return
	}
	line := fmt.Sprintf("class=%s\tpid=%d\texit=%s\twait=%.1fs\trun=%.1fs%s%s%s%s\tdir=%s\tcmd=%s",
		r.opts.Class, os.Getpid(), o, r.totalWait().Seconds(), ran.Seconds(), r.clock.logField(), r.usage.logFields(), r.spaceFields(), r.own.logFields(),
		noTabs(r.dir), noTabs(formatCommand(r.argv)))
	if err := appendLog(r.slotsDir, runsLog, line); err != nil {
		r.say("cannot write %s: %v", filepath.Join(r.slotsDir, runsLog), err)
	}
}

func noTabs(s string) string { return strings.ReplaceAll(s, "\t", " ") }

func formatCommand(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = a
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`|&;<>()*?[]{}#~!") {
			words[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

type outcome struct {
	code   int
	signal syscall.Signal
}

func outcomeOf(ps *os.ProcessState) outcome {
	ws, ok := ps.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return outcome{code: ps.ExitCode()}
	}
	return signalOutcome(ws.Signal())
}

// signalOutcome copies only SIGINT, SIGTERM, SIGHUP and SIGKILL: Go cannot restore the default
// action of SIGQUIT or SIGSEGV without its own crash dump, and ignores SIGUSR1 and SIGUSR2 once
// they are reset, so those give 128 plus the number, the code the shell reports.
func signalOutcome(sig syscall.Signal) outcome {
	o := outcome{code: 128 + int(sig)}
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGKILL:
		o.signal = sig
	}
	return o
}

func (o outcome) String() string {
	if o.signal != 0 {
		return unix.SignalName(o.signal)
	}
	return strconv.Itoa(o.code)
}

// exit returns the code, or ends wk run by the same signal so the shell sees the same death:
// bash and zsh stop a script on a child's SIGINT death and do not on an exit of 130. A signal
// ignored since wk run started cannot kill it, so that one falls back to the code.
func (o outcome) exit() int {
	if o.signal == 0 || signal.Ignored(o.signal) {
		return o.code
	}
	signal.Reset(o.signal)
	_ = syscall.Kill(os.Getpid(), o.signal)
	// The signal can land on another thread; the process ends there, not here.
	time.Sleep(time.Second)
	return o.code
}
