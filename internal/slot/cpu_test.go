package slot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const checkAndHeavy = "[slots.check]\ncapacity = 8\n[slots.heavy]\ncapacity = 4\n"

type cpuFixture struct{ fixture }

func newCPUFixture(t *testing.T, machineTOML, cpuTOML, load string) cpuFixture {
	t.Helper()
	f := cpuFixture{newFixture(t, machineTOML)}
	writeFile(t, filepath.Join(f.home, cpuFile), cpuTOML)
	f.setLoad(load)
	return f
}

func (f cpuFixture) setLoad(load string) { writeFile(f.t, f.path("load"), load) }

func (f cpuFixture) spec(class string) spec {
	s := f.fixture.spec(class)
	s.LoadFile = f.path("load")
	return s
}

func (f cpuFixture) hold(class, name string) (*proc, func()) {
	f.t.Helper()
	p := start(f.t, f.spec(class), holdCmd(f.path(name+".started"), f.path(name+".release"))...)
	eventually(f.t, name+" to take its place", func() bool { return exists(f.path(name + ".started")) })
	return p, func() { writeFile(f.t, f.path(name+".release"), "") }
}

// burst starts n runs at once that each hold their place until the file "release" exists.
func (f cpuFixture) burst(class string, n int) []*proc {
	f.t.Helper()
	var runs []*proc
	for i := range n {
		name := class + strconv.Itoa(i)
		runs = append(runs, start(f.t, f.spec(class), holdCmd(f.path(name+".started"), f.path("release"))...))
	}
	return runs
}

func (f cpuFixture) started() int {
	paths, err := filepath.Glob(f.path("*.started"))
	if err != nil {
		f.t.Fatal(err)
	}
	return len(paths)
}

// staysAt waits long enough for every waiter to make two more passes.
func (f cpuFixture) staysAt(n int) {
	f.t.Helper()
	eventually(f.t, strconv.Itoa(n)+" runs to start", func() bool { return f.started() >= n })
	time.Sleep(2500 * time.Millisecond)
	if got := f.started(); got != n {
		f.t.Fatalf("%d runs started, want %d", got, n)
	}
}

func (f cpuFixture) finish(runs []*proc) {
	f.t.Helper()
	writeFile(f.t, f.path("release"), "")
	for _, p := range runs {
		p.waitCode(0)
	}
}

func TestCPUBurstStopsAtTheSumOfCores(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 6\n[slots.check]\ncores = 2\n", "0")
	runs := f.burst("check", 7)
	f.staysAt(3)
	f.finish(runs)
}

func TestCPUCountsTheHoldersOfOtherClasses(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 8\n[slots.check]\ncores = 5\n[slots.heavy]\ncores = 2\n", "0")
	check, release := f.hold("check", "c")
	runs := f.burst("heavy", 3)
	f.staysAt(2)
	release()
	check.waitCode(0)
	f.finish(runs)
}

func TestCPUHighOutsideLoadStartsOneOfAnIdleClass(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 20\n", "99")
	runs := f.burst("check", 4)
	f.staysAt(1)
	heavy := f.burst("heavy", 2)
	f.staysAt(2)
	f.finish(append(runs, heavy...))
}

func TestCPUAWaiterStartsSoonAfterTheLoadDrops(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 20\n", "99")
	holder, release := f.hold("check", "h")
	waiter := start(t, f.spec("check"), "true")
	wantStderr(t, waiter, "wk run: waiting for a check place: load 99.0 now, 1 cores held by wk runs, "+
		"1 more for this run would pass max_load 20 (cpu.conf)\n")
	dropped := time.Now()
	f.setLoad("2")
	waiter.waitCode(0)
	if took := time.Since(dropped); took > 5*time.Second {
		t.Fatalf("the waiter started %s after the load dropped", took)
	}
	release()
	holder.waitCode(0)
}

func TestCPUKeepsTheOrderOfAClass(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 1\n", "0")
	holder, release := f.hold("check", "h")
	order := f.path("order")
	var waiters []*proc
	for i := 1; i <= 4; i++ {
		waiters = append(waiters, start(t, f.spec("check"), orderedCmd(order, strconv.Itoa(i))...))
		eventually(t, "ticket "+strconv.Itoa(i), func() bool { return len(f.tickets("check")) == i })
	}
	release()
	holder.waitCode(0)
	for _, w := range waiters {
		w.waitCode(0)
	}
	if got := readFile(t, order); got != "1\n2\n3\n4\n" {
		t.Fatalf("start order %q", got)
	}
}

func TestCPUALaterWaiterDoesNotTakeTheRoomOfAnEarlierOne(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_load = 2\n", "0")
	holder, release := f.hold("check", "h")
	q := testQueue(t, f.fixture, "check")
	q.cpu = &cpuGate{home: f.home, machine: mustMachine(t, f.home), load: readsLoad(f.path("load")), now: time.Now}
	first, _ := q.enqueue(record{PID: 1})
	second, _ := q.enqueue(record{PID: 2})
	defer first.cancel()
	defer second.cancel()
	p, st, err := q.tryAdmit(second, record{PID: 2})
	if err != nil || p != nil || st.maxLoad != 0 || !st.cpuLow {
		t.Fatalf("second with room for one: place %v, state %+v, %v; want a wait for the order", p, st.cpuState, err)
	}
	p, _, err = q.tryAdmit(first, record{PID: 1})
	if err != nil || p == nil {
		t.Fatalf("first with room for one: place %v, %v; want a place", p, err)
	}
	_ = p.release()
	release()
	holder.waitCode(0)
}

