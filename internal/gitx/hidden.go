package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const (
	folderMode    = "040000"
	submoduleMode = "160000"
)

// The empty blob in SHA-1 and in SHA-256.
var emptyBlobs = []string{
	"e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
	"473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813",
}

// scratchConfig undoes the settings that would let a write of the scratch index reach the
// repository, or let git skip a file again: a post-index-change hook, a shared index file in the
// git directory, tree objects written to make a sparse index, core.ignoreStat, which flags every
// new entry assume-unchanged, a file system monitor, and a submodule's hidden untracked files.
var scratchConfig = []string{
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.splitIndex=false",
	"-c", "index.sparse=false",
	"-c", "core.ignoreStat=false",
	"-c", "core.fsmonitor=false",
	"-c", "status.showUntrackedFiles=normal",
}

type indexEntry struct {
	info   string // mode, object name, stage and path, as update-index --index-info reads them
	mode   string
	object string
	path   string
	hidden bool
}

// HiddenEdits lists every tracked path in dir that has the assume-unchanged or skip-worktree
// flag and whose file on disk differs from the index entry, sorted. DirtyPaths and `git worktree
// remove` do not see these edits. dir is the top folder of a worktree. A flagged path that is
// missing on disk is not an edit; a folder in the place of a flagged file is one, and so is a
// flagged submodule that git status would call changed or whose files belong to no repository.
//
// The flagged entries go without their flags and without stat data into a scratch index, so git
// itself compares the content of each one and the real index is only read.
func HiddenEdits(dir string) ([]string, error) {
	return unlimited.HiddenEdits(dir)
}

func (r *Reader) HiddenEdits(dir string) ([]string, error) {
	entries, err := r.indexEntries(dir)
	if err != nil {
		return nil, err
	}
	present, err := hiddenOnDisk(dir, entries)
	if err != nil || len(present) == 0 {
		return nil, err
	}
	edited, err := r.differing(dir, scratchEntries(entries, present))
	if err != nil {
		return nil, err
	}
	var paths, undecided []string
	for p, e := range present {
		orphaned, err := orphanedSubmodule(dir, e)
		if err != nil {
			return nil, err
		}
		switch {
		case edited[p] || orphaned:
			paths = append(paths, p)
		case slices.Contains(emptyBlobs, e.object):
			undecided = append(undecided, p)
		}
	}
	added, err := r.intendedToAdd(dir, undecided)
	if err != nil {
		return nil, err
	}
	paths = append(paths, added...)
	slices.Sort(paths)
	return paths, nil
}

// indexEntries leaves a folder that a sparse index holds as one entry collapsed while that folder
// is missing on disk: to expand it git writes tree objects into the repository.
func (r *Reader) indexEntries(dir string) ([]indexEntry, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return nil, fmt.Errorf("%q is not the top folder of a worktree: %w", dir, err)
	}
	entries, err := r.listIndex(dir, "--sparse")
	if err != nil {
		return nil, err
	}
	folders := newRealFolders(dir)
	for _, e := range entries {
		if e.mode != folderMode {
			continue
		}
		onDisk, err := folders.contains(strings.TrimSuffix(e.path, "/"))
		if err != nil {
			return nil, err
		}
		if onDisk {
			return r.listIndex(dir, "--no-sparse")
		}
	}
	return entries, nil
}

