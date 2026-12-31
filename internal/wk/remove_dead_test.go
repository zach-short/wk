package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

func TestRemoveDeadRemovesARemovableWorktreeByItsRelativePath(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "dead")
	expect(t, e, dir, Removable, "an ancestor of main")

	var out bytes.Buffer
	if err := e.RemoveDead(&out, filepath.Join(".claude", "worktrees", "dead")); err != nil {
		t.Fatalf("RemoveDead: %v\n%s", err, out.String())
	}
	assertGone(t, f, dir)
	if gitx.BranchExists(f.Repo, "worktree-dead") {
		t.Fatal("the branch of an ancestor worktree was kept")
	}
}

func TestRemoveDeadKeepsAWorktreeThatIsNotDead(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := open(t, f, io.Discard)
	dir := addWorktree(t, f, "fresh")

	var out bytes.Buffer
	err := e.RemoveDead(&out, dir)
	if err == nil || !strings.Contains(err.Error(), "not dead") {
		t.Fatalf("err = %v, want a refusal because the worktree is not dead", err)
	}
	assertStays(t, dir)
}

func TestRemoveDeadPrunesAnEntryWhoseDirectoryIsGone(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "vanished")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := e.RemoveDead(&out, dir); err != nil {
		t.Fatalf("RemoveDead: %v", err)
	}
	assertGone(t, f, dir)
	if !gitx.BranchExists(f.Repo, "worktree-vanished") {
		t.Fatal("prune deleted a branch; only the worktree entry may go")
	}
}

func TestRemoveDeadRefusesAPathThatIsNotAWorktree(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	outside := t.TempDir()

	var out bytes.Buffer
	if err := e.RemoveDead(&out, outside); err == nil || !strings.Contains(err.Error(), "not a worktree") {
		t.Fatalf("err = %v, want a refusal for a path outside the repository", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the outside directory was touched: %v", err)
	}
}

func TestRemoveDeadNeverRemovesTheMainCheckout(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)

	var out bytes.Buffer
	if err := e.RemoveDead(&out, f.Repo); err == nil {
		t.Fatal("RemoveDead accepted the main checkout")
	}
	assertStays(t, f.Repo)
}

func TestGCCompleted(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "done")
	other := addWorktree(t, f, "other")
	head := f.Git(t, "rev-parse", "HEAD")
	for _, args := range [][4]string{{dir, "worktree-other", head, "main"}, {dir, "worktree-done", "old", "main"}, {dir, "worktree-done", head, "other"}, {f.Repo, "main", head, "main"}} {
		if e.GCCompleted(io.Discard, args[0], args[1], args[2], args[3]) == nil {
			t.Fatal("accepted a mismatched checkout")
		}
	}
	writeIn(t, other, ".gitignore", ".env\n")
	f.Git(t, "-C", other, "add", ".gitignore")
	f.Git(t, "-C", other, "commit", "-m", "ignore")
	f.Git(t, "merge", "--ff-only", "worktree-other")
	writeIn(t, other, ".env", "private")
	if e.GCCompleted(io.Discard, other, "worktree-other", f.Git(t, "rev-parse", "HEAD"), "main") == nil {
		t.Fatal("removed ignored data")
	}
	if err := e.GCCompleted(io.Discard, dir, "worktree-done", head, "main"); err != nil {
		t.Fatal(err)
	}
	assertGone(t, f, dir)
	assertStays(t, other)
	if gitx.BranchExists(f.Repo, "worktree-done") {
		t.Fatal("merged branch left behind")
	}
}

func TestGCCompletedDetached(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := filepath.Join(f.Repo, ".claude", "worktrees", "detached")
	f.Git(t, "worktree", "add", "--detach", dir, "main")
	head := f.Git(t, "rev-parse", "main")
	f.Git(t, "worktree", "lock", dir)
	if e.GCCompleted(io.Discard, dir, "-", head, "main") == nil {
		t.Fatal("removed locked checkout")
	}
	f.Git(t, "worktree", "unlock", dir)
	if err := e.GCCompleted(io.Discard, dir, "-", head, "main"); err != nil {
		t.Fatal(err)
	}
	assertGone(t, f, dir)
}
