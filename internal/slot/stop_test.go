package slot

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func (f fixture) stop(dir string, pid int, anyCheckout bool) (string, error) {
	return Stop(StopOptions{Home: f.home, Dir: dir, PID: pid, AnyCheckout: anyCheckout})
}

func TestStopRefusesAnotherCheckoutsRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	run, _ := f.holder("heavy", "holder")
	elsewhere := t.TempDir()
	if _, err := f.stop(elsewhere, run.pid(), false); err == nil || !strings.Contains(err.Error(), "another checkout") {
		t.Fatalf("err %v", err)
	}
	select {
	case <-run.done:
		t.Fatal("the run was stopped")
	default:
	}
	if _, err := f.stop(elsewhere, run.pid(), true); err != nil {
		t.Fatal(err)
	}
	if _, sig := run.wait(); sig != syscall.SIGTERM {
		t.Fatalf("signal %v", sig)
	}
}

func TestStopEndsAWaiterOfTheSameCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	_, release := f.holder("heavy", "holder")
	waiter := start(t, f.spec("heavy"), "true")
	eventually(t, "the waiter's ticket", func() bool { return len(f.tickets("heavy")) == 1 })
	if _, err := f.stop(f.work, waiter.pid(), false); err != nil {
		t.Fatal(err)
	}
	if _, sig := waiter.wait(); sig != syscall.SIGTERM {
		t.Fatalf("signal %v", sig)
	}
	release()
}

func TestStopEndsTheCommandOfAGoneRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	run := start(t, f.spec("heavy"), shell(leaves("sleep", pidFile), "wait")...)
	child := f.started(pidFile)
	eventually(t, "the command in the place", func() bool { return readRecord(f.placePath("heavy", 0)).Child != nil })
	command := *readRecord(f.placePath("heavy", 0)).Child
	t.Cleanup(func() { endOwn(command) })
	if err := syscall.Kill(run.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-run.done
	wantAlive(t, child)
	said, err := f.stop(f.work, run.pid(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "of the gone wk run pid "+strconv.Itoa(run.pid())) {
		t.Fatalf("said %q", said)
	}
	gone(t, child)
	gone(t, command)
}

// An agent harness runs wk run in a session of its own, and wk stop is typed in another.
func TestStopEndsAGoneRunOfAnotherSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile := f.path("child.pid")
	run := startWith(t, &syscall.SysProcAttr{Setsid: true}, f.spec("heavy"), shell(leaves("sleep", pidFile), "wait")...)
	child := f.started(pidFile)
	eventually(t, "the command in the place", func() bool { return readRecord(f.placePath("heavy", 0)).Child != nil })
	command := *readRecord(f.placePath("heavy", 0)).Child
	t.Cleanup(func() { endOwn(command) })
	if err := syscall.Kill(run.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-run.done
	if _, err := f.stop(f.work, run.pid(), false); err != nil {
		t.Fatal(err)
	}
	gone(t, child)
	gone(t, command)
}

// The command takes a session of its own after it started a child, which stays in that of wk run.
func TestStopEndsWhatAMovedCommandLeftBehind(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	pidFile, movedFile := f.path("child.pid"), f.path("moved.pid")
	run := startWith(t, &syscall.SysProcAttr{Setsid: true}, f.spec("heavy"),
		shell(leaves("sleep", pidFile), childAsEnv+"=daemon:'"+movedFile+"' exec '"+os.Args[0]+"'")...)
	child, command := f.started(pidFile), f.started(movedFile)
	eventually(t, "the command in the place", func() bool { return readRecord(f.placePath("heavy", 0)).Child != nil })
	if err := syscall.Kill(run.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-run.done
	if _, err := f.stop(f.work, run.pid(), false); err != nil {
		t.Fatal(err)
	}
	gone(t, child)
	gone(t, command)
}

func TestStopSignalsNothingItDidNotRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	_, release := f.holder("heavy", "holder")
	if _, err := f.stop(f.work, os.Getppid(), true); err == nil {
		t.Fatal("stopped a process that holds no place")
	}
	release()
}

func (f fixture) placePath(class string, i int) string {
	return queue{dir: f.slots + "/" + class}.placePath(i)
}
