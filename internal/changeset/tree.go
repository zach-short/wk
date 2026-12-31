package changeset

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
)

func Tree(workspace string) (string, error) {
	root, err := gitx.Run(workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	gitDir, err := gitx.GitDir(root)
	if err != nil {
		return "", err
	}
	index, err := tempIndex(gitDir)
	if err != nil {
		return "", err
	}
	defer removeIndex(index)
	if err := indexWork(root, index); err != nil {
		return "", err
	}
	return runIndexed(root, index, "write-tree")
}

func indexWork(root, index string) error {
	inHead, err := headPaths(root)
	if err != nil {
		return err
	}
	out, err := gitx.Run(root, listEntries...)
	if err != nil {
		return err
	}
	tracked := parseEntries(out)
	sparse, err := isSparse(root)
	if err != nil {
		return err
	}
	added, err := workingEntries(root, index, sparse, entriesOutside(tracked, inHead))
	if err != nil {
		return err
	}
	if _, err := runIndexed(root, index, "read-tree", "HEAD"); err != nil {
		return err
	}
	if err := putEntries(root, index, added); err != nil {
		return err
	}
	if !sparse {
		if err := putHiddenEntries(root, index, tracked, inHead); err != nil {
			return err
		}
	}
	if err := addWork(root, index, sparse); err != nil {
		return err
	}
	return dropUntracked(root, index, inHead, tracked)
}

// addWork names each file in a sparse checkout, because git add passes over an edit outside the
// sparse paths and stops at a new file there. An excluded file that is not on disk stays as in HEAD.
func addWork(root, index string, sparse bool) error {
	if !sparse {
		_, err := runIndexed(root, index, "add", "-A")
		return err
	}
	if _, err := runIndexed(root, index, "add", "-u"); err != nil {
		return err
	}
	edited, err := runIndexed(root, index, "diff", "--name-only", "-z", "--diff-filter=d", "--no-ext-diff", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return err
	}
	created, err := runIndexed(root, index, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	paths := splitNul(edited)
	for _, p := range splitNul(created) {
		paths = append(paths, strings.TrimSuffix(p, "/"))
	}
	return updatePaths(root, index, "--add", paths)
}

type entry struct {
	tag    string
	mode   string
	object string
	path   string
}

var listEntries = []string{"ls-files", "--stage", "-v", "-z"}

func parseEntries(out string) []entry {
	var entries []entry
	for _, record := range splitNul(out) {
		meta, path, _ := strings.Cut(record, "\t")
		if f := strings.Fields(meta); len(f) == 4 {
			entries = append(entries, entry{tag: f[0], mode: f[1], object: f[2], path: path})
		}
	}
	return entries
}

func (e entry) assumedUnchanged() bool { return e.tag != strings.ToUpper(e.tag) }

func (e entry) skipsWorktree() bool { return strings.EqualFold(e.tag, "S") }

func headPaths(root string) (map[string]bool, error) {
	out, err := gitx.Run(root, "ls-tree", "-r", "--name-only", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	return pathSet(splitNul(out)), nil
}

func isSparse(root string) (bool, error) {
	out, err := gitx.Run(root, "config", "--type=bool", "--default=false", "--get", "core.sparseCheckout")
	return out == "true", err
}

func entriesOutside(entries []entry, paths map[string]bool) []entry {
	var outside []entry
	for _, e := range entries {
		if !paths[e.path] {
			outside = append(outside, e)
		}
	}
	return outside
}

// workingEntries turns staged entries into what the working tree holds at their paths. In a
// sparse checkout `git add` passes over a path outside the cone, so the sparse rules are off
// here, and an entry sparse checkout took off the disk stays as staged: the index has the only copy.
func workingEntries(root, index string, sparse bool, staged []entry) ([]entry, error) {
	var onDisk, offDisk []entry
	for _, e := range staged {
		if sparse && e.skipsWorktree() {
			offDisk = append(offDisk, e)
		} else {
			onDisk = append(onDisk, e)
		}
	}
	if len(onDisk) == 0 {
		return offDisk, nil
	}
	if err := putEntries(root, index, onDisk); err != nil {
		return nil, err
	}
	if _, err := runIndexed(root, index, "-c", "core.sparseCheckout=false", "add", "-u"); err != nil {
		return nil, err
	}
	out, err := runIndexed(root, index, listEntries...)
	if err != nil {
		return nil, err
	}
	return append(parseEntries(out), offDisk...), nil
}

func putEntries(root, index string, entries []entry) error {
	if len(entries) == 0 {
		return nil
	}
	var records strings.Builder
	for _, e := range entries {
		records.WriteString(e.mode + " " + e.object + "\t" + e.path + "\x00")
	}
	_, err := runIndexedWithInput(root, index, records.String(), "update-index", "-z", "--index-info")
	return err
}

// putHiddenEntries carries over the assume-unchanged and skip-worktree marks, because
// gitx.DirtyPaths does not list an edit they hide.
func putHiddenEntries(root, index string, tracked []entry, inHead map[string]bool) error {
	var hidden []entry
	var assumed, skipped []string
	for _, e := range tracked {
		if !inHead[e.path] || !e.assumedUnchanged() && !e.skipsWorktree() {
			continue
		}
		hidden = append(hidden, e)
		if e.assumedUnchanged() {
			assumed = append(assumed, e.path)
		}
		if e.skipsWorktree() {
			skipped = append(skipped, e.path)
		}
	}
	if err := putEntries(root, index, hidden); err != nil {
		return err
	}
	if err := updatePaths(root, index, "--assume-unchanged", assumed); err != nil {
		return err
	}
	return updatePaths(root, index, "--skip-worktree", skipped)
}

// dropUntracked removes the paths of HEAD that left the workspace index but not the disk, as
// `git rm --cached` does. One with new content that no ignore rule matches is an untracked
// file, so it stays.
func dropUntracked(root, index string, inHead map[string]bool, tracked []entry) error {
	left := untrackedOnDisk(root, inHead, tracked)
	if len(left) == 0 {
		return nil
	}
	ignored, err := indexedPaths(root, index, "ls-files", "--cached", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	changed, err := indexedPaths(root, index, "diff-index", "--cached", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return err
	}
	var dropped []string
	for _, p := range left {
		if ignored[p] || !changed[p] {
			dropped = append(dropped, p)
		}
	}
	return updatePaths(root, index, "--force-remove", dropped)
}

func untrackedOnDisk(root string, inHead map[string]bool, tracked []entry) []string {
	inIndex := map[string]bool{}
	for _, e := range tracked {
		inIndex[e.path] = true
	}
	var paths []string
	for p := range inHead {
		if inIndex[p] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			paths = append(paths, p)
		}
	}
	return paths
}

func updatePaths(root, index, action string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := runIndexedWithInput(root, index, strings.Join(paths, "\x00")+"\x00", "update-index", action, "-z", "--stdin")
	return err
}

func indexedPaths(root, index string, args ...string) (map[string]bool, error) {
	out, err := runIndexed(root, index, args...)
	if err != nil {
		return nil, err
	}
	return pathSet(splitNul(out)), nil
}

func pathSet(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	return set
}

func splitNul(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

// tempIndex reserves a unique name beside the workspace's index, inside its git directory so
// `git status` never lists it. The empty file is removed again: git refuses an index file
// shorter than its header, and read-tree creates one that is absent.
func tempIndex(gitDir string) (string, error) {
	f, err := os.CreateTemp(gitDir, "wk-index-*")
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return f.Name(), os.Remove(f.Name())
}

func removeIndex(index string) {
	for _, p := range []string{index, index + ".lock"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "wk: %v\n", err)
		}
	}
}

func runIndexed(dir, index string, args ...string) (string, error) {
	return runIndexedWithInput(dir, index, "", args...)
}

func runIndexedWithInput(dir, index, stdin string, args ...string) (string, error) {
	// A split index would leave a sharedindex file behind in the git directory.
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.splitIndex=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_INDEX_FILE="+index)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

func Base(workspace, tip string) (string, error) {
	head, err := gitx.Commit(workspace, "HEAD")
	if err != nil {
		return "", err
	}
	if _, err := gitx.Commit(workspace, tip); err != nil {
		return "", fmt.Errorf("%s is not a commit in %s", tip, workspace)
	}
	base, err := gitx.Run(workspace, "merge-base", "HEAD", tip)
	if err != nil {
		return "", fmt.Errorf("no merge base between HEAD %s and %s in %s", head, tip, workspace)
	}
	return base, nil
}

func Head(workspace string) (commit, branch string, err error) {
	commit, err = gitx.Commit(workspace, "HEAD")
	if err != nil {
		return "", "", err
	}
	ref, err := gitx.Run(workspace, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return "", "", err
	}
	if ref == "HEAD" {
		return commit, "", nil
	}
	return commit, strings.TrimPrefix(ref, "refs/heads/"), nil
}
