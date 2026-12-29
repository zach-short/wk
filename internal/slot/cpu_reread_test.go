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

func TestCPUFileChangedDuringAWaitApplies(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, path string){
		"raised":  func(t *testing.T, path string) { writeFile(t, path, "max_busy_cores = 1000\n") },
		"broken":  func(t *testing.T, path string) { writeFile(t, path, "max_busy_cores = 2\ncolour = 1\n") },
		"removed": func(t *testing.T, path string) { removeFile(t, path) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 2\n", "99")
			holder, release := f.hold("check", "h")
			waiter := start(t, f.spec("check"), "true")
			wantStderr(t, waiter, "99.0 cores busy now")
			change(t, filepath.Join(f.home, cpuFile))
			waiter.waitCode(0)
			if said := strings.Contains(waiter.stderrText(), "cpu rule not applied: "); said != (name == "broken") {
				t.Fatalf("stderr %q", waiter.stderrText())
			}
			release()
			holder.waitCode(0)
		})
	}
}

func TestCPUFileAddedDuringAWaitApplies(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, "[slots]\nmin_free_mb = 100\n"+checkAndHeavy, "max_busy_cores = 2\n", "99")
	rule := filepath.Join(f.home, cpuFile)
	removeFile(t, rule)
	writeFile(t, f.path("mem"), "500")
	s := f.spec("check")
	s.MemFile = f.path("mem")
	holder := start(t, s, holdCmd(f.path("h.started"), f.path("release"))...)
	eventually(t, "the holder", func() bool { return f.started() == 1 })
	writeFile(t, f.path("mem"), "50")
	waiter := start(t, s, holdCmd(f.path("w.started"), f.path("release"))...)
	wantStderr(t, waiter, "50 MB free")
	writeFile(t, rule, "max_busy_cores = 2\n")
	writeFile(t, f.path("mem"), "500")
	f.staysAt(1)
	removeFile(t, rule)
	f.finish([]*proc{holder, waiter})
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestCPUACallerWithAHigherNicenessIsLeftAlone(t *testing.T) {
	t.Parallel()
	nicer := []string{"-n", "19", "sh", "-c", "ps -o nice= -p $$"}
	want := niceOf(t, exec.Command("nice", nicer...))
	f := newCPUFixture(t, capacityOne, "max_busy_cores = 1000\nniceness = 1\n", "0")
	cmd := exec.Command("nice", "-n", "19", os.Args[0], "sh", "-c", "ps -o nice= -p $$")
	cmd.Env = append(os.Environ(), runAsEnv+"="+mustJSON(t, f.spec("heavy")))
	cmd.Dir = f.work
	var warned strings.Builder
	cmd.Stderr = &warned
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != strconv.Itoa(want) || warned.Len() > 0 {
		t.Fatalf("the command runs at nice %s, want the caller's %d; stderr %q", got, want, warned.String())
	}
}

func TestBlockedByNamesTheFirstRuleThatRefuses(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 1\n", "99")
	q := testQueue(t, f.fixture, "check")
	q.cpu = &cpuGate{home: f.home, machine: mustMachine(t, f.home), busy: readsBusy(f.path("load")), pressure: pressureOf(normalPressure), now: time.Now}
	q.minFreeMB, q.memFree = 100, func() (int, error) { return 50, nil }
	busy := []record{{PID: 1}}
	for _, tc := range []struct {
		name string
		free int
		st   waitState
		want blocker
	}{
		{name: "own checkout", free: 1, st: waitState{standing: standing{ownHolder: &record{}, ahead: 5}, holders: busy}, want: blockedByPlace},
		{name: "no place", free: 0, st: waitState{standing: standing{ahead: 5}, holders: busy}, want: blockedByPlace},
		{name: "earlier waiters", free: 1, st: waitState{standing: standing{ahead: 1}, holders: busy}, want: blockedByQueue},
		{name: "cpu before memory", free: 1, st: waitState{holders: busy}, want: blockedByCPU},
		{name: "memory", free: 1, want: blockedByMemory},
	} {
		if got := q.blockedBy(q.cpu.observe(), tc.free, &tc.st); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCPUFileThatAppearsAfterTheLoadWasReadStillSeesTheLoad(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 5\n", "99")
	rule := filepath.Join(f.home, cpuFile)
	removeFile(t, rule)
	q := testQueue(t, f.fixture, "check")
	q.cpu = &cpuGate{home: f.home, machine: mustMachine(t, f.home), busy: readsBusy(f.path("load")), pressure: pressureOf(normalPressure), now: time.Now}
	before := q.cpu.observe()
	writeFile(t, rule, "max_busy_cores = 5\n")
	if got := q.blockedBy(before, 1, &waitState{holders: []record{{PID: 1}}}); got != blockedByCPU {
		t.Fatalf("%q, want %q", got, blockedByCPU)
	}
}

func TestCPUAWaiterItBlocksPollsOnceASecond(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 1\n", "99")
	holder, release := f.hold("check", "h")
	q := testQueue(t, f.fixture, "check")
	q.cpu = &cpuGate{home: f.home, machine: mustMachine(t, f.home), busy: readsBusy(f.path("load")), pressure: pressureOf(normalPressure), now: time.Now}
	p, st, err := q.tryAdmit(nil, record{PID: 1})
	if err != nil || p != nil || !st.cpuLow {
		t.Fatalf("place %v, %v; want a wait for the CPU", p, err)
	}
	if got := st.interval(q.capacity); got != time.Second {
		t.Fatalf("interval %v, want 1s", got)
	}
	release()
	holder.waitCode(0)
}