// In a sparse checkout git drops skip-worktree, in memory only, from a file that is on disk.
// sparse.expectFilesOutsideOfPatterns=true makes ls-files print the flag the index really has.
func (r *Reader) listIndex(dir, sparse string) ([]indexEntry, error) {
	out, err := r.output(dir, "-c", "core.fsmonitor=false", "-c", "sparse.expectFilesOutsideOfPatterns=true",
		"ls-files", "--cached", "--stage", sparse, "-v", "-z")
	if err != nil {
		return nil, err
	}
	var entries []indexEntry
	for _, record := range strings.Split(string(out), "\x00") {
		if record == "" {
			continue
		}
		e, err := parseEntry(record)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func parseEntry(record string) (indexEntry, error) {
	tag, info, _ := strings.Cut(record, " ")
	meta, p, _ := strings.Cut(info, "\t")
	fields := strings.Split(meta, " ")
	if len(tag) != 1 || len(fields) != 3 || p == "" {
		return indexEntry{}, fmt.Errorf("git ls-files printed an entry wk cannot read: %q", record)
	}
	assumeUnchanged := tag[0] >= 'a' && tag[0] <= 'z'
	return indexEntry{
		info:   info,
		mode:   fields[0],
		object: fields[1],
		path:   p,
		hidden: assumeUnchanged || tag == "S",
	}, nil
}

func hiddenOnDisk(dir string, entries []indexEntry) (map[string]indexEntry, error) {
	present := map[string]indexEntry{}
	folders := newRealFolders(dir)
	for _, e := range entries {
		if !e.hidden {
			continue
		}
		info, err := folders.lstat(e.path)
		if err != nil {
			return nil, err
		}
		if info == nil {
			continue
		}
		// git calls a file it cannot open changed; whether it is changed is not known.
		if info.Mode().IsRegular() {
			if err := readable(filepath.Join(dir, e.path)); err != nil {
				return nil, err
			}
		}
		present[e.path] = e
	}
	return present, nil
}

func readable(file string) error {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

// realFolders finds files the way git does: what lies behind a folder that is now a symbolic
// link is not in the worktree. It asks once for each folder, so the thousands of files a sparse
// checkout leaves out cost one call for each folder that is missing.
type realFolders struct {
	top   string
	known map[string]bool
}

func newRealFolders(top string) realFolders {
	return realFolders{top: top, known: map[string]bool{".": true}}
}

func (f realFolders) lstat(rel string) (fs.FileInfo, error) {
	inside, err := f.contains(path.Dir(rel))
	if err != nil || !inside {
		return nil, err
	}
	info, err := os.Lstat(filepath.Join(f.top, rel))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	return info, err
}

func (f realFolders) contains(folder string) (bool, error) {
	if inside, ok := f.known[folder]; ok {
		return inside, nil
	}
	info, err := f.lstat(folder)
	if err != nil {
		return false, err
	}
	f.known[folder] = info != nil && info.IsDir()
	return f.known[folder], nil
}

// scratchEntries adds every .gitattributes entry to the present ones: git reads the attributes from
// the index when a sparse checkout leaves that file out, and they choose the clean filter.
func scratchEntries(entries []indexEntry, present map[string]indexEntry) string {
	var info strings.Builder
	for _, e := range entries {
		if _, ok := present[e.path]; ok || path.Base(e.path) == ".gitattributes" {
			info.WriteString(e.info + "\x00")
		}
	}
	return info.String()
}

func (r *Reader) differing(dir, indexInfo string) (paths map[string]bool, err error) {
	scratch, err := scratchFolder(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rmErr := os.RemoveAll(scratch); err == nil && rmErr != nil {
			paths, err = nil, rmErr
		}
	}()
	index := filepath.Join(scratch, "index")
	if _, err := r.outputWithIndex(dir, index, strings.NewReader(indexInfo), "update-index", "-z", "--index-info"); err != nil {
		return nil, err
	}
	// diff-files compares stat data only, so the refresh is what compares the content.
	if _, err := r.outputWithIndex(dir, index, nil, "update-index", "-q", "--unmerged", "--refresh"); err != nil {
		return nil, err
	}
	out, err := r.outputWithIndex(dir, index, nil, "diff-files", "--name-only", "--no-renames", "--ignore-submodules=none", "-z")
	if err != nil {
		return nil, err
	}
	paths = map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		paths[p] = true
	}
	return paths, nil
}

// scratchFolder makes a folder only this user can enter. A TMPDIR inside the worktree or its
// repository is an error, because even a short-lived file there would look like activity.
func scratchFolder(dir string) (string, error) {
	temp, err := realPath(os.TempDir())
	if err != nil {
		return "", err
	}
	top, err := realPath(dir)
	if err != nil {
		return "", err
	}
	common, _ := CommonDir(top)
	for _, kept := range []string{top, common} {
		if kept != "" && within(temp, kept) {
			return "", fmt.Errorf("the temporary folder %q is inside %q", temp, kept)
		}
	}
	return os.MkdirTemp(temp, "wk-hidden-")
}

func realPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func within(p, folder string) bool {
	rel, err := filepath.Rel(folder, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// outputWithIndex is outputWithInput on another index file. GIT_NO_LAZY_FETCH stops a partial
// clone from reaching its remote for a blob; an older git ignores it.
func (r *Reader) outputWithIndex(dir, index string, stdin io.Reader, args ...string) ([]byte, error) {
	if err := r.Expired(); err != nil {
		return nil, err
	}
	ctx, cancel := r.context()
	defer cancel()
	cmd := r.command(ctx, append(append([]string{"-C", dir}, scratchConfig...), args...))
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_INDEX_FILE="+index)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = stdin
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, r.expire(args)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, &runError{text: fmt.Sprintf("git %s: %s", strings.Join(args, " "), msg), cause: err}
	}
	return stdout.Bytes(), nil
}

// orphanedSubmodule finds files in a submodule's folder that has no .git: git calls that folder
// a submodule that is not checked out, and shows its files neither as changed nor as untracked.
func orphanedSubmodule(dir string, e indexEntry) (bool, error) {
	if e.mode != submoduleMode {
		return false, nil
	}
	folder := filepath.Join(dir, e.path)
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(folder, ".git")); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	files, err := os.ReadDir(folder)
	return len(files) > 0, err
}

// intendedToAdd returns the paths that `git add --intent-to-add` put in the index. Such an entry
// names the empty blob, so an empty file equals it, but git calls the file new. Only for these
// entries does the change from HEAD depend on whether git may see them. Unlike a comparison with
// the empty tree, this one leaves a sparse index collapsed and works before the first commit.
func (r *Reader) intendedToAdd(dir string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	seen, err := r.stagedStatus(dir, "--ita-visible-in-index")
	if err != nil {
		return nil, err
	}
	unseen, err := r.stagedStatus(dir, "--ita-invisible-in-index")
	if err != nil {
		return nil, err
	}
	var added []string
	for _, p := range paths {
		if seen[p] != unseen[p] {
			added = append(added, p)
		}
	}
	return added, nil
}

func (r *Reader) stagedStatus(dir, intentToAdd string) (map[string]string, error) {
	out, err := r.output(dir, "-c", "core.fsmonitor=false",
		"diff", "--cached", "--name-status", "--no-renames", "--no-relative", "--no-ext-diff", intentToAdd, "-z")
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	for fields := strings.Split(string(out), "\x00"); len(fields) > 1; fields = fields[2:] {
		status[fields[1]] = fields[0]
	}
	return status, nil
}
