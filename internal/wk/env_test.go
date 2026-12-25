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

func adminLockOf(t *testing.T, f testrepo.Fixture) string {
	t.Helper()
	return open(t, f, io.Discard).adminLockPath()
}

func shortAdminWait(t *testing.T) {
	t.Helper()
	saved := adminWaitBound
	adminWaitBound = 200 * time.Millisecond
	t.Cleanup(func() { adminWaitBound = saved })
}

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

func TestOpenWaitsForAHalfMadeSibling(t *testing.T) {
	t.Parallel()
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

func TestResolveWaitsForAHalfMadeSibling(t *testing.T) {
	t.Parallel()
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

func TestOpenReturnsWhenTheLockCannotBeOpened(t *testing.T) {
	t.Parallel()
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

func TestOpenIsQuietOnAGoodDay(t *testing.T) {
	t.Parallel()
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

func TestWorktreeRemoveWaitsForAHalfMadeSibling(t *testing.T) {
	t.Parallel()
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

func TestSubagentStopLogsBesideAHalfMadeSibling(t *testing.T) {
	t.Parallel()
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

func TestResolveMatchesGitx(t *testing.T) {
	t.Parallel()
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
