package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

// adminLockOf is the admin lock of the fixture's state directory, which the first Open makes.
func adminLockOf(t *testing.T, f testrepo.Fixture) string {
	t.Helper()
	return open(t, f, io.Discard).adminLockPath()
}

// shortAdminWait makes a lock that stays held cost a test 200 ms, not the full bound.
func shortAdminWait(t *testing.T) {
	t.Helper()
	saved := adminWaitBound
	adminWaitBound = 200 * time.Millisecond
	t.Cleanup(func() { adminWaitBound = saved })
}

// mirrorFile copies what is appended to path into buf until stop is called, so raceHeldAt can
// see a wait notice that a hook writes to hook.log instead of to a writer the test holds.
func mirrorFile(path string, buf *lockedBuffer) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		copied := 0
		for {
			if b, err := os.ReadFile(path); err == nil && len(b) > copied {
				_, _ = buf.Write(b[copied:])
				copied = len(b)
			}
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() { close(done); <-finished }
}

// Row 46: every command resolves its repository through Open, whose `git worktree list` dies on
// a sibling that another wk process has half written. Open waits for that process instead.
func TestOpenWaitsForAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	lockPath := adminLockOf(t, f)
	log := &lockedBuffer{}
	finish := halfMadeSibling(t, f)
	var e *Env
	err := raceHeldAt(t, lockPath, log, func() error {
		var err error
		e, err = Open(f.Home, f.Repo, log)
		return err
	}, finish)
	if err != nil {
		t.Fatalf("Open beside a half-made sibling: %v", err)
	}
	if e.Repo.Primary != f.Repo {
		t.Fatalf("Primary = %q, want %q", e.Repo.Primary, f.Repo)
	}
}

// Row 46: the commands that need the repository without an Env (config show, setup, init)
// resolve it through Resolve, which waits the same way.
func TestResolveWaitsForAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	lockPath := adminLockOf(t, f)
	log := &lockedBuffer{}
	finish := halfMadeSibling(t, f)
	err := raceHeldAt(t, lockPath, log, func() error {
		_, err := Resolve(f.Home, f.Repo, log)
		return err
	}, finish)
	if err != nil {
		t.Fatalf("Resolve beside a half-made sibling: %v", err)
	}
}

// Row 46: a lock that stays held must not hang a command. Open resolves without it once the
// bound has passed, and says so.
func TestOpenReturnsWhenTheLockStaysHeld(t *testing.T) {
	f := testrepo.New(t)
	shortAdminWait(t)
	lock, err := flock.Take(adminLockOf(t, f), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	var log bytes.Buffer
	if _, err := Open(f.Home, f.Repo, &log); err != nil {
		t.Fatalf("Open with the admin lock held: %v", err)
	}
	for _, want := range []string{"wk: " + adminWaitNotice, "wk: admin lock still held after 200ms; running git without it"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("log has no %q:\n%s", want, log.String())
		}
	}
}

// Row 46: a lock file that cannot be opened is no reason to fail a command.
func TestOpenReturnsWhenTheLockCannotBeOpened(t *testing.T) {
	f := testrepo.New(t)
	if err := os.MkdirAll(adminLockOf(t, f), 0o755); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if _, err := Open(f.Home, f.Repo, &log); err != nil {
		t.Fatalf("Open with an unopenable admin lock: %v", err)
	}
	if !strings.Contains(log.String(), "wk: admin lock not taken") {
		t.Fatalf("log does not say the lock was not taken:\n%s", log.String())
	}
}

// Row 46: on a good day Open says nothing about the lock, and before the state directory exists
// it neither makes the directory to take a lock nor complains that it could not.
func TestOpenIsQuietOnAGoodDay(t *testing.T) {
	f := testrepo.New(t)
	state := filepath.Join(f.Home, "demo")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("the fixture already has %s: %v", state, err)
	}
	for range 2 {
		var log bytes.Buffer
		if _, err := Open(f.Home, f.Repo, &log); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(log.String(), "admin lock") || strings.Contains(log.String(), adminWaitNotice) {
			t.Fatalf("Open spoke of the lock on a good day:\n%s", log.String())
		}
	}
	if _, err := os.Stat(adminLockFile(state)); err != nil {
		t.Fatalf("the second Open took no admin lock: %v", err)
	}
}

// Row 46: the WorktreeRemove hook resolves the worktree's repository first, beside the same
// half-made sibling. It waits, says so in hook.log, and removes the worktree.
func TestWorktreeRemoveWaitsForAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	lockPath := adminLockOf(t, f)
	dir := addWorktree(t, f, "gone-bee")
	log := &lockedBuffer{}
	stop := mirrorFile(filepath.Join(f.Home, "demo", "hook.log"), log)
	defer stop()
	finish := halfMadeSibling(t, f)
	var what string
	err := raceHeldAt(t, lockPath, log, func() error {
		var err error
		what, err = WorktreeRemove(f.Home, removeInput(t, dir))
		return err
	}, finish)
	if err != nil {
		t.Fatalf("WorktreeRemove beside a half-made sibling: %v", err)
	}
	if !strings.HasPrefix(what, "removed "+dir) {
		t.Fatalf("WorktreeRemove = %q", what)
	}
}

// Row 46: SubagentStop finds hook.log by the repository's name alone, which rev-parse gives
// without reading the siblings, so a half-made sibling does not send its line nowhere.
func TestSubagentStopLogsBesideAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	own := addWorktree(t, f, "agent-"+agentID)
	finish := halfMadeSibling(t, f)
	defer finish()
	if got := SubagentStop(f.Home, stopInput(t, agentID, own)); !strings.HasPrefix(got, "marked ") {
		t.Fatalf("SubagentStop = %q", got)
	}
	if log := hookLog(t, f); !strings.Contains(log, "SubagentStop marked "+own) {
		t.Fatalf("hook.log has no SubagentStop line:\n%s", log)
	}
}

// Row 46: the guarded resolve runs the list itself, so it must give what gitx.Resolve gives, from
// the main checkout and from inside a linked worktree.
func TestResolveMatchesGitx(t *testing.T) {
	f := testrepo.New(t)
	adminLockOf(t, f)
	linked := filepath.Join(addWorktree(t, f, "same-ant"), "web")
	for _, dir := range []string{f.Repo, linked} {
		want, err := gitx.Resolve(dir)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Resolve(f.Home, dir, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("Resolve(%s) = %+v, gitx.Resolve = %+v", dir, got, want)
		}
	}
}

// Row 46: a resolve only reads, so it takes the lock shared and does not wait for another
// reader. A burst of commands would otherwise run their resolves one at a time.
func TestOpenDoesNotWaitForAnotherReader(t *testing.T) {
	f := testrepo.New(t)
	shortAdminWait(t)
	lock, err := flock.Take(adminLockOf(t, f), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	var log bytes.Buffer
	if _, err := Open(f.Home, f.Repo, &log); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log.String(), adminWaitNotice) {
		t.Fatalf("Open waited for a shared holder:\n%s", log.String())
	}
}
