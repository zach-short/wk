package gitx

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func linkedWorktree(t *testing.T, f testrepo.Fixture) string {
	t.Helper()
	dir := filepath.Join(f.Root, "linked")
	f.Git(t, "worktree", "add", "--quiet", "--detach", dir)
	return dir
}

func TestPrivateRefsAreThoseOfOneWorktree(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	refs, err := unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs of a new worktree", refs, err)

	testrepo.Git(t, dir, "update-ref", "refs/worktree/backup", "HEAD")
	testrepo.Git(t, dir, "update-ref", "refs/bisect/bad", "HEAD")
	refs, err = unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs", refs, err, "refs/bisect/bad", "refs/worktree/backup")
	refs, err = unlimited.PrivateRefs(f.Repo)
	expectPaths(t, "PrivateRefs of the main checkout", refs, err)
}

func TestADamagedPrivateRefIsListed(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	put(t, testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "refs/worktree/backup", "4b825dc6\n", 0o644)
	refs, err := unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs", refs, err, "refs/worktree/backup")
}

func TestPrivateRefsInAReftableRepository(t *testing.T) {
	f := testrepo.New(t)
	if _, err := Run(f.Repo, "refs", "migrate", "--ref-format=reftable"); err != nil {
		t.Skipf("this git cannot use reftable: %v", err)
	}
	dir := linkedWorktree(t, f)
	refs, err := unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs of a new worktree", refs, err)
	testrepo.Git(t, dir, "update-ref", "refs/worktree/backup", "HEAD")
	testrepo.Git(t, dir, "update-ref", "MERGE_AUTOSTASH", commitOutsideHead(t, dir))
	refs, err = unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs", refs, err, "MERGE_AUTOSTASH", "refs/worktree/backup")

	testrepo.Git(t, dir, "update-ref", "CHERRY_PICK_HEAD", "HEAD")
	name, err := unlimited.UnfinishedOperation(dir)
	if err != nil || name != "cherry-pick" {
		t.Fatalf("UnfinishedOperation = %q, %v", name, err)
	}
}

func commitOutsideHead(t *testing.T, dir string) string {
	t.Helper()
	return testrepo.Git(t, dir, "commit-tree", "-m", "only here", "HEAD^{tree}")
}

func TestARootRefCountsWhenHeadDoesNotContainIt(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	only := commitOutsideHead(t, dir)
	for _, name := range []string{"MERGE_AUTOSTASH", "MY_BACKUP", "ORIG_HEAD", "AUTO_MERGE"} {
		testrepo.Git(t, dir, "update-ref", name, only)
	}
	testrepo.Git(t, dir, "update-ref", "MY_BASE", "HEAD")
	put(t, testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "COMMIT_EDITMSG", "a message\n", 0o644)
	refs, err := unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs", refs, err, "MERGE_AUTOSTASH", "MY_BACKUP")
}

func TestADamagedAutostashIsListed(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	put(t, testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "MERGE_AUTOSTASH", "4b825dc6\n", 0o644)
	refs, err := unlimited.PrivateRefs(dir)
	expectPaths(t, "PrivateRefs", refs, err, "MERGE_AUTOSTASH")
}

func TestSettingsOfASparseCheckoutAreNotPrivate(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	settings, err := unlimited.PrivateSettings(dir)
	expectPaths(t, "PrivateSettings of a new worktree", settings, err)
	testrepo.Git(t, dir, "sparse-checkout", "set", "--sparse-index", "web")
	settings, err = unlimited.PrivateSettings(dir)
	expectPaths(t, "PrivateSettings of a sparse checkout", settings, err)
	testrepo.Git(t, dir, "config", "--worktree", "user.name", "Only Here")
	settings, err = unlimited.PrivateSettings(dir)
	expectPaths(t, "PrivateSettings", settings, err, "user.name")
}

func TestDamagedSettingsAreAnError(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	put(t, testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "config.worktree", "[core\n", 0o644)
	if settings, err := unlimited.PrivateSettings(dir); err == nil {
		t.Fatalf("PrivateSettings of a damaged file = %q, want an error", settings)
	}
}

func TestAnUnfinishedOperationHasAName(t *testing.T) {
	f := testrepo.New(t)
	dir := linkedWorktree(t, f)
	gitDir := testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir")
	name, err := unlimited.UnfinishedOperation(dir)
	if err != nil || name != "" {
		t.Fatalf("UnfinishedOperation of a new worktree = %q, %v", name, err)
	}
	must(t, os.Symlink("nowhere", filepath.Join(gitDir, "MERGE_HEAD")))
	name, err = unlimited.UnfinishedOperation(dir)
	if err != nil || name != "merge" {
		t.Fatalf("UnfinishedOperation with a dangling MERGE_HEAD = %q, %v", name, err)
	}
}

func TestNestedRepositoriesAreFoundInTrackedFolders(t *testing.T) {
	f := testrepo.New(t)
	nested, err := unlimited.NestedRepositories(f.Repo)
	expectPaths(t, "NestedRepositories", nested, err)
	testrepo.Git(t, filepath.Join(f.Repo, "web"), "init", "--quiet")
	put(t, f.Repo, "docs/.git", "gitdir: /elsewhere\n", 0o644)
	nested, err = unlimited.NestedRepositories(f.Repo)
	expectPaths(t, "NestedRepositories", nested, err, "docs", "web")
}

func TestGitListsARepositoryInAnUntrackedFolder(t *testing.T) {
	f := testrepo.New(t)
	must(t, os.MkdirAll(filepath.Join(f.Repo, "web/new"), 0o755))
	testrepo.Git(t, filepath.Join(f.Repo, "web/new"), "init", "--quiet")
	dirty, err := DirtyPaths(f.Repo)
	expectPaths(t, "DirtyPaths", dirty, err, "web/new/")
}
