package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func oldValueInTheLog(t *testing.T, dir, log string) string {
	t.Helper()
	only := commitOutsideHead(t, dir)
	head := testrepo.Git(t, dir, "rev-parse", "HEAD")
	gitDir := testrepo.Git(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "logs/"+log)
	put(t, filepath.Dir(gitDir), filepath.Base(gitDir), only+" "+head+" Someone <s@invalid> 1798761600 +0000\treset: moving to main\n", 0o644)
	return only
}

func TestALogNamesItsOldValues(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	inHead := oldValueInTheLog(t, dir, "HEAD")
	named, err := unlimited.NamedCommits(dir)
	if err != nil || !slices.Contains(named, inHead) {
		t.Fatalf("NamedCommits = %q, %v; want %s in it", named, err, inHead)
	}
	branch := "refs/heads/topic"
	testrepo.Git(t, dir, "switch", "--quiet", "--create", "topic")
	testrepo.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "another")
	inBranch := oldValueInTheLog(t, dir, branch)
	named, err = unlimited.LogCommits(f.Repo, branch)
	if err != nil || !slices.Contains(named, inBranch) || len(named) != 2 {
		t.Fatalf("LogCommits = %q, %v; want %s and HEAD", named, err, inBranch)
	}
}

func TestALogOfAPrivateReferenceCounts(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	only := oldValueInTheLog(t, dir, "refs/worktree/gone")
	if named, err := unlimited.NamedCommits(dir); err != nil || !slices.Contains(named, only) {
		t.Fatalf("NamedCommits = %q, %v; want %s in it", named, err, only)
	}
}

func TestALogThatCannotBeReadIsAnError(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	log := testrepo.Git(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(log, log); err != nil {
		t.Fatal(err)
	}
	if named, err := unlimited.NamedCommits(dir); err == nil {
		t.Fatalf("NamedCommits = %q, want an error", named)
	}
}

func TestALogInAReftableRepositoryNamesItsOldValues(t *testing.T) {
	f := testrepo.New(t)
	if _, err := Run(f.Repo, "refs", "migrate", "--ref-format=reftable"); err != nil {
		t.Skipf("this git cannot use reftable: %v", err)
	}
	dir := linkedWorktree(t, f)
	testrepo.Git(t, dir, "switch", "--quiet", "--create", "topic")
	testrepo.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "only here")
	only := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "reflog", "expire", "--expire=now", "--all")
	testrepo.Git(t, dir, "reset", "--quiet", "--hard", "HEAD~1")
	for name, read := range map[string]func() ([]string, error){
		"NamedCommits": func() ([]string, error) { return unlimited.NamedCommits(dir) },
		"LogCommits":   func() ([]string, error) { return unlimited.LogCommits(f.Repo, "refs/heads/topic") },
	} {
		if named, err := read(); err != nil || !slices.Contains(named, only) {
			t.Errorf("%s = %q, %v; want %s in it", name, named, err, only)
		}
	}
}

func TestNotInKnowsATagAndLeavesOutWhatIsNoCommit(t *testing.T) {
	f := testrepo.New(t)
	only := commitOutsideHead(t, f.Repo)
	testrepo.Git(t, f.Repo, "tag", "--annotate", "--message=one", "v1", only)
	tag := testrepo.Git(t, f.Repo, "rev-parse", "v1")
	tree := testrepo.Git(t, f.Repo, "rev-parse", "HEAD^{tree}")
	gone := "1234567890123456789012345678901234567890"
	outside, err := unlimited.NotIn(f.Repo, []string{tag, tree, gone, testrepo.Git(t, f.Repo, "rev-parse", "HEAD")}, "HEAD")
	expectPaths(t, "NotIn", outside, err, tag)
}

func TestUpdateRefsDoesNotFollowAnAlias(t *testing.T) {
	f := testrepo.New(t)
	tip := testrepo.Git(t, f.Repo, "rev-parse", "HEAD")
	testrepo.Git(t, f.Repo, "branch", "release")
	testrepo.Git(t, f.Repo, "symbolic-ref", "refs/heads/alias", "refs/heads/release")
	if err := UpdateRefs(f.Repo, []string{"delete refs/heads/alias " + tip}, nil); err != nil {
		t.Fatal(err)
	}
	if !BranchExists(f.Repo, "release") {
		t.Fatal("the target of the alias is gone")
	}
}
