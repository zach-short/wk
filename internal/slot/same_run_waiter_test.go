package slot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/zach-short/wk/internal/flock"
)

func (f sameRunFixture) checkClass() ClassStatus {
	f.t.Helper()
	st, err := ReadStatus(f.repo.Home)
	if err != nil {
		f.t.Fatal(err)
	}
	return st.Classes[0]
}

func (f sameRunFixture) listed(count int) []Occupant {
	f.t.Helper()
	var waiters []Occupant
	eventually(f.t, fmt.Sprintf("wk slots to list %d waiters", count), func() bool {
		waiters = f.checkClass().Waiters
		return len(waiters) == count
	})
	return waiters
}

func (f sameRunFixture) stop(dir string, p *proc, anyCheckout bool) error {
	_, err := Stop(StopOptions{Home: f.repo.Home, Dir: dir, PID: p.pid(), AnyCheckout: anyCheckout})
	return err
}

func (f sameRunFixture) records() []string {
	f.t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.repo.Home, "slots", "check", "same-run", "*"))
	if err != nil {
		f.t.Fatal(err)
	}
	return paths
}

func TestSlotsListsAWaiterForTheSameRun(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	third := f.waiter("0")
	waiters := f.listed(2)
	for i, p := range []*proc{second, third} {
		w := waiters[i]
		if w.PID != p.pid() || w.Workspace != f.repo.Repo || w.Command != formatCommand(f.held("0")) {
			t.Fatalf("waiter %d is %+v, want pid %d in %s", i+1, w, p.pid(), f.repo.Repo)
		}
		data, err := json.Marshal(w)
		if err != nil || !strings.Contains(string(data), `"blocked_by":"same-run"`) {
			t.Fatalf("waiter JSON %s, %v; want blocked_by same-run", data, err)
		}
	}
	st, err := ReadStatus(f.repo.Home)
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("  check waiter 1: pid %d in %s, ", second.pid(), f.repo.Repo)
	if text := st.Text(); !strings.Contains(text, line) || strings.Count(text, " (same-run)\n") != 2 {
		t.Fatalf("status text lacks %q or the wait reason:\n%s", line, text)
	}
	f.release()
	for _, p := range []*proc{first, second, third} {
		p.waitCode(0)
	}
	if left := f.checkClass().Waiters; len(left) != 0 || len(f.records()) != 0 {
		t.Fatalf("waiters %+v and records %v left after the runs", left, f.records())
	}
}

func TestStopEndsAWaiterForTheSameRun(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	elsewhere := t.TempDir()
	if err := f.stop(elsewhere, second, false); err == nil || !strings.Contains(err.Error(), "another checkout") {
		t.Fatalf("a stop from another checkout gave %v", err)
	}
	if waiters := f.listed(1); waiters[0].PID != second.pid() {
		t.Fatalf("waiters %+v after the refused stop, want pid %d", waiters, second.pid())
	}
	if err := f.stop(f.repo.Repo, second, false); err != nil {
		t.Fatal(err)
	}
	if code, sig := second.wait(); sig != syscall.SIGTERM {
		t.Fatalf("exit %d, signal %v; want death by SIGTERM", code, sig)
	}
	third := f.waiter("0")
	if err := f.stop(elsewhere, third, true); err != nil {
		t.Fatal(err)
	}
	if code, sig := third.wait(); sig != syscall.SIGTERM {
		t.Fatalf("exit %d, signal %v; want death by SIGTERM", code, sig)
	}
	if len(f.entries()) != 0 {
		t.Fatalf("a stopped waiter stored a pass: %v", f.entries())
	}
	if log := strings.Join(f.log(), "\n"); strings.Count(log, "exit=SIGTERM") != 2 || strings.Contains(log, "exit=0") {
		t.Fatalf("runs.log %q, want two runs ended by SIGTERM and no pass", log)
	}
	f.listed(0)
	if left := f.records(); len(left) != 0 {
		t.Fatalf("records left: %v", left)
	}
	f.release()
	first.waitCode(0)
	if f.ran() != 1 || len(f.entries()) != 1 {
		t.Fatalf("%d runs and %d passes, want the first run alone with its pass", f.ran(), len(f.entries()))
	}
}

func TestADeadWaiterForTheSameRunIsNotShownAsLive(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	dead := f.waiter("0")
	f.listed(1)
	if err := syscall.Kill(dead.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-dead.done
	f.listed(0)
	if err := f.stop(f.repo.Repo, dead, true); err == nil || !strings.Contains(err.Error(), "no run with pid") {
		t.Fatalf("a stop of a dead waiter gave %v", err)
	}
	live := f.waiter("0")
	if waiters := f.listed(1); waiters[0].PID != live.pid() {
		t.Fatalf("waiters %+v, want pid %d alone", waiters, live.pid())
	}
	if left := f.records(); len(left) != 1 {
		t.Fatalf("records %v, want that of the live waiter alone", left)
	}
	f.release()
	first.waitCode(0)
	live.waitCode(0)
}

func TestAWaiterForTheSameRunHoldsBackNoNewRun(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	f.listed(1)
	if now := f.checkClass().NewRun; !now.StartsNow {
		t.Fatalf("new_run %+v with one of two places free, want a start: the waiter is not in the queue", now)
	}
	f.release()
	first.waitCode(0)
	second.waitCode(0)
}

func TestAWaiterWithoutARecordStillWaits(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	writeFile(t, filepath.Join(f.repo.Home, "slots", "check", "same-run"), "")
	second := f.waiter("0")
	if said := second.stderrText(); !strings.Contains(said, "wk slots does not list this wait") {
		t.Fatalf("stderr %q, want the reason why there is no record", said)
	}
	f.release()
	first.waitCode(0)
	second.waitCode(0)
	if n := f.ran(); n != 1 {
		t.Fatalf("the command ran %d times, want 1", n)
	}
}

func TestAStopWhileAWaiterReadsTheCacheRecordsNoPass(t *testing.T) {
	f := newSameRunFixture(t)
	f.release()
	f.run(nil, f.held("0")...)
	entry := f.entries()[0]
	pass, sameRunLock := readFile(t, entry), strings.TrimSuffix(entry, ".json")+".lock"
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	leading := takeLock(t, sameRunLock)
	second := f.waiter("0")
	hashing := takeLock(t, filepath.Join(f.repo.Repo, ".git", cacheLock))
	writeFile(t, entry, pass)
	if err := leading.Release(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the wait to end", func() bool { return !exists(sameRunLock) })
	if err := f.stop(f.repo.Repo, second, false); err != nil {
		t.Fatal(err)
	}
	if err := hashing.Release(); err != nil {
		t.Fatal(err)
	}
	if code, sig := second.wait(); sig != syscall.SIGTERM {
		t.Fatalf("exit %d, signal %v; want death by SIGTERM", code, sig)
	}
	if log := strings.Join(f.log(), "\n"); strings.Contains(log, "cached=1") || !strings.Contains(log, "exit=SIGTERM") {
		t.Fatalf("runs.log %q, want the stop and no cached pass", log)
	}
}

func takeLock(t *testing.T, path string) *flock.Lock {
	t.Helper()
	lock, ok, err := flock.TryTake(path, true)
	if err != nil || !ok {
		t.Fatalf("lock %s: taken %t, %v", path, ok, err)
	}
	return lock
}
