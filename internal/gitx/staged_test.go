package gitx

import (
	"slices"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestStagedSeesASubmodulePointerThatIsSetToIgnoreAll(t *testing.T) {
	f := testrepo.New(t)
	first := f.Git(t, "rev-parse", "HEAD")
	f.Write(t, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	f.Git(t, "add", ".gitmodules")
	f.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+first+",sub")
	f.Git(t, "commit", "--quiet", "-m", "add sub")
	f.Git(t, "update-index", "--cacheinfo", "160000,"+f.Git(t, "rev-parse", "HEAD")+",sub")

	staged, err := Staged(f.Repo)

	if err != nil || !slices.Equal(staged, []string{"sub"}) {
		t.Fatalf("Staged = %q, %v; want sub", staged, err)
	}
}