func TestCPUOtherClassReadingNeverHoldsAnAdmissionBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	q := testQueue(t, f, "heavy")
	q.fifo = false
	stop, done := make(chan struct{}), make(chan error)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
				if _, err := testQueue(t, f, "heavy").readHolders(); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	for i := range 2000 {
		p, _, err := q.tryAdmit(nil, record{PID: 1})
		if err != nil || p == nil {
			t.Fatalf("pass %d: place %v, %v; a reading made a free place look held", i, p, err)
		}
		_ = p.release()
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCPUFreePlacesMessageNamesTheRunsAhead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "[slots]\nmin_free_mb = 100\n[slots.check]\ncapacity = 1\n")
	writeFile(t, f.path("mem"), "50")
	s := f.spec("check")
	s.MemFile = f.path("mem")
	head := start(t, s, "true")
	wantStderr(t, head, "50 MB free, under slots.min_free_mb 100")
	behind := start(t, s, "true")
	wantStderr(t, behind, "wk run: waiting for a check place: places are free; 1 earlier run ahead of this run, waiting for disk, memory or CPU\n")
	writeFile(t, f.path("mem"), "500")
	head.waitCode(0)
	behind.waitCode(0)
}

func TestCPUBadFileIsIgnoredAndSaidOnce(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, capacityOne, "max_load = 1\ncolour = 2\n", "99")
	holder, release := f.hold("heavy", "h")
	waiter := start(t, f.spec("heavy"), "true")
	wantStderr(t, waiter, "1 of 1 held")
	time.Sleep(2500 * time.Millisecond)
	release()
	holder.waitCode(0)
	waiter.waitCode(0)
	if got := waiter.stderrText(); strings.Count(got, "cpu rule not applied: ") != 1 || !strings.Contains(got, "unknown keys: colour") {
		t.Fatalf("stderr %q, want the fault once", got)
	}
}

func TestCPURuleFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, file, reason string }{
		{name: "whole", file: "max_load = 20\nniceness = 10\n[slots.check]\ncores = 2.5\n"},
		{name: "class without cores", file: "max_load = 20.5\n[slots.check]\n"},
		{name: "no max_load", file: "niceness = 1\n", reason: "max_load"},
		{name: "negative max_load", file: "max_load = -1\n", reason: "max_load"},
		{name: "infinite max_load", file: "max_load = inf\n", reason: "max_load"},
		{name: "not a number", file: "max_load = nan\n", reason: "max_load"},
		{name: "niceness too high", file: "max_load = 1\nniceness = 20\n", reason: "0 to 19"},
		{name: "niceness negative", file: "max_load = 1\nniceness = -1\n", reason: "0 to 19"},
		{name: "zero cores", file: "max_load = 1\n[slots.check]\ncores = 0\n", reason: "slots.check.cores"},
		{name: "unknown class", file: "max_load = 1\n[slots.nope]\ncores = 1\n", reason: "no such class"},
		{name: "unknown class key", file: "max_load = 1\n[slots.check]\ncore = 1\n", reason: "unknown keys"},
		{name: "broken", file: "max_load", reason: cpuFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCPUFixture(t, checkAndHeavy, tc.file, "0")
			rule, err := loadCPURule(f.home, mustMachine(t, f.home))
			if tc.reason == "" && (err != nil || rule == nil) {
				t.Fatalf("rule %v, %v; want a rule", rule, err)
			}
			if tc.reason != "" && (rule != nil || err == nil || !strings.Contains(err.Error(), tc.reason)) {
				t.Fatalf("rule %v, %v; want no rule and %q", rule, err, tc.reason)
			}
		})
	}
}

func TestCPUNoFileReadsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	s := f.spec("heavy")
	s.LoadFile = f.path("no-such-load")
	opts := s.options(nil, createFile(t, f.path("out")), createFile(t, f.path("err")))
	opts.Load = func() (float64, error) { t.Error("the load was read with no cpu.conf"); return 99, nil }
	if code := Run(opts, []string{"true"}); code != 0 || readFile(t, f.path("err")) != "" {
		t.Fatalf("exit %d, stderr %q", code, readFile(t, f.path("err")))
	}
	if exists(filepath.Join(f.slots, loadFile)) {
		t.Fatal("a load reading was kept with no cpu.conf")
	}
}

func TestCPUUnreadableLoadAdmits(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, "[slots]\nmax_wait_seconds = 5\n"+checkAndHeavy, "max_load = 1\n", "0")
	holder, release := f.hold("check", "h")
	s := f.spec("check")
	s.LoadFile = f.path("no-such-load")
	code, stderr := runHere(t, s, "true")
	if code != 0 || !strings.HasPrefix(stderr, "wk run: cpu rule not applied: ") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	release()
	holder.waitCode(0)
}

func TestCPUNicenessReachesAGrandchild(t *testing.T) {
	t.Parallel()
	own := niceOf(t, exec.Command("sh", "-c", "ps -o nice= -p $$"))
	for file, want := range map[string]int{
		"max_load = 1000\nniceness = 19\n": 19,
		"max_load = 1000\nniceness = 1\n":  max(own, 1),
		"max_load = 1000\n":                own,
	} {
		f := newCPUFixture(t, capacityOne, file, "0")
		p := start(t, f.spec("heavy"), "sh", "-c", `sh -c 'ps -o nice= -p $$'`)
		p.waitCode(0)
		if got := strings.TrimSpace(readFile(t, p.stdout)); got != strconv.Itoa(want) {
			t.Errorf("%q: grandchild at nice %s, want %d", file, got, want)
		}
	}
}

func niceOf(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	cmd.Env = os.Environ()
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustMachine(t *testing.T, home string) Machine {
	t.Helper()
	m, found, err := LoadMachine(home)
	if err != nil || !found {
		t.Fatalf("LoadMachine: found %v, %v", found, err)
	}
	return m
}
