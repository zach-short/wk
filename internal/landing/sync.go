package landing

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/zach-short/wk/internal/gitx"
)

func Sync(workspace, base, tip string) ([]string, error) {
	if err := notPrimary(workspace); err != nil {
		return nil, err
	}
	head, branch, err := headOf(workspace)
	if err != nil {
		return nil, err
	}
	if !gitx.IsAncestor(workspace, head, tip) {
		return nil, fmt.Errorf("%s is at %s, which is not an ancestor of %s: it has commits of its own, and sync moves the branch without them", branch, head, tip)
	}
	tree, err := workTree(workspace)
	if err != nil {
		return nil, err
	}
	result, conflicts, err := Predict(workspace, base, tip, tree)
	if err != nil {
		return nil, err
	}
	if _, err := gitx.Run(workspace, "read-tree", "-u", "--reset", result); err != nil {
		return nil, err
	}
	if _, err := gitx.Run(workspace, "update-ref", branch, tip, head); err != nil {
		return nil, fmt.Errorf("%s is no longer at %s, where sync read it, so it was not moved; the working tree and the index hold the merge of %s: run wk sync again (%w)", branch, head, tip, err)
	}
	if _, err := gitx.Run(workspace, "reset", "-q"); err != nil {
		return nil, fmt.Errorf("%s moved to %s, but the index still holds the merged tree: run git reset -q in %s (%w)", branch, tip, workspace, err)
	}
	return conflicts, nil
}

func notPrimary(workspace string) error {
	repo, err := gitx.Resolve(workspace)
	if err != nil {
		return err
	}
	top, err := gitx.Run(workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if realPath(top) == realPath(repo.Primary) {
		return fmt.Errorf("%s is the repository's main checkout, and wk sync runs in a workspace", workspace)
	}
	return nil
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func headOf(workspace string) (head, branch string, err error) {
	head, err = gitx.Run(workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", "", err
	}
	branch, err = gitx.Run(workspace, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("%s has a detached HEAD, and sync moves a branch", workspace)
	}
	return head, branch, nil
}

func workTree(workspace string) (string, error) {
	gitDir, err := gitx.GitDir(workspace)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(gitDir, "wk-sync-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	for _, args := range [][]string{{"read-tree", "HEAD"}, {"add", "-A"}} {
		if _, _, err := run(workspace, env, args...); err != nil {
			return "", err
		}
	}
	tree, _, err := run(workspace, env, "write-tree")
	return tree, err
}
