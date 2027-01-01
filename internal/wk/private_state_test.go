package wk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

var privateStates = []struct {
	name, reason string
	make         func(t *testing.T, dir string)
}{
	{"reference", "1 reference that no other worktree has, such as refs/worktree/backup", func(t *testing.T, dir string) {
		commit := testrepo.Git(t, dir, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "backup")
		mustGit(t, dir, "update-ref", "refs/worktree/backup", commit)
	}},
	{"autostash of a merge", "1 reference that no other worktree has, such as MERGE_AUTOSTASH", func(t *testing.T, dir string) {
		writeIn(t, dir, "web/page.ts", "not in the base\n")
		mustGit(t, dir, "update-ref", "MERGE_AUTOSTASH", testrepo.Git(t, dir, "stash", "create"))
		mustGit(t, dir, "restore", "web/page.ts")
	}},
	{"setting", "1 git setting of its own, such as user.email", func(t *testing.T, dir string) {
		mustGit(t, dir, "config", "extensions.worktreeConfig", "true")
		mustGit(t, dir, "config", "--worktree", "core.sparseCheckout", "false")
		mustGit(t, dir, "config", "--worktree", "user.email", "only-here@example.com")
	}},
	{"nested repository", "its folder web holds a git repository of its own", func(t *testing.T, dir string) {
		mustGit(t, filepath.Join(dir, "web"), "init", "--quiet")
		writeIn(t, dir, "web/.git/private", "local only\n")
	}},
}

func TestGCKeepsStateThatGitStatusDoesNotShow(t *testing.T) {
	for _, state := range privateStates {
		t.Run(state.name, func(t *testing.T) {
			f := testrepo.New(t)
			dir := addWorktree(t, f, "private")
			state.make(t, dir)
			expect(t, idle(t, f), dir, Kept, state.reason)
			apply(t, idle(t, f))
			assertStays(t, dir)
		})
	}
}

func TestWorktreeRemoveKeepsStateThatGitStatusDoesNotShow(t *testing.T) {
	for _, state := range privateStates {
		t.Run(state.name, func(t *testing.T) {
			f := testrepo.New(t)
			dir := addWorktree(t, f, "private")
			state.make(t, dir)
			if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil || !strings.Contains(err.Error(), state.reason) {
				t.Fatalf("WorktreeRemove = %v, want a refusal with %q", err, state.reason)
			}
			assertStays(t, dir)
		})
	}
}

func TestAWorktreeWithAnUnfinishedMerge(t *testing.T) {
	f := testrepo.New(t)
	dir := addWorktree(t, f, "merging")
	other := testrepo.Git(t, dir, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "other")
	mustGit(t, dir, "merge", "--quiet", "--no-commit", "--no-ff", other)
	expect(t, idle(t, f), dir, Kept, "it has an unfinished merge")
	apply(t, idle(t, f))
	assertStays(t, dir)

	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err != nil {
		t.Fatalf("WorktreeRemove of a merge that git status shows: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s stays: %v", dir, err)
	}
}
