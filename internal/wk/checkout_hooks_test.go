package wk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/settings"
	"github.com/zach-short/wk/internal/testrepo"
)

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitx.Run(dir, args...); err != nil {
		t.Fatal(err)
	}
}

func scheduleCheckout(t *testing.T, home, name, path string) {
	t.Helper()
	writeFile(t, filepath.Join(home, name, scheduledFile), path+"\n")
}

func TestDoctorNeverArchivesTheMachineDiskConfig(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "disk.toml"), "")
	scheduleCheckout(t, home, "disk", filepath.Join(t.TempDir(), "disk"))
	r := onlyRow(t, home)
	if r.Configured || strings.Contains(r.Fix, "disk.toml") {
		t.Fatalf("row = %+v", r)
	}
}

func TestDoctorSuggestsNoInstallThatDisplacesACheckoutOfOneName(t *testing.T) {
	t.Parallel()
	first, second := testrepo.New(t), testrepo.New(t)
	home := t.TempDir()
	for _, repo := range []string{first.Repo, second.Repo} {
		linkWorktree(t, repo)
		openedRepo(t, home, repo)
	}
	for _, scheduled := range []string{"", first.Repo} {
		if scheduled != "" {
			scheduleCheckout(t, home, filepath.Base(scheduled), scheduled)
		}
		d, err := ReadDoctorCoverage(home, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range d.Repos {
			if strings.Contains(r.Fix, "gc schedule install") {
				t.Fatalf("fix = %q", r.Fix)
			}
		}
	}
}

func TestSubagentStopDoesNotWaitForTheAdminLock(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	id := "a0123456789abcdef"
	worktree := filepath.Join(t.TempDir(), "agent-"+id)
	mustGit(t, f.Repo, "worktree", "add", "--quiet", "-b", "agent", worktree)
	openedRepo(t, home, f.Repo)
	lock := takeAdminLockBounded(filepath.Join(home, filepath.Base(f.Repo)), true, func(string) {}, func(string) {})
	defer release(lock)
	start := time.Now()
	got := SubagentStop(home, strings.NewReader(`{"agent_id":"`+id+`","cwd":"`+worktree+`"}`))
	if took := time.Since(start); took >= adminWaitBound || !strings.HasPrefix(got, "marked ") {
		t.Fatalf("%q after %s", got, took)
	}
}

func TestDoctorReportsAScheduledCheckoutWithNoGitDirectory(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	name := filepath.Base(f.Repo)
	writeFile(t, filepath.Join(home, name+".toml"), "")
	scheduleCheckout(t, home, name, f.Repo)
	writeFile(t, filepath.Join(home, name, "template.json"), `{"refreshed_at":"2026-12-01T10:00:00Z"}`)
	if _, err := settings.Install(filepath.Join(f.Repo, settingsFile), doctorExe); err != nil {
		t.Fatal(err)
	}
	if r := onlyRow(t, home); r.Fix != "" {
		t.Fatalf("fix before the loss = %q", r.Fix)
	}
	if err := os.RemoveAll(filepath.Join(f.Repo, ".git")); err != nil {
		t.Fatal(err)
	}
	if r := onlyRow(t, home); !strings.HasPrefix(r.Fix, "git cannot list") {
		t.Fatalf("fix = %q", r.Fix)
	}
}

func TestDoctorListsACheckoutWithASeparateGitDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	checkout, store := filepath.Join(root, "work"), filepath.Join(root, "stores", "work.git")
	writeFile(t, filepath.Join(root, "stores", "keep"), "")
	mustGit(t, root, "init", "--quiet", "--separate-git-dir="+store, checkout)
	mustGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet", "--allow-empty", "-m", "c")
	linkWorktree(t, checkout)
	home := t.TempDir()
	openedRepo(t, home, checkout)
	for _, scheduled := range []string{"", store} {
		if scheduled != "" {
			scheduleCheckout(t, home, "stores", scheduled)
		}
		r := onlyRow(t, home)
		if !sameFolder(r.Path, checkout) || r.LinkedWorktrees == nil || *r.LinkedWorktrees != 1 || r.Scheduled != (scheduled != "") {
			t.Fatalf("row = %+v", r)
		}
	}
}

func TestDoctorIgnoresADirectoryInTheRecordStore(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	openedRepo(t, home, f.Repo)
	writeFile(t, filepath.Join(home, filepath.Base(f.Repo), checkoutsDir, "unrelated", "file"), "")
	onlyRow(t, home)
}

func TestASymlinkAliasMakesNoSecondRecord(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(f.Repo, alias); err != nil {
		t.Fatal(err)
	}
	recordCheckout(home, "demo", f.Repo)
	recordCheckout(home, "demo", alias)
	paths, err := recordedCheckouts(filepath.Join(home, "demo"))
	if err != nil || len(paths) != 1 || paths[0] != canonical(f.Repo) {
		t.Fatalf("paths = %q, %v", paths, err)
	}
}

func TestDoctorListsACheckoutPathWithANewline(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	checkout := filepath.Join(root, "two\nlines", "repo")
	writeFile(t, filepath.Join(checkout, "keep"), "")
	mustGit(t, checkout, "init", "--quiet")
	mustGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet", "--allow-empty", "-m", "c")
	home := t.TempDir()
	if _, err := Open(home, linkWorktree(t, checkout), io.Discard); err != nil {
		t.Fatal(err)
	}
	r := onlyRow(t, home)
	if !sameFolder(r.Path, checkout) || r.LinkedWorktrees == nil || *r.LinkedWorktrees != 1 {
		t.Fatalf("row = %+v", r)
	}
}
