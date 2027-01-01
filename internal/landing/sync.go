package landing

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zach-short/wk/internal/gitx"
)

const (
	noMode         = "000000"
	regularMode    = "100644"
	executableMode = "100755"
	symlinkMode    = "120000"
	gitlinkMode    = "160000"
)

type change struct {
	oldMode, newMode, newID, path string
}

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
	top, err := gitx.Run(workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	tree, err := workTree(top, head)
	if err != nil {
		return nil, err
	}
	result, conflicts, err := Predict(workspace, base, tip, tree)
	if err != nil {
		return nil, err
	}
	if err := refuseLoss(top, tree, result); err != nil {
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

func workTree(top, head string) (string, error) {
	gitDir, err := gitx.GitDir(top)
	if err != nil {
		return "", err
	}
	staged, err := stagedFilesOnDisk(top, head)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(gitDir, "wk-sync-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	for _, args := range [][]string{{"read-tree", head}, {"add", "-A"}} {
		if _, _, err := run(top, env, args...); err != nil {
			return "", err
		}
	}
	if err := addIgnoredToo(top, env, filepath.Join(dir, "paths"), staged); err != nil {
		return "", err
	}
	if err := refuseSparseEdits(top, env); err != nil {
		return "", err
	}
	tree, _, err := run(top, env, "write-tree")
	if err != nil {
		return "", err
	}
	if err := refuseUncaptured(top, head, tree, staged); err != nil {
		return "", err
	}
	return tree, refuseIndexOnly(top, head, tree)
}

// refuseIndexOnly stops for a staged version of a file that is back to its HEAD version on disk, or
// gone from it: the merge starts from the files on disk, and the new index then drops that version.
// Anything else on disk at that path is later work, and sync keeps it.
func refuseIndexOnly(top, head, tree string) error {
	staged, err := diffRaw(top, "--cached", "--ita-invisible-in-index", head)
	if err != nil {
		return err
	}
	edited, err := diffRaw(top, head, tree)
	if err != nil {
		return err
	}
	differs := map[string]bool{}
	for _, c := range edited {
		differs[c.path] = true
	}
	var lost []string
	for _, c := range staged {
		if c.newMode == noMode || differs[c.path] {
			continue
		}
		_, info, err := occupant(top, c.path)
		if err != nil {
			return err
		}
		if c.oldMode != noMode || info == nil {
			lost = append(lost, c.path)
		}
	}
	if len(lost) == 0 {
		return nil
	}
	return fmt.Errorf("%s has staged changes that its files on disk do not have, and sync would drop them, so it changed nothing: commit them, or unstage them if you do not need them, and run wk sync again:%s", top, pathLines(lost))
}

func stagedFilesOnDisk(top, head string) ([]string, error) {
	changes, err := diffRaw(top, "--cached", "--ita-visible-in-index", head)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range addedPaths(changes) {
		at, info, err := occupant(top, p)
		if err != nil {
			return nil, err
		}
		if info != nil && at == p && !info.IsDir() {
			files = append(files, p)
		}
	}
	return files, nil
}

func addIgnoredToo(top string, env []string, list string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if err := os.WriteFile(list, []byte(strings.Join(paths, "\x00")), 0o600); err != nil {
		return err
	}
	literal := append(slices.Clone(env), "GIT_LITERAL_PATHSPECS=1")
	_, _, err := run(top, literal, "add", "-f", "--pathspec-from-file="+list, "--pathspec-file-nul")
	return err
}

// refuseSparseEdits stops for edits outside a sparse checkout: git add passes over them, and the
// checkout of the merged tree then takes those files off the disk.
func refuseSparseEdits(top string, env []string) error {
	out, _, err := run(top, env, "diff", "--name-only", "-z", "--diff-filter=d", "--no-ext-diff", "--no-renames", "--ignore-submodules=dirty")
	if err != nil || out == "" {
		return err
	}
	edited := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	return fmt.Errorf("%s has edits outside its sparse checkout, and sync would remove them, so it changed nothing: add these paths with git sparse-checkout add and run wk sync again:%s", top, pathLines(edited))
}

func refuseUncaptured(top, head, tree string, staged []string) error {
	if len(staged) == 0 {
		return nil
	}
	changes, err := diffRaw(top, head, tree)
	if err != nil {
		return err
	}
	captured := map[string]bool{}
	for _, p := range addedPaths(changes) {
		captured[p] = true
	}
	missed := slices.DeleteFunc(slices.Clone(staged), func(p string) bool { return captured[p] })
	if len(missed) == 0 {
		return nil
	}
	return fmt.Errorf("git add cannot record these staged files of %s, so sync changed nothing:%s", top, pathLines(missed))
}

func diffRaw(top string, args ...string) ([]change, error) {
	out, err := gitx.Run(top, append([]string{"diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--ignore-submodules=none"}, args...)...)
	if err != nil {
		return nil, err
	}
	var changes []change
	for out != "" {
		var meta, p string
		meta, out, _ = strings.Cut(out, "\x00")
		p, out, _ = strings.Cut(out, "\x00")
		fields := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(fields) != 5 || p == "" {
			return nil, fmt.Errorf("git diff --raw printed %q, which is not a change", meta)
		}
		changes = append(changes, change{oldMode: fields[0], newMode: fields[1], newID: fields[3], path: p})
	}
	return changes, nil
}

func addedPaths(changes []change) []string {
	var paths []string
	for _, c := range changes {
		if c.oldMode == noMode {
			paths = append(paths, c.path)
		}
	}
	return paths
}

func refuseLoss(top, tree, result string) error {
	changes, err := diffRaw(top, tree, result)
	if err != nil {
		return err
	}
	lost, err := lostFiles(top, changes)
	if err != nil {
		return err
	}
	if len(lost) == 0 {
		return nil
	}
	return fmt.Errorf("sync would overwrite or remove files of %s that git ignores and does not track, so it changed nothing: move them away and run wk sync again:%s", top, pathLines(lost))
}

func lostFiles(top string, changes []change) ([]string, error) {
	held := map[string]bool{}
	removed := map[string]string{}
	for _, c := range changes {
		held[c.path] = c.oldMode != noMode
		if c.newMode == noMode {
			removed[strings.ToLower(c.path)] = c.path
		}
	}
	var lost []string
	for _, c := range changes {
		if c.newMode == noMode {
			continue
		}
		displaced, err := displacedFiles(top, c)
		if err != nil {
			return nil, err
		}
		for _, p := range displaced {
			if !held[p] && !sameFile(top, p, removed[strings.ToLower(p)]) {
				lost = append(lost, p)
			}
		}
	}
	slices.Sort(lost)
	return slices.Compact(lost), nil
}

// sameFile says whether a and b name one file on disk, as README.md and Readme.md do where the
// file system ignores case.
func sameFile(top, a, b string) bool {
	if b == "" {
		return false
	}
	first, err := os.Lstat(onDisk(top, a))
	if err != nil {
		return false
	}
	second, err := os.Lstat(onDisk(top, b))
	return err == nil && os.SameFile(first, second)
}

func displacedFiles(top string, c change) ([]string, error) {
	at, info, err := occupant(top, c.path)
	switch {
	case err != nil || info == nil:
		return nil, err
	case info.IsDir() && c.newMode == gitlinkMode:
		return nil, nil
	case info.IsDir():
		return filesUnder(top, at)
	case at != c.path || c.oldMode != noMode:
		return []string{at}, nil
	}
	same, err := sameAsResult(onDisk(top, at), info, c)
	if err != nil || same {
		return nil, err
	}
	return []string{at}, nil
}

// occupant is what a checkout of rel meets first: rel itself, or a parent of it that is not a
// directory. A symbolic link counts as not a directory, because git replaces it with one. The
// info is nil when nothing is in the way.
func occupant(top, rel string) (at string, info fs.FileInfo, err error) {
	for _, part := range strings.Split(rel, "/") {
		at = path.Join(at, part)
		info, err = os.Lstat(onDisk(top, at))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		if !info.IsDir() {
			break
		}
	}
	return at, info, nil
}

func onDisk(top, rel string) string { return filepath.Join(top, filepath.FromSlash(rel)) }

func filesUnder(top, dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(onDisk(top, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(top, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	return files, err
}

func sameAsResult(abs string, info fs.FileInfo, c change) (bool, error) {
	switch {
	case info.Mode().IsRegular() && c.newMode == regularModeOf(info):
		return fileIsBlob(abs, info.Size(), c.newID)
	case info.Mode()&fs.ModeSymlink != 0 && c.newMode == symlinkMode:
		target, err := os.Readlink(abs)
		if err != nil {
			return false, err
		}
		return isBlob(strings.NewReader(target), int64(len(target)), c.newID)
	}
	return false, nil
}

func regularModeOf(info fs.FileInfo) string {
	if info.Mode().Perm()&0o100 != 0 {
		return executableMode
	}
	return regularMode
}

func fileIsBlob(abs string, size int64, id string) (bool, error) {
	f, err := os.Open(abs)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	return isBlob(f, size, id)
}

func isBlob(content io.Reader, size int64, id string) (bool, error) {
	sum := objectHash(id)
	_, _ = fmt.Fprintf(sum, "blob %d\x00", size)
	if _, err := io.Copy(sum, content); err != nil {
		return false, err
	}
	return hex.EncodeToString(sum.Sum(nil)) == id, nil
}

func objectHash(id string) hash.Hash {
	if len(id) == hex.EncodedLen(sha256.Size) {
		return sha256.New()
	}
	return sha1.New()
}

func pathLines(paths []string) string {
	var lines strings.Builder
	for _, p := range paths {
		if !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) {
			p = strconv.Quote(p)
		}
		lines.WriteString("\n  " + p)
	}
	return lines.String()
}
