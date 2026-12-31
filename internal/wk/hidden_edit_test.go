package wk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func hideEdit(t *testing.T, dir, flag string) {
	t.Helper()
	mustGit(t, dir, "update-index", flag, "web/page.ts")
	writeIn(t, dir, "web/page.ts", "my own work\n")
}

func assertOwnWork(t *testing.T, dir string) {
	t.Helper()
	if got, err := os.ReadFile(filepath.Join(dir, "web/page.ts")); err != nil || string(got) != "my own work\n" {
		t.Fatalf("the edit is lost: %q, %v", got, err)
	}
}

func eachHidingFlag(t *testing.T, run func(t *testing.T, flag string)) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) { run(t, flag) })
	}
}

func TestGCKeepsAWorktreeWithAHiddenEdit(t *testing.T) {
	eachHidingFlag(t, func(t *testing.T, flag string) {
		f := testrepo.New(t)
		dir := addWorktree(t, f, "hidden")
		hideEdit(t, dir, flag)
		if out := apply(t, idle(t, f)); !strings.Contains(out, "1 changed path") {
			t.Fatalf("gc does not name the hidden edit:\n%s", out)
		}
		assertOwnWork(t, dir)
	})
}

func TestGCRemovesAWorktreeWithAFlagAndNoEdit(t *testing.T) {
	eachHidingFlag(t, func(t *testing.T, flag string) {
		f := testrepo.New(t)
		dir := addWorktree(t, f, "flagged")
		mustGit(t, dir, "update-index", flag, "web/page.ts")
		apply(t, idle(t, f))
		assertGone(t, f, dir)
	})
}

func TestGCKeepsAHiddenEditBesideAFileTheBaseHolds(t *testing.T) {
	f := testrepo.New(t)
	dir := addWorktree(t, f, "hidden")
	f.Write(t, "docs/note.md", "same\n")
	f.Commit(t, "note")
	writeIn(t, dir, "docs/note.md", "same\n")
	hideEdit(t, dir, "--assume-unchanged")
	apply(t, idle(t, f))
	assertOwnWork(t, dir)
}

func TestWorktreeRemoveKeepsAHiddenEdit(t *testing.T) {
	eachHidingFlag(t, func(t *testing.T, flag string) {
		f := testrepo.New(t)
		dir := addWorktree(t, f, "hidden")
		hideEdit(t, dir, flag)
		if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil || !strings.Contains(err.Error(), "git status does not show") {
			t.Fatalf("WorktreeRemove = %v, want a refusal that names the hidden edit", err)
		}
		assertOwnWork(t, dir)
	})
}

func TestRefuseChangesCountsAHiddenEditOnce(t *testing.T) {
	eachHidingFlag(t, func(t *testing.T, flag string) {
		f := testrepo.New(t)
		dir := addWorktree(t, f, "hidden")
		hideEdit(t, dir, flag)
		if err := refuseChanges(dir); err == nil || err.Error() != "it has 1 changed path" {
			t.Fatalf("refuseChanges = %v, want one changed path", err)
		}
	})
}
