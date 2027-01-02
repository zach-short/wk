package gitx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestMain(m *testing.M) {
	testrepo.Isolate()
	os.Exit(m.Run())
}

func TestCommonDirMatchesGit(t *testing.T) {
	f := testrepo.New(t)
	wt := filepath.Join(f.Root, "wt")
	f.Git(t, "worktree", "add", "--quiet", "-b", "wk/1", wt)
	rel := filepath.Join(f.Root, "wt-rel")
	addRelativeWorktree(t, f, "wk/2", rel)
	link := filepath.Join(f.Root, "link")
	if err := os.Symlink(filepath.Join(wt, "web"), link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		f.Repo,
		filepath.Join(f.Repo, "web"),
		filepath.Join(f.Repo, "packages", "core"),
		wt,
		filepath.Join(wt, "web"),
		filepath.Join(rel, "web"),
		link,
	} {
		t.Run(dir, func(t *testing.T) {
			want, err := Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				t.Fatal(err)
			}
			got, ok := CommonDir(dir)
			if !ok || got != want {
				t.Errorf("CommonDir = %q, %v; git says %q", got, ok, want)
			}
		})
	}
}

const gitUsageExit = 129

// addRelativeWorktree writes the links itself for git before 2.48, which has no --relative-paths.
func addRelativeWorktree(t *testing.T, f testrepo.Fixture, branch, dir string) {
	t.Helper()
	err := exec.Command("git", "-C", f.Repo, "worktree", "add", "--quiet", "--relative-paths", "-b", branch, dir).Run()
	if err == nil {
		return
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != gitUsageExit {
		t.Fatal(err)
	}
	f.Git(t, "worktree", "add", "--quiet", "-b", branch, dir)
	admin := testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir")
	writeRelative(t, filepath.Join(dir, ".git"), "gitdir: ", dir, admin)
	writeRelative(t, filepath.Join(admin, "gitdir"), "", admin, filepath.Join(dir, ".git"))
}

func writeRelative(t *testing.T, file, prefix, from, to string) {
	t.Helper()
	rel, err := filepath.Rel(from, to)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(prefix+rel+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCommonDirLeavesTheOpenCasesToGit(t *testing.T) {
	f := testrepo.New(t)
	outside := t.TempDir()
	bare := filepath.Join(t.TempDir(), "bare.git")
	testrepo.Git(t, f.Root, "init", "--quiet", "--bare", bare)
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("not a gitdir line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, env string }{
		{"no repository above", outside, ""},
		{"a bare repository", bare, ""},
		{"a .git file it cannot read", broken, ""},
		{"a relative path", "demo", ""},
		{"GIT_DIR set", f.Repo, "GIT_DIR"},
		{"GIT_CEILING_DIRECTORIES set", f.Repo, "GIT_CEILING_DIRECTORIES"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv(tc.env, filepath.Join(f.Repo, ".git"))
			}
			if got, ok := CommonDir(tc.dir); ok {
				t.Errorf("CommonDir(%q) = %q, true; want it left to git", tc.dir, got)
			}
		})
	}
}

func TestCommonDirAgreesWithGitOnGitDirectoriesAndLinks(t *testing.T) {
	f := testrepo.New(t)
	inner := filepath.Join(f.Repo, "inner.git")
	f.Git(t, "init", "--quiet", "--bare", inner)
	other := filepath.Join(f.Root, "other")
	testrepo.Git(t, f.Root, "init", "--quiet", "--initial-branch=main", other)
	testrepo.Git(t, other, "commit", "--quiet", "--allow-empty", "-m", "init")
	f.Git(t, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", other, "sub")

	linked := testrepo.New(t)
	wt := filepath.Join(linked.Root, "wt")
	linked.Git(t, "worktree", "add", "--quiet", "-b", "wk/1", wt)
	moved := filepath.Join(linked.Root, "elsewhere", "worktrees")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(linked.Repo, ".git", "worktrees"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(linked.Repo, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}

	broken := map[string]func(gitdir string) error{
		"garbage-head": func(g string) error { return os.WriteFile(filepath.Join(g, "HEAD"), []byte("garbage\n"), 0o644) },
		"head-dir": func(g string) error {
			if err := os.Remove(filepath.Join(g, "HEAD")); err != nil {
				return err
			}
			return os.Mkdir(filepath.Join(g, "HEAD"), 0o755)
		},
		"head-outside-refs": func(g string) error { return os.WriteFile(filepath.Join(g, "HEAD"), []byte("ref: foo/bar\n"), 0o644) },
		"refs-file": func(g string) error {
			if err := os.RemoveAll(filepath.Join(g, "refs")); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(g, "refs"), nil, 0o644)
		},
	}
	dirs := []string{
		inner,
		filepath.Join(inner, "objects"),
		filepath.Join(f.Repo, ".git", "modules", "sub"),
		filepath.Join(f.Repo, ".git", "refs"),
		filepath.Join(f.Repo, "sub"),
		wt,
	}
	for name, breakIt := range broken {
		d := filepath.Join(f.Repo, name)
		f.Git(t, "init", "--quiet", d)
		if err := breakIt(filepath.Join(d, ".git")); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
	}
	for _, dir := range dirs {
		t.Run(dir, func(t *testing.T) {
			want, err := Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
			got, ok := CommonDir(dir)
			switch {
			case err != nil && ok:
				t.Errorf("CommonDir = %q, true; git fails: %v", got, err)
			case err == nil && ok && got != want:
				t.Errorf("CommonDir = %q; git says %q", got, want)
			}
		})
	}
}
