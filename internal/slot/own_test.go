package slot

import (
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/disk"
	"github.com/zach-short/wk/internal/proctree"
)

type emptyProcessTable struct{}

func (emptyProcessTable) Processes() ([]proctree.Process, error) { return nil, nil }
func (emptyProcessTable) Environ(int) ([]string, error)          { return nil, nil }
func (emptyProcessTable) Session(int) (int, error)               { return 0, nil }
func (emptyProcessTable) Signal(int, syscall.Signal) error       { return nil }

// childAsEnv makes the test binary a process that a command leaves behind. macOS shows the
// environment of this binary and keeps that of /bin/sleep to itself.
const childAsEnv = "WK_SLOT_SELFTEST_CHILD"

const childLives = 40 * time.Second

func runAsChild(how string) int {
	mode, pidFile, _ := strings.Cut(how, ":")
	switch mode {
	case "deaf":
		signal.Ignore(syscall.SIGTERM)
	case "daemon":
		if _, err := syscall.Setsid(); err != nil {
			return 1
		}
	}
	if err := os.WriteFile(pidFile+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return 1
	}
	if err := os.Rename(pidFile+".tmp", pidFile); err != nil {
		return 1
	}
	time.Sleep(childLives)
	return 0
}

// leaves is a shell line that starts a child of the given mode and returns once it runs.
func leaves(mode, pidFile string) string {
	return childAsEnv + "=" + mode + ":'" + pidFile + "' '" + os.Args[0] + "' & while [ ! -e '" + pidFile + "' ]; do sleep 0.02; done"
}

// started is the process whose number pidFile holds, which the test ends when it is over if it
// is still that process.
func (f fixture) started(pidFile string) disk.Owner {
	f.t.Helper()
	eventually(f.t, pidFile, func() bool { return exists(pidFile) })
	pid, err := strconv.Atoi(strings.TrimSpace(readFile(f.t, pidFile)))
	if err != nil {
		f.t.Fatal(err)
	}
	owner, ok := disk.OwnerOf(pid)
	if !ok {
		return disk.Owner{PID: pid}
	}
	f.t.Cleanup(func() { endOwn(owner) })
	return owner
}

func endOwn(o disk.Owner) {
	if o.Alive() {
		_ = syscall.Kill(o.PID, syscall.SIGKILL)
	}
}

// gone waits, because a process that was just killed stays in the table until it is reaped.
func gone(t *testing.T, o disk.Owner) {
	t.Helper()
	eventually(t, "pid "+strconv.Itoa(o.PID)+" to end", func() bool { return !o.Alive() })
}

func wantAlive(t *testing.T, o disk.Owner) {
	t.Helper()
	if !o.Alive() {
		t.Fatalf("pid %d was ended", o.PID)
	}
}

func shell(script ...string) []string { return []string{"sh", "-c", strings.Join(script, "; ")} }

func TestSignalThatComesAsTheCommandEndsIsNoted(t *testing.T) {
	t.Parallel()
	for sig, want := range map[syscall.Signal]bool{syscall.SIGHUP: true, syscall.SIGUSR1: true, syscall.SIGPIPE: false} {
		r := newRunner(RunOptions{Processes: emptyProcessTable{}}, []string{"true"})
		r.own.tree = proctree.New(emptyProcessTable{}, 1, r.own.mark, os.Getuid())
		sigs := make(chan os.Signal, 1)
		sigs <- sig
		r.settle(outcome{}, sigs)
		if r.signaled != want {
			t.Errorf("%s: signaled %v, want %v", sig, r.signaled, want)
		}
	}
}

func TestCancelEndsWhatTheCommandStarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	run := start(t, f.spec("heavy"), shell("sleep 40 & echo $! > '"+pidFile+".tmp'", "mv '"+pidFile+".tmp' '"+pidFile+"'", "wait")...)
	child := f.started(pidFile)
	time.Sleep(2 * ownFirst)
	if err := syscall.Kill(run.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, sig := run.wait(); sig != syscall.SIGTERM {
		t.Fatalf("signal %v\n%s", sig, run.stderrText())
	}
	gone(t, child)
	wantStderr(t, run, "ended 1 process that outlived the command: pid "+strconv.Itoa(child.PID)+" (sleep)")
	if log := strings.Join(f.logLines(runsLog), "\n"); !strings.Contains(log, "\tended=1") {
		t.Fatalf("runs.log %q", log)
	}
}

func TestCancelLeavesAnUnrelatedProcess(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	other := f.path("other.pid")
	bystander := start(t, f.spec(""), shell(leaves("sleep", other), "sleep 40")...)
	untouched := f.started(other)
	pidFile := f.path("child.pid")
	run := start(t, f.spec("heavy"), shell(leaves("sleep", pidFile), "wait")...)
	child := f.started(pidFile)
	if err := syscall.Kill(run.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	run.wait()
	gone(t, child)
	wantAlive(t, untouched)
	bystander.killGroup()
}

func TestAFinishedRunOnlyNamesWhatStillRuns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	s := f.spec("heavy")
	s.Receipt = f.path("receipt.json")
	run := start(t, s, shell(leaves("sleep", pidFile))...)
	child := f.started(pidFile)
	run.waitCode(0)
	wantAlive(t, child)
	wantStderr(t, run, "still running after the command: 1 process: pid "+strconv.Itoa(child.PID))
	if rc := readReceipt(t, s.Receipt); rc.ProcessesLeft != 1 || rc.ProcessesEnded != 0 {
		t.Fatalf("receipt %+v", rc)
	}
}

func TestAChildOrphanedAtOnceIsKnownByItsMark(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	s := f.spec("heavy")
	s.Reap = true
	script := "( " + childAsEnv + "=sleep:'" + pidFile + "' '" + os.Args[0] + "' & )"
	run := start(t, s, shell(script, "while [ ! -e '"+pidFile+"' ]; do sleep 0.02; done")...)
	child := f.started(pidFile)
	run.waitCode(0)
	gone(t, child)
	wantStderr(t, run, "ended 1 process")
}

func TestReapKillsAChildThatIgnoresTheRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	s := f.spec("heavy")
	s.Reap, s.Receipt = true, f.path("receipt.json")
	run := start(t, s, shell(leaves("deaf", pidFile))...)
	child := f.started(pidFile)
	began := time.Now()
	run.waitCode(0)
	gone(t, child)
	if took := time.Since(began); took < leftGrace {
		t.Fatalf("killed after %s, before the grace of %s", took, leftGrace)
	}
	if rc := readReceipt(t, s.Receipt); rc.ProcessesEnded != 1 || rc.ProcessesLeft != 0 {
		t.Fatalf("receipt %+v", rc)
	}
}

func TestCancelLeavesADetachedProcessAndReapEndsIt(t *testing.T) {
	t.Parallel()
	for name, reap := range map[string]bool{"cancel": false, "reap": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, capacityOne)
			pidFile := f.path("child.pid")
			s := f.spec("heavy")
			s.Reap = reap
			run := start(t, s, shell(leaves("daemon", pidFile), "sleep 40")...)
			daemon := f.started(pidFile)
			time.Sleep(2 * ownFirst)
			if err := syscall.Kill(run.pid(), syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			// The shell ends on the signal and leaves its own sleep, which wk run ends.
			run.wait()
			if reap {
				gone(t, daemon)
				return
			}
			wantAlive(t, daemon)
			wantStderr(t, run, "still running after the command: 1 process")
		})
	}
}
