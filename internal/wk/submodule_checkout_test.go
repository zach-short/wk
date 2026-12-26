package wk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func commitSubmodule(t *testing.T, parent string) string {
	t.Helper()
	source := testrepo.New(t).Repo
	mustGit(t, parent, "-c", "protocol.file.allow=always", "submodule", "add", "--quiet", source, "sub")
	return filepath.Join(parent, "sub")
}

func submoduleCheckoutRecordFromHook(t *testing.T, home, name, dir string) {
	t.Helper()
	common, err := commonDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	recordMainCheckout(nil, home, name, dir, common)
}

func submoduleCheckoutAssertNothingRecorded(t *testing.T, home, name string) {
	t.Helper()
	paths, err := recordedCheckouts(filepath.Join(home, name))
	if err != nil || len(paths) != 0 {
		t.Fatalf("recorded = %q, %v", paths, err)
	}
}

func TestSubmoduleInsideALinkedWorktreeIsNotRecordedAsMainCheckout(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	linked := linkWorktree(t, f.Repo)
	sub := commitSubmodule(t, linked)
	submoduleCheckoutRecordFromHook(t, home, "demo", sub)
	submoduleCheckoutAssertNothingRecorded(t, home, "demo")
	if isMainCheckout(sub) {
		t.Fatalf("isMainCheckout(%q) = true", sub)
	}
}

func TestSubmoduleOfARepositoryWithASeparateGitDirIsNotRecordedAsMainCheckout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	checkout, store := filepath.Join(root, "work"), filepath.Join(root, "stores", "work.git")
	writeFile(t, filepath.Join(root, "stores", "keep"), "")
	mustGit(t, root, "init", "--quiet", "--separate-git-dir="+store, checkout)
	mustGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet", "--allow-empty", "-m", "c")
	sub := commitSubmodule(t, checkout)
	home := t.TempDir()
	submoduleCheckoutRecordFromHook(t, home, "work", sub)
	submoduleCheckoutAssertNothingRecorded(t, home, "work")
	if isMainCheckout(sub) {
		t.Fatalf("isMainCheckout(%q) = true", sub)
	}
}

func TestSeparateGitDirCheckoutIsStillRecorded(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	checkout, store := filepath.Join(root, "work"), filepath.Join(root, "stores", "work.git")
	writeFile(t, filepath.Join(root, "stores", "keep"), "")
	mustGit(t, root, "init", "--quiet", "--separate-git-dir="+store, checkout)
	mustGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet", "--allow-empty", "-m", "c")
	home := t.TempDir()
	submoduleCheckoutRecordFromHook(t, home, "work", checkout)
	paths, err := recordedCheckouts(filepath.Join(home, "work"))
	if err != nil || len(paths) != 1 || !sameFolder(paths[0], checkout) {
		t.Fatalf("paths = %q, %v", paths, err)
	}
}

func TestDoctorSuggestsScheduleInstallWhenTheSameNamedCheckoutIsGone(t *testing.T) {
	t.Parallel()
	live, gone := testrepo.New(t), testrepo.New(t)
	home := t.TempDir()
	linkWorktree(t, live.Repo)
	openedRepo(t, home, live.Repo)
	openedRepo(t, home, gone.Repo)
	if err := os.RemoveAll(gone.Repo); err != nil {
		t.Fatal(err)
	}
	d, err := ReadDoctorCoverage(home, true)
	if err != nil || len(d.Repos) != 2 {
		t.Fatalf("doctor = %+v, %v", d, err)
	}
	for _, r := range d.Repos {
		if sameFolder(r.Path, live.Repo) {
			if !strings.Contains(r.Fix, "gc schedule install") || strings.Contains(r.Fix, "another checkout") {
				t.Fatalf("fix = %q", r.Fix)
			}
			return
		}
	}
	t.Fatalf("no row for %s: %+v", live.Repo, d.Repos)
}
