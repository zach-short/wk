package wk

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func addDetached(t *testing.T, f testrepo.Fixture, name string) string {
	t.Helper()
	dir := filepath.Join(f.Repo, ".claude/worktrees", name)
	f.Git(t, "worktree", "add", "--quiet", "--detach", dir, "main")
	return dir
}

func TestGCKeepsTheEntryThatHoldsTheOnlyCopyOfACommit(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	holder, saved, landed := addDetached(t, f, "holder"), addDetached(t, f, "saved"), addDetached(t, f, "landed")
	for _, dir := range []string{holder, saved} {
		writeIn(t, dir, "work.txt", "unlanded in "+filepath.Base(dir)+"\n")
		commitIn(t, dir, "only here")
	}
	head := testrepo.Git(t, holder, "rev-parse", "HEAD")
	f.Git(t, "branch", "saved", testrepo.Git(t, saved, "rev-parse", "HEAD"))
	for _, dir := range []string{holder, saved, landed} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, e, holder, Kept, "git branch <name> "+shortHash(head))
	apply(t, e)
	if err := e.RemoveDead(io.Discard, holder); err == nil {
		t.Error("the entry of holder was cleared")
	}
	clearDead(t, e, saved)
	clearDead(t, e, landed)
	list := f.Git(t, "worktree", "list", "--porcelain")
	if !strings.Contains(list, head) {
		t.Error("nothing holds the commit now")
	}
	for _, dir := range []string{saved, landed} {
		if strings.Contains(list, dir+"\n") {
			t.Errorf("the entry of %s stays, and it holds no commit alone", filepath.Base(dir))
		}
	}
}

func TestGCLeavesNoLockOnAnEntryThatItKeeps(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	holder, gone := addDetached(t, f, "holder"), addDetached(t, f, "gone")
	writeIn(t, holder, "work.txt", "unlanded\n")
	commitIn(t, holder, "only here")
	head := testrepo.Git(t, holder, "rev-parse", "HEAD")
	for _, dir := range []string{holder, gone} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	f.Git(t, "worktree", "lock", "--reason", heldDuringPrune, holder)
	apply(t, e)
	clearDead(t, e, gone)
	list := f.Git(t, "worktree", "list", "--porcelain")
	if !strings.Contains(list, holder+"\n") || strings.Contains(list, gone+"\n") || strings.Contains(list, "locked") {
		t.Fatalf("want only the entry of holder, without a lock:\n%s", list)
	}
	f.Git(t, "branch", "saved", head)
	clearDead(t, e, holder)
	if strings.Contains(f.Git(t, "worktree", "list", "--porcelain"), holder+"\n") {
		t.Fatal("the entry stays after a branch saved its commit")
	}
}

func TestGCKeepsAFolderThatComesBackBeforeItsEntryIsCleared(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	f.Write(t, ".gitignore", "late.env\n")
	f.Commit(t, "ignore late.env")
	e := idle(t, f)
	dir := addWorktree(t, f, "volume")
	writeIn(t, dir, "late.env", "only here\n")
	away := filepath.Join(t.TempDir(), "away")
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	w := judgments(t, e)[dir].Worktree
	if err := os.Rename(away, dir); err != nil {
		t.Fatal(err)
	}
	if err := e.clearEntry(w); err == nil {
		t.Error("the entry counts as cleared")
	}
	assertStays(t, filepath.Join(dir, "late.env"))
}

func TestGCClearsTheEntryOfAFolderWithoutItsGitFile(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "nogit")
	writeIn(t, dir, "notes.md", "only here\n")
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	apply(t, e)
	clearDead(t, e, dir)
	assertStays(t, filepath.Join(dir, "notes.md"))
	if strings.Contains(f.Git(t, "worktree", "list", "--porcelain"), dir+"\n") {
		t.Fatal("the entry stays")
	}
}

func TestGCKeepsADetachedHeadThatOnlyItsContentLanded(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addDetached(t, f, "again")
	writeIn(t, dir, "proto.go", "package proto\n")
	commitIn(t, dir, "try it")
	testrepo.Git(t, dir, "rm", "--quiet", "proto.go")
	testrepo.Git(t, dir, "commit", "--quiet", "--no-verify", "-m", "start again")
	expect(t, e, dir, Kept, "its detached HEAD has commits")

	f.Git(t, "branch", "saved", testrepo.Git(t, dir, "rev-parse", "HEAD"))
	expect(t, e, dir, Removable, "by content only")
}

func TestGCKeepsAFileInTheFolderOfAnUninitializedSubmodule(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	head := f.Git(t, "rev-parse", "HEAD")
	f.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
	f.Git(t, "commit", "--quiet", "--no-verify", "-m", "add a submodule entry")
	e := idle(t, f)
	empty, notes := addWorktree(t, f, "empty"), addWorktree(t, f, "notes")
	writeIn(t, notes, "sub/notes.md", "only here\n")
	expect(t, e, empty, Removable, "")
	apply(t, e)
	assertStays(t, filepath.Join(notes, "sub/notes.md"))
}

// The wrapper answers the list of ignored files of the re-check and then works in the worktree once.
func TestGCKeepsAWorktreeThatChangesAfterTheRecheck(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	for name, work := range map[string]string{
		"commit":       `%[1]q -c user.name=t -c user.email=t -C %[2]q commit --quiet --no-verify --allow-empty -m late >/dev/null`,
		"ignored file": `echo only-copy > %[2]q/late.env`,
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			f.Write(t, ".gitignore", "late.env\n")
			f.Commit(t, "ignore late.env")
			e := idle(t, f)
			dir := addDetached(t, f, "late")
			w := judgments(t, e)[dir].Worktree
			bin := t.TempDir()
			script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *'/late ls-files --others --ignored'*)\n%[1]q \"$@\"; code=$?\nif mkdir %[2]q 2>/dev/null; then "+
				fmt.Sprintf(work, git, dir)+"; fi\nexit $code;; esac\nexec %[1]q \"$@\"\n", git, filepath.Join(bin, "once"))
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
			removed, err := e.removeOne(io.Discard, w)
			if _, statErr := os.Stat(filepath.Join(bin, "once")); statErr != nil {
				t.Fatal("the wrapper did not see the list of ignored files")
			}
			if err != nil || removed {
				t.Fatalf("removed = %v, err = %v; want it kept", removed, err)
			}
			assertStays(t, dir)
		})
	}
}
