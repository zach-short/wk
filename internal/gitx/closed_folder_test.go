package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func closeFolder(t *testing.T, folder string) {
	t.Helper()
	if testrepo.IgnoresFileModes() {
		t.Skip("root opens every folder")
	}
	must(t, os.Chmod(folder, 0))
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
}

func expectPaths(t *testing.T, what string, got []string, err error, want ...string) {
	t.Helper()
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%s = %q, %v; want %q", what, got, err, want)
	}
}

func TestAFolderThatGitCannotOpenIsDirty(t *testing.T) {
	for _, folder := range []string{"notes", "web/notes", "it's': odd", "nöte ? 1"} {
		t.Run(folder, func(t *testing.T) {
			f := testrepo.New(t)
			put(t, f.Repo, "README.md", "edited\n", 0o644)
			put(t, f.Repo, "zz.md", "a draft\n", 0o644)
			put(t, f.Repo, folder+"/draft.md", "a draft\n", 0o644)
			closeFolder(t, filepath.Join(f.Repo, folder))

			dirty, err := DirtyPaths(f.Repo)
			want := []string{"README.md", folder + "/", "zz.md"}
			slices.Sort(want)
			expectPaths(t, "DirtyPaths", dirty, err, want...)
			untracked, err := new(Reader).Untracked(f.Repo)
			expectPaths(t, "Untracked", untracked, err, "zz.md", folder+"/")
			closed, err := ClosedFolders(f.Repo)
			expectPaths(t, "ClosedFolders", closed, err, folder+"/")
		})
	}
}

func TestAClosedFolderIsFoundInAnyLanguage(t *testing.T) {
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	t.Setenv("LANGUAGE", "fr")
	f := testrepo.New(t)
	put(t, f.Repo, "notes/draft.md", "a draft\n", 0o644)
	closeFolder(t, filepath.Join(f.Repo, "notes"))
	dirty, err := DirtyPaths(f.Repo)
	expectPaths(t, "DirtyPaths", dirty, err, "notes/")
}

func TestAClosedFolderWithANameThatGitChangesIsAnError(t *testing.T) {
	f := testrepo.New(t)
	put(t, f.Repo, "no\ntes/draft.md", "a draft\n", 0o644)
	closeFolder(t, filepath.Join(f.Repo, "no\ntes"))
	if dirty, err := DirtyPaths(f.Repo); err == nil {
		t.Fatalf("DirtyPaths = %q and no error", dirty)
	}
}

func TestOtherWarningsAndIgnoredFoldersAreNotDirty(t *testing.T) {
	f := testrepo.New(t)
	put(t, f.Repo, "node_modules/x.js", "ignored\n", 0o644)
	closeFolder(t, filepath.Join(f.Repo, "node_modules"))
	f.Git(t, "config", "core.autocrlf", "input")
	f.Git(t, "config", "core.safecrlf", "warn")
	put(t, f.Repo, "README.md", "edited\r\n", 0o644)
	dirty, err := DirtyPaths(f.Repo)
	expectPaths(t, "DirtyPaths", dirty, err, "README.md")
	closed, err := ClosedFolders(f.Repo)
	expectPaths(t, "ClosedFolders", closed, err)
}

func TestResolveKeepsALineBreakInThePathOfTheMainCheckout(t *testing.T) {
	f := testrepo.New(t)
	odd := f.Repo + "\ncopy"
	testrepo.Git(t, f.Root, "clone", "--quiet", f.Repo, odd)
	repo, err := Resolve(odd)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(odd)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Primary != want {
		t.Fatalf("Primary = %q, want %q", repo.Primary, want)
	}
}
