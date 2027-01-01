package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Git keeps these references in the git directory of one worktree, and deletes them with it.
var privateRefFolders = []string{"refs/bisect", "refs/rewritten", "refs/worktree"}

var unfinishedOperations = []struct{ file, name string }{
	{"rebase-merge", "rebase"},
	{"rebase-apply", "rebase"},
	{"MERGE_HEAD", "merge"},
	{"CHERRY_PICK_HEAD", "cherry-pick"},
	{"REVERT_HEAD", "revert"},
	{"sequencer", "cherry-pick or revert"},
	{"BISECT_LOG", "bisect"},
}

// PrivateRefs lists the references that only the worktree dir has, sorted. It reads the folders
// as well as for-each-ref, which leaves out a damaged reference and exits 0.
func (r *Reader) PrivateRefs(dir string) ([]string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return nil, err
	}
	out, err := r.Run(dir, append([]string{"for-each-ref", "--format=%(refname)"}, privateRefFolders...)...)
	if err != nil {
		return nil, err
	}
	refs := strings.Fields(out)
	for _, folder := range privateRefFolders {
		err := filepath.WalkDir(filepath.Join(gitDir, filepath.FromSlash(folder)), func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || d.IsDir() {
				return err
			}
			name, err := filepath.Rel(gitDir, p)
			refs = append(refs, filepath.ToSlash(name))
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs), nil
}

// UnfinishedOperation names the merge, rebase or similar operation that waits in the worktree
// dir, or returns "". A clean working tree can have one, and only its git directory says so.
func (r *Reader) UnfinishedOperation(dir string) (string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return "", err
	}
	for _, operation := range unfinishedOperations {
		switch found, err := present(filepath.Join(gitDir, operation.file)); {
		case err != nil:
			return "", err
		case found:
			return operation.name, nil
		}
	}
	return "", nil
}

// NestedRepositories lists the folders of tracked files in dir that hold a git repository of
// their own, sorted. Git reports nothing about such a repository, and deletes it with dir. It
// does report one in an untracked folder.
func (r *Reader) NestedRepositories(dir string) ([]string, error) {
	tracked, err := r.nulList(dir, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	checked := map[string]bool{".": true}
	var nested []string
	for _, file := range tracked {
		for folder := path.Dir(file); !checked[folder]; folder = path.Dir(folder) {
			checked[folder] = true
			found, err := present(filepath.Join(dir, filepath.FromSlash(folder), ".git"))
			if err != nil {
				return nil, err
			}
			if found {
				nested = append(nested, folder)
			}
		}
	}
	slices.Sort(nested)
	return nested, nil
}

func present(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	return err == nil, err
}
