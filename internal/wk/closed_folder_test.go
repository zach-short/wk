package wk

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func closeFolder(t *testing.T, folder string) {
	t.Helper()
	if testrepo.IgnoresFileModes() {
		t.Skip("root opens every folder")
	}
	if err := os.Chmod(folder, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
}

func TestGCKeepsAWorktreeWithAFolderThatGitCannotOpen(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	closed := addWorktree(t, f, "closed")
	writeIn(t, closed, "notes/draft.md", "a draft\n")
	closeFolder(t, filepath.Join(closed, "notes"))
	clean := addWorktree(t, f, "clean")

	expect(t, e, closed, KeptForLanding, "1 changed path")
	expect(t, e, clean, Removable, "clean and idle")
	apply(t, e)
	assertStays(t, closed)
	if _, err := os.Stat(filepath.Join(closed, ".git")); err != nil {
		t.Error(err)
	}
	assertGone(t, f, clean)
}

func TestWorktreeRemoveKeepsAWorktreeWithAFolderThatGitCannotOpen(t *testing.T) {
	f, _, dir := ignoring(t)
	writeIn(t, dir, ".env", "SECRET=only-here\n")
	writeIn(t, dir, "notes/draft.md", "a draft\n")
	closeFolder(t, filepath.Join(dir, "notes"))
	_, err := WorktreeRemove(f.Home, removeInput(t, dir))
	if err == nil || !strings.Contains(err.Error(), "git cannot open 1 folder in it, such as notes/") {
		t.Fatalf("err = %v", err)
	}
	assertStays(t, dir)
	if _, err := os.Stat(filepath.Join(dir, ".env")); err != nil {
		t.Error(err)
	}
}

func TestSubmitSaysThatItLeavesOutAFolderThatGitCannotOpen(t *testing.T) {
	f := testrepo.New(t)
	var log bytes.Buffer
	e, err := Open(f.Home, f.Repo, &log)
	if err != nil {
		t.Fatal(err)
	}
	dir := addWorktree(t, f, "closed")
	writeIn(t, dir, "notes/draft.md", "a draft\n")
	closeFolder(t, filepath.Join(dir, "notes"))
	if err := e.sayIncluded(dir); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"leaves out notes/, because git cannot open it", "carries no change of its own"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log has no %q:\n%s", want, log.String())
		}
	}
	if strings.Contains(log.String(), "includes ") {
		t.Errorf("the log includes the closed folder:\n%s", log.String())
	}
}
