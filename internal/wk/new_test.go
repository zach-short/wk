package wk

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/testrepo"
)

// lockedBuffer lets a test read the log while a call in another goroutine writes it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// raceHeld holds the admin lock, as a concurrent wk process would, while the shared git
// directory is in the state that process leaves mid-write. It starts call, waits until call says
// it is waiting for the lock, then repairs the state and lets the lock go. A call that does not
// wait meets the half-written state and fails, which is what row 42's two races did.
func raceHeld(t *testing.T, e *Env, log *lockedBuffer, call func() error, repair func()) error {
	t.Helper()
	return raceHeldAt(t, e.adminLockPath(), log, call, repair)
}

// raceHeldAt is raceHeld for a caller with no Env: the hook fallback finds the lock from the
// state directory alone.
func raceHeldAt(t *testing.T, lockPath string, log *lockedBuffer, call func() error, repair func()) error {
	t.Helper()
	lock, err := flock.Take(lockPath, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- call() }()
	deadline := time.After(20 * time.Second)
	for !strings.Contains(log.String(), adminWaitNotice) {
		select {
		case err := <-done:
			_ = lock.Release()
			return err
		case <-deadline:
			_ = lock.Release()
			t.Fatal("the call never waited for the admin lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
	repair()
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	return <-done
}

// halfMadeSibling makes the state `git worktree add` leaves between opening a new worktree's
// commondir file and writing it: git reads the empty file as "failed to read
// .git/worktrees/<name>/commondir: Undefined error: 0". The returned func writes the file, as
// the sibling's own git would a moment later.
func halfMadeSibling(t *testing.T, f testrepo.Fixture) func() {
	t.Helper()
	admin := filepath.Join(f.Repo, ".git/worktrees/half")
	wt := filepath.Join(f.Root, "half")
	for _, d := range []string{admin, wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(wt, ".git"):         "gitdir: " + admin + "\n",
		filepath.Join(admin, "gitdir"):    filepath.Join(wt, ".git") + "\n",
		filepath.Join(admin, "HEAD"):      f.Git(t, "rev-parse", "main") + "\n",
		filepath.Join(admin, "commondir"): "",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		if err := os.WriteFile(filepath.Join(admin, "commondir"), []byte("../..\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
}

// Row 42, race 2: a `git worktree add` that meets a half-made sibling dies after it has made its
// branch, so wk new must not run its add while another wk process is in the middle of one.
func TestNewWaitsForAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	log := &lockedBuffer{}
	e := open(t, f, log)
	mustNew(t, e, "1", false)

	finish := halfMadeSibling(t, f)
	var dir string
	err := raceHeld(t, e, log, func() error {
		var err error
		dir, err = e.New("2", DefaultCheckout)
		return err
	}, finish)
	if err != nil {
		t.Fatalf("wk new beside a half-made sibling: %v", err)
	}
	if got := testrepo.Git(t, dir, "branch", "--show-current"); got != "wk/2" {
		t.Fatalf("branch = %q, want wk/2", got)
	}
	assertClean(t, dir)
}

// Row 42, race 2, in the pool fill: its `git worktree add` shares the admin directory with wk new.
func TestPoolSlotWaitsForAHalfMadeSibling(t *testing.T) {
	f := testrepo.New(t)
	log := &lockedBuffer{}
	e := openPool(t, f, log, 1, 0)
	mustNew(t, e, "1", false)

	finish := halfMadeSibling(t, f)
	dir := filepath.Join(f.Root, "slot")
	var marker string
	err := raceHeld(t, e, log, func() error {
		var err error
		_, marker, err = e.startSlot(dir, false)
		return err
	}, finish)
	if err != nil {
		t.Fatalf("pool slot beside a half-made sibling: %v", err)
	}
	read(t, marker)
}

// Row 42, race 1: the first `git sparse-checkout set` in a repository writes
// extensions.worktreeConfig to the shared .git/config, and dies when another process holds that
// file's lock. The race did not reproduce in 2,800 concurrent creates on 400 fresh fixtures, so
// this test holds .git/config.lock itself, as the sibling's sparse-checkout would.
func TestSparseCheckoutWaitsForTheSharedConfig(t *testing.T) {
	f := testrepo.New(t)
	log := &lockedBuffer{}
	e := open(t, f, log)
	mustNew(t, e, "1", false)
	dir := filepath.Join(f.Root, "sparse")
	f.Git(t, "worktree", "add", "--quiet", "--no-checkout", "--detach", dir, "main")

	configLock := filepath.Join(f.Repo, ".git/config.lock")
	if err := os.WriteFile(configLock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := raceHeld(t, e, log, func() error { return e.checkout(dir, true) }, func() {
		if err := os.Remove(configLock); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatalf("first sparse checkout while the shared config is locked: %v", err)
	}
	if got := f.Git(t, "config", "extensions.worktreeConfig"); got != "true" {
		t.Fatalf("extensions.worktreeConfig = %q, want true", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/incomplete")); !os.IsNotExist(err) {
		t.Fatalf("docs/incomplete exists in a sparse checkout (err %v)", err)
	}
	read(t, filepath.Join(dir, "web/page.ts"))
}

// Once extensions.worktreeConfig is on, a sparse checkout writes only its own worktree's config,
// so it must not queue behind another workspace's `git worktree add`.
func TestLaterSparseCheckoutDoesNotWaitForTheAdminLock(t *testing.T) {
	f := testrepo.New(t)
	log := &lockedBuffer{}
	e := open(t, f, log)
	mustNew(t, e, "1", true)
	dir := filepath.Join(f.Root, "sparse")
	f.Git(t, "worktree", "add", "--quiet", "--no-checkout", "--detach", dir, "main")

	lock, err := flock.Take(e.adminLockPath(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	done := make(chan error, 1)
	go func() { done <- e.checkout(dir, true) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sparse checkout is still waiting for the admin lock")
	}
	if strings.Contains(log.String(), adminWaitNotice) {
		t.Fatal("a sparse checkout waited for the admin lock after extensions.worktreeConfig was on")
	}
}
