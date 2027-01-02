package wk

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

func TestEachRemovalCommandFirstRepairsAStoppedRemoval(t *testing.T) {
	t.Parallel()
	_, e, dir := ignoring(t)
	branch := testrepo.Git(t, dir, "branch", "--show-current")
	w, found := worktreeAt(e.Repo.Primary, dir)
	if !found {
		t.Fatalf("git does not list %s", dir)
	}
	f, err := e.newEntry(setAsideRecord{Worktree: filepath.Clean(w.Path), Head: w.Head, Branch: w.Branch})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.Run(e.Repo.Primary, "worktree", "lock", "--reason", f.lockReason(), w.Path); err != nil {
		t.Fatal(err)
	}
	if err := e.moveWorktree(w.Path, f.moved()); err != nil {
		t.Fatal(err)
	}
	if exists(dir) {
		t.Fatal("the worktree did not move")
	}
	lock, err := e.lockRemovals()
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	assertUntouched(t, e, dir)
	if got := testrepo.Git(t, dir, "branch", "--show-current"); got != branch {
		t.Fatalf("on %q, want %q", got, branch)
	}
}

func assertDiscardRefuses(t *testing.T, e *Env, entry setAsideFolder, reason string) {
	t.Helper()
	if err := e.DiscardSetAside(io.Discard, entry.id()); err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("the discard gave %v; want %q", err, reason)
	}
	if left := onlyEntry(t, e); left.entry != entry.entry || !exists(left.moved()) || left.record.Deleting {
		t.Fatalf("the entry changed: %+v", left)
	}
}

func TestADiscardKeepsAnEntryWithAnOpenFile(t *testing.T) {
	t.Parallel()
	_, e, _ := ignoring(t)
	apply(t, e)
	entry := onlyEntry(t, e)
	file, err := os.Open(filepath.Join(entry.moved(), "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	reader := exec.Command("/bin/sleep", "60")
	reader.Dir, reader.Stdin = "/", file
	if err := reader.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = reader.Process.Kill(); _ = reader.Wait() }
	t.Cleanup(stop)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	assertDiscardRefuses(t, e, entry, "a process is working in it")
	stop()
	if err := e.DiscardSetAside(io.Discard, entry.id()); err != nil {
		t.Fatalf("control: %v", err)
	}
}

func TestADiscardKeepsAnEntryWithALateCommit(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		back   bool
		reason string
	}{
		"HEAD moved":    {false, "its HEAD moved after"},
		"only in a log": {true, "was made in it after"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, e, _ := ignoring(t)
			apply(t, e)
			entry := onlyEntry(t, e)
			start := testrepo.Git(t, entry.moved(), "rev-parse", "HEAD")
			testrepo.Git(t, entry.moved(), "commit", "--quiet", "--allow-empty", "-m", "late")
			if c.back {
				testrepo.Git(t, entry.moved(), "reset", "--quiet", "--soft", start)
			}
			assertDiscardRefuses(t, e, entry, c.reason)
		})
	}
}

func TestARefusedDiscardGivesAStoppedDeletionItsNameBack(t *testing.T) {
	t.Parallel()
	_, e, _ := ignoring(t)
	apply(t, e)
	entry := onlyEntry(t, e)
	stopped := entry
	stopped.entry = filepath.Join(e.setAsideDir(), deletingPrefix+entry.id())
	if err := os.Rename(entry.entry, stopped.entry); err != nil {
		t.Fatal(err)
	}
	testrepo.Git(t, stopped.moved(), "commit", "--quiet", "--allow-empty", "-m", "late")
	assertDiscardRefuses(t, e, entry, "its HEAD moved after")
}
