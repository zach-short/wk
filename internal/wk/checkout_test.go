package wk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

func openedRepo(t *testing.T, home, dir string) {
	t.Helper()
	if _, err := Open(home, dir, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func linkWorktree(t *testing.T, repo string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "linked")
	if _, err := gitx.Run(repo, "worktree", "add", "--quiet", "-b", "linked", path); err != nil {
		t.Fatal(err)
	}
	return path
}

func onlyRow(t *testing.T, home string) RepoHealth {
	t.Helper()
	d, err := ReadDoctorCoverage(home, true)
	if err != nil || len(d.Repos) != 1 {
		t.Fatalf("doctor = %+v, %v", d, err)
	}
	return d.Repos[0]
}

func TestOpenRecordsTheMainCheckoutFromALinkedWorktree(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	openedRepo(t, home, linkWorktree(t, f.Repo))
	r := onlyRow(t, home)
	if !sameFolder(r.Path, f.Repo) || r.Configured || r.LinkedWorktrees == nil || *r.LinkedWorktrees != 1 {
		t.Fatalf("row = %+v", r)
	}
	if !strings.Contains(r.Fix, f.Repo) || !strings.Contains(r.Fix, "gc schedule install") {
		t.Fatalf("fix = %q", r.Fix)
	}
}

func TestDoctorWantsNothingWithNoLinkedWorktree(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	openedRepo(t, home, f.Repo)
	if r := onlyRow(t, home); r.Fix != "" {
		t.Fatalf("fix = %q", r.Fix)
	}
}

func TestDoctorListsBothRepositoriesOfOneName(t *testing.T) {
	t.Parallel()
	first, second := testrepo.New(t), testrepo.New(t)
	home := t.TempDir()
	openedRepo(t, home, first.Repo)
	openedRepo(t, home, second.Repo)
	d, err := ReadDoctorCoverage(home, true)
	if err != nil || len(d.Repos) != 2 || d.Repos[0].Path == d.Repos[1].Path {
		t.Fatalf("doctor = %+v, %v", d, err)
	}
}

func TestDoctorReportsARecordedCheckoutThatIsGone(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	openedRepo(t, home, f.Repo)
	if err := os.RemoveAll(f.Repo); err != nil {
		t.Fatal(err)
	}
	r := onlyRow(t, home)
	if r.FolderExists == nil || *r.FolderExists || r.LinkedWorktrees != nil || r.Fix == "" {
		t.Fatalf("row = %+v", r)
	}
}

func TestDoctorListsOnlyRepositoryState(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "old", "git-admin.lock"), "")
	writeFile(t, filepath.Join(home, "slots", "runs.log"), "")
	writeFile(t, filepath.Join(home, "backup", "notes"), "")
	writeFile(t, filepath.Join(home, "disk.toml"), "")
	writeFile(t, filepath.Join(home, "machine.toml"), "")
	r := onlyRow(t, home)
	if r.Name != "old" || r.Path != "" || r.LinkedWorktrees != nil || !strings.Contains(r.Fix, "wk --repo") {
		t.Fatalf("row = %+v", r)
	}
}

func TestFailingToRecordDoesNotFailOpen(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, filepath.Base(f.Repo), checkoutsDir), "a file, not a folder")
	openedRepo(t, home, f.Repo)
}
