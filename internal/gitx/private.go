package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// Git keeps these references in the git directory of one worktree, and deletes them with it.
var privateRefFolders = []string{"refs/bisect", "refs/rewritten", "refs/worktree"}

// Git keeps work under these names at the top of the git directory of one worktree.
var privateRootRefs = []string{"MERGE_AUTOSTASH", "NOTES_MERGE_PARTIAL", "NOTES_MERGE_REF"}

// Git writes these root references by itself. The commit of HEAD is judged elsewhere, the others
// repeat a fetch or an operation that UnfinishedOperation names, and ORIG_HEAD is also in the reflog.
var ownRootRefs = []string{
	"HEAD", "ORIG_HEAD", "FETCH_HEAD", "AUTO_MERGE", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "BISECT_EXPECTED_REV", "BISECT_HEAD",
}

var sparseSettings = []string{"core.sparsecheckout", "core.sparsecheckoutcone", "index.sparse"}

var (
	rootRefName = regexp.MustCompile(`^[A-Z][A-Z0-9_-]*$`)
	objectName  = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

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
// as well as for-each-ref, which leaves out a damaged reference and exits 0. A root reference that
// someone made counts only when HEAD does not contain its commit.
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
	for _, name := range privateRootRefs {
		switch found, err := present(filepath.Join(gitDir, name)); {
		case err != nil:
			return nil, err
		case found:
			refs = append(refs, name)
		}
	}
	root, err := r.rootRefs(dir, gitDir)
	if err != nil {
		return nil, err
	}
	for name, object := range root {
		if !slices.Contains(ownRootRefs, name) && !r.IsAncestor(dir, object, "HEAD") {
			refs = append(refs, name)
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs), nil
}

// rootRefs maps each root reference of the worktree dir to its object. Git lists them only since
// 2.45, and leaves out the names it does not know, so this reads the files. The reftable format
// has no such files, and no git without that list can read it.
func (r *Reader) rootRefs(dir, gitDir string) (map[string]string, error) {
	refs := map[string]string{}
	entries, err := os.ReadDir(gitDir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !rootRefName.MatchString(entry.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(gitDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if object := strings.TrimSpace(string(content)); objectName.MatchString(object) {
			refs[entry.Name()] = object
		}
	}
	if reftable, err := usesReftable(gitDir); err != nil || !reftable {
		return refs, err
	}
	out, err := r.Run(dir, "for-each-ref", "--include-root-refs", "--format=%(refname) %(objectname)")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(out) {
		if name, object, _ := strings.Cut(strings.TrimSpace(line), " "); rootRefName.MatchString(name) {
			refs[name] = object
		}
	}
	return refs, nil
}

// PrivateSettings lists the names in the config.worktree file of dir, without those that git
// writes there for each sparse checkout.
func (r *Reader) PrivateSettings(dir string) ([]string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(gitDir, "config.worktree")
	if found, err := present(file); err != nil || !found {
		return nil, err
	}
	names, err := r.nulList(dir, "config", "--file", file, "--no-includes", "--name-only", "--null", "--list")
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(sparseSettings, name) })
	slices.Sort(names)
	return slices.Compact(names), nil
}

// UnfinishedOperation names the merge, rebase or similar operation that waits in the worktree
// dir, or returns "". A clean working tree can have one, and only its git directory says so.
func (r *Reader) UnfinishedOperation(dir string) (string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return "", err
	}
	root, err := r.rootRefs(dir, gitDir)
	if err != nil {
		return "", err
	}
	for _, operation := range unfinishedOperations {
		_, isRef := root[operation.file]
		switch found, err := present(filepath.Join(gitDir, operation.file)); {
		case err != nil:
			return "", err
		case found || isRef:
			return operation.name, nil
		}
	}
	return "", nil
}

// Git and its own graphical tools write these names at the top of a worktree's git directory.
var gitFilePatterns = []string{
	"HEAD", "*_HEAD", "AUTO_MERGE", "MERGE_*", "SQUASH_MSG", "GITGUI_*", "BISECT_*", "commondir", "config.worktree", "gitdir", "gitk.cache", "index", "locked",
	"sharedindex.*", "fsmonitor--daemon*", "info", "logs", "modules", "refs", "reftable", "rebase-apply", "rebase-merge", "sequencer",
}

// PrivateFiles lists what a program or a person left in the git directory of the worktree dir. A
// draft of a commit message is one, because git keeps the draft of a commit that was not made.
func (r *Reader) PrivateFiles(dir string) ([]string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(gitDir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !slices.ContainsFunc(gitFilePatterns, func(pattern string) bool { ok, _ := path.Match(pattern, entry.Name()); return ok }) {
			names = append(names, entry.Name())
		}
	}
	return names, nil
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
