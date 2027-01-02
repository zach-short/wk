package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Run runs git in dir and returns its stdout with the trailing newline removed. A failure
// carries git's stderr, so the reason reaches whoever reads the error.
func Run(dir string, args ...string) (string, error) {
	return unlimited.Run(dir, args...)
}

func (r *Reader) Run(dir string, args ...string) (string, error) {
	out, err := r.output(dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// output is Run with stdout exactly as git wrote it, for a caller that compares bytes.
//
// GIT_OPTIONAL_LOCKS=0 stops `git diff HEAD` and `git status` from rewriting the index they
// read. Without it every read wk makes bumps the index mtime, and `wk gc` reads that mtime as
// a session's activity (BD-10), so an hourly gc would keep every worktree "busy" for ever.
func (r *Reader) output(dir string, args ...string) ([]byte, error) {
	return r.outputWithInput(dir, nil, args...)
}

func (r *Reader) outputWithInput(dir string, stdin io.Reader, args ...string) ([]byte, error) {
	out, _, err := r.outputWithWarnings(dir, stdin, nil, args...)
	return out, err
}

func (r *Reader) outputWithWarnings(dir string, stdin io.Reader, env []string, args ...string) (out []byte, warnings string, err error) {
	if err := r.Expired(); err != nil {
		return nil, "", err
	}
	ctx, cancel := r.context()
	defer cancel()
	cmd := r.command(ctx, append([]string{"-C", dir}, args...))
	cmd.Env = append(append(os.Environ(), "GIT_OPTIONAL_LOCKS=0"), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = stdin
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// git exited 0 and all it wrote is in the buffers; only a child of its own still holds a pipe.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "", r.expire(args)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, "", &runError{text: fmt.Sprintf("git %s: %s", strings.Join(args, " "), msg), cause: err}
	}
	return stdout.Bytes(), stderr.String(), nil
}

type runError struct {
	text  string
	cause error
}

func (e *runError) Error() string { return e.text }

func (e *runError) Unwrap() error { return e.cause }

type Repo struct {
	Primary   string
	CommonDir string
	Name      string
}

func Resolve(dir string) (Repo, error) {
	if !filepath.IsAbs(dir) {
		return Repo{}, fmt.Errorf("%q is relative; wk takes absolute paths only", dir)
	}
	common, err := Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return Repo{}, err
	}
	primary, err := mainCheckout(dir)
	if err != nil {
		return Repo{}, err
	}
	return Repo{
		Primary:   primary,
		CommonDir: common,
		Name:      filepath.Base(filepath.Dir(common)),
	}, nil
}

func mainCheckout(dir string) (string, error) {
	out, err := Run(dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(out, "\x00")
	path, ok := strings.CutPrefix(first, "worktree ")
	if !ok {
		return "", errors.New("git worktree list printed no main checkout")
	}
	return path, nil
}

type Worktree struct {
	Path       string
	Head       string
	Branch     string
	Detached   bool
	Bare       bool
	Locked     bool
	LockReason string
	Prunable   bool
}

func Worktrees(dir string) ([]Worktree, error) {
	return unlimited.Worktrees(dir)
}

func (r *Reader) Worktrees(dir string) ([]Worktree, error) {
	out, err := r.Run(dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	for _, block := range strings.Split(out, "\x00\x00") {
		var w Worktree
		for _, line := range strings.Split(block, "\x00") {
			key, value, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				w.Path = value
			case "HEAD":
				w.Head = value
			case "branch":
				w.Branch = strings.TrimPrefix(value, "refs/heads/")
			case "detached":
				w.Detached = true
			case "bare":
				w.Bare = true
			case "locked":
				w.Locked, w.LockReason = true, value
			case "prunable":
				w.Prunable = true
			}
		}
		if w.Path != "" {
			list = append(list, w)
		}
	}
	return list, nil
}

func BranchExists(dir, branch string) bool {
	_, err := Run(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func Commit(dir, rev string) (string, error) {
	return unlimited.Commit(dir, rev)
}

func (r *Reader) Commit(dir, rev string) (string, error) {
	return r.Run(dir, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
}

func Blob(dir, rev, path string) (string, error) {
	out, err := Run(dir, "rev-parse", "--verify", "--quiet", rev+":"+path)
	if err != nil {
		if _, cerr := Commit(dir, rev); cerr != nil {
			return "", cerr
		}
		return "", nil
	}
	return out, nil
}

// DirtyPaths lists every path in dir that differs from its HEAD, sorted: tracked edits staged
// or not, deletions, untracked files that are not ignored, and untracked folders that git
// cannot open. It runs the same two commands as the land-worktrees lib.sh dirty_paths, because
// `wk gc` must call clean nothing that skill calls dirty. Ignored files such as node_modules
// and .env are not work; Ignored lists them for the separate test of what a removal would lose.
func DirtyPaths(dir string) ([]string, error) {
	return unlimited.DirtyPaths(dir)
}

func (r *Reader) DirtyPaths(dir string) ([]string, error) {
	tracked, err := r.Run(dir, "diff", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	untracked, err := r.Untracked(dir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var paths []string
	for _, p := range append(strings.Split(tracked, "\x00"), untracked...) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (r *Reader) Untracked(dir string) ([]string, error) {
	files, closed, err := r.untracked(dir)
	return append(files, closed...), err
}

// ClosedFolders lists the untracked folders in dir that git cannot open, each with a trailing
// slash. git only warns about them and exits 0, so nothing says what they hold.
func ClosedFolders(dir string) ([]string, error) {
	_, closed, err := unlimited.untracked(dir)
	return closed, err
}

func (r *Reader) untracked(dir string) (files, closed []string, err error) {
	untranslated := []string{"LC_ALL=C"}
	out, warnings, err := r.outputWithWarnings(dir, nil, untranslated, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, err
	}
	closed, err = closedFolders(dir, warnings)
	if err != nil {
		return nil, nil, err
	}
	return splitNul(string(out)), closed, nil
}

func closedFolders(dir, warnings string) ([]string, error) {
	var closed []string
	for _, line := range strings.Split(warnings, "\n") {
		quoted, ok := strings.CutPrefix(line, "warning: could not open directory '")
		if !ok {
			continue
		}
		end := strings.LastIndex(quoted, "': ")
		if end < 0 {
			return nil, fmt.Errorf("git could not open a folder: %s", line)
		}
		folder := quoted[:end]
		// git prints a control character in the name as "?", and then the name finds nothing.
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(folder))); err != nil {
			return nil, fmt.Errorf("git could not open a folder: %s", line)
		}
		closed = append(closed, folder)
	}
	return closed, nil
}

// Ignored lists the ignored paths in dir. A directory with nothing but ignored files is one
// entry with a trailing slash, so git does not list what is inside node_modules.
func (r *Reader) Ignored(dir string) ([]string, error) {
	return r.nulList(dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
}

// IgnoredItself returns the rels an ignore rule covers, which Ignored does not promise for a
// directory it lists. A path takes no trailing slash: with one, git matches `build/*` or a `*`
// in the directory's own .gitignore against the directory.
func (r *Reader) IgnoredItself(dir string, rels []string) (map[string]bool, error) {
	var paths strings.Builder
	for _, rel := range rels {
		paths.WriteString("./" + rel + "\x00")
	}
	out, err := r.outputWithInput(dir, strings.NewReader(paths.String()), "check-ignore", "--stdin", "-z")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ignored := map[string]bool{}
	for _, p := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		ignored[strings.TrimPrefix(p, "./")] = true
	}
	return ignored, nil
}

func Staged(dir string) ([]string, error) {
	return unlimited.Staged(dir)
}

func (r *Reader) Staged(dir string) ([]string, error) {
	return r.nulList(dir, "diff", "--cached", "--name-only", "--no-renames", "--ignore-submodules=none", "-z", "HEAD")
}

func Added(dir, from, to string) ([]string, error) {
	return unlimited.nulList(dir, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", from, to)
}

// OnlyUntracked says whether every change git status sees in dir is an untracked file: the
// test `git worktree remove` applies before it refuses. It reads the index too, so it sees a
// change that is only staged, which `git diff HEAD` against the working tree misses: an edit
// staged and then undone on disk, or a file added and then deleted. GIT_OPTIONAL_LOCKS=0 (Run)
// keeps the status read from rewriting the index.
func (r *Reader) OnlyUntracked(dir string) (bool, error) {
	out, err := r.Run(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if entry != "" && !strings.HasPrefix(entry, "?? ") {
			return false, nil
		}
	}
	return true, nil
}

func (r *Reader) nulList(dir string, args ...string) ([]string, error) {
	out, err := r.Run(dir, args...)
	if err != nil {
		return nil, err
	}
	return splitNul(out), nil
}

func splitNul(out string) []string {
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// HeldBlob is the blob id rev holds at rel when the file at rel in dir is a regular file whose
// bytes are exactly that blob, or "" when it is not. Deleting such a file loses nothing, because
// rev still has it. A symbolic link, a directory or a non-file entry in rev is never held, and
// --no-filters hashes the bytes on disk, so a file that differs from the blob only by a clean
// filter or a line-ending conversion is not held either. The executable bit must match too: the
// owner x bit on disk for mode 100755, none for 100644, because git reads only that bit with
// core.fileMode. The store must also give back the blob's bytes, equal to the file on disk: a
// tree can name a blob the store lacks (a partial clone whose blob is only at a remote) or holds
// damaged (a zero-length or garbage loose object after a crash, or one with other bytes under
// that name), and then the file on disk is the only good copy.
func (r *Reader) HeldBlob(dir, rev, rel string) (string, error) {
	abs := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	blob, executable, err := r.fileBlob(dir, rev, rel)
	if err != nil || blob == "" {
		return "", err
	}
	if executable != (info.Mode().Perm()&0o100 != 0) {
		return "", nil
	}
	sum, err := r.Run(dir, "hash-object", "--no-filters", abs)
	if err != nil {
		return "", err
	}
	if sum != blob || !r.storedAs(dir, blob, abs) {
		return "", r.Expired()
	}
	return blob, nil
}

// storedAs reads blob from the object store and compares it with the file at abs. cat-file -e
// is not enough: it only checks that a loose object's file exists, and git does not check the
// hash when it reads an object, so only the bytes it gives back prove the store has the copy.
// GIT_NO_LAZY_FETCH keeps a partial clone from fetching the blob from its remote, so gc never
// reaches the network, and any failure answers false, which keeps the file. Git before 2.45 does
// not know that variable, and the empty GIT_ALLOW_PROTOCOL refuses the fetch there.
func (r *Reader) storedAs(dir, blob, abs string) bool {
	stored, _, err := r.outputWithWarnings(dir, nil, []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL="}, "cat-file", "blob", blob)
	if err != nil {
		return false
	}
	disk, err := os.ReadFile(abs)
	return err == nil && bytes.Equal(stored, disk)
}

func (r *Reader) fileBlob(dir, rev, rel string) (string, bool, error) {
	out, err := r.Run(dir, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", rev, "--", rel)
	if err != nil {
		return "", false, err
	}
	entries := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(entries) != 1 {
		return "", false, nil
	}
	meta, path, _ := strings.Cut(entries[0], "\t")
	fields := strings.Fields(meta)
	if path != rel || len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
		return "", false, nil
	}
	return fields[2], fields[0] == "100755", nil
}

func IsAncestor(dir, commit, into string) bool {
	return unlimited.IsAncestor(dir, commit, into)
}

func (r *Reader) IsAncestor(dir, commit, into string) bool {
	_, err := r.Run(dir, "merge-base", "--is-ancestor", commit, into)
	return err == nil
}

// IsReferenced says whether a branch, a tag or another shared reference holds commit. The HEAD of a
// worktree is not one, and neither is a reference that wk drops with a set-aside entry.
func (r *Reader) IsReferenced(dir, commit string) bool {
	ref, err := r.Run(dir, "for-each-ref", "--format=%(refname)", "--contains", commit)
	return err == nil && slices.ContainsFunc(strings.Fields(ref), func(name string) bool { return !strings.HasPrefix(name, RetiredRefs) })
}

func (r *Reader) IsAbsorbed(dir, commit, into string) (absorbed, ancestor bool) {
	if r.IsAncestor(dir, commit, into) {
		return true, true
	}
	merged, err := r.Run(dir, "merge-tree", "--write-tree", into, commit)
	if err != nil {
		return false, false
	}
	tree, err := r.Run(dir, "rev-parse", into+"^{tree}")
	if err != nil {
		return false, false
	}
	first, _, _ := strings.Cut(merged, "\n")
	return first == tree, false
}

func GitDir(dir string) (string, error) {
	return unlimited.GitDir(dir)
}

func (r *Reader) GitDir(dir string) (string, error) {
	return r.Run(dir, "rev-parse", "--absolute-git-dir")
}
