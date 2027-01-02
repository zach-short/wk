package gitx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// RetiredRefs holds the references that wk keeps for what it set aside.
const RetiredRefs = "refs/wk/retired/"

var anyObjectName = regexp.MustCompile(`\b(?:[0-9a-f]{64}|[0-9a-f]{40})\b`)

// NamedCommits lists the commits that only the private records of the linked worktree dir, or of its
// git directory, name: its logs, its root references and FETCH_HEAD.
func (r *Reader) NamedCommits(dir string) ([]string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return nil, err
	}
	commits, err := r.privateLogCommits(dir, gitDir)
	if err != nil {
		return nil, err
	}
	root, err := r.rootRefs(dir, gitDir)
	if err != nil {
		return nil, err
	}
	for _, object := range root {
		commits = append(commits, object)
	}
	fetched, err := os.ReadFile(filepath.Join(gitDir, "FETCH_HEAD"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for line := range bytes.Lines(fetched) {
		commits = append(commits, anyObjectName.FindString(string(line)))
	}
	return distinct(commits), nil
}

// LogCommits lists the commits that the log of ref names, as the old or the new value of an entry.
// A reference without a log has none.
func (r *Reader) LogCommits(dir, ref string) ([]string, error) {
	gitDir, err := r.GitDir(dir)
	if err != nil {
		return nil, err
	}
	reftable, err := usesReftable(gitDir)
	if err != nil {
		return nil, err
	}
	if reftable {
		return r.allLogCommits(dir, ref)
	}
	file, err := r.Run(dir, "rev-parse", "--path-format=absolute", "--git-path", "logs/"+ref)
	if err != nil {
		return nil, err
	}
	return logFileCommits(file)
}

func (r *Reader) privateLogCommits(dir, gitDir string) ([]string, error) {
	reftable, err := usesReftable(gitDir)
	if err != nil {
		return nil, err
	}
	if reftable {
		return r.allLogCommits(dir, "HEAD")
	}
	var commits []string
	err = filepath.WalkDir(filepath.Join(gitDir, "logs"), func(file string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		named, err := logFileCommits(file)
		commits = append(commits, named...)
		return err
	})
	return commits, err
}

// logFileCommits reads the file, because git log --walk-reflogs shows only the new value of an entry.
// After the older entries expire, a commit can be left as an old value alone, and git keeps it.
func logFileCommits(file string) ([]string, error) {
	log, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var commits []string
	for entry := range bytes.Lines(log) {
		values, _, _ := strings.Cut(string(entry), "\t")
		commits = append(commits, anyObjectName.FindAllString(values, -1)...)
	}
	return slices.DeleteFunc(distinct(commits), isNullObject), nil
}

// allLogCommits also lists the commits in the logs of other references. Git gives the old values in
// a reftable only for all logs together, and a commit too many keeps something that could go.
func (r *Reader) allLogCommits(dir, ref string) ([]string, error) {
	out, err := r.Run(dir, "rev-list", "--no-walk", "--ignore-missing", "--reflog", ref, "--")
	if err != nil {
		return nil, err
	}
	return distinct(strings.Fields(out)), nil
}

func usesReftable(gitDir string) (bool, error) { return present(filepath.Join(gitDir, "reftable")) }

func isNullObject(name string) bool { return strings.Trim(name, "0") == "" }

func distinct(names []string) []string {
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(name string) bool { return name == "" })
}

// NotIn returns the commits that none of bases contains, and the tags of such commits. An object that
// is gone already is left out.
func (r *Reader) NotIn(dir string, commits []string, bases ...string) ([]string, error) {
	return r.outside(dir, commits, append([]string{"--not"}, bases...)...)
}

// NotOnBranches returns the commits that no branch, tag or remote branch contains.
func (r *Reader) NotOnBranches(dir string, commits []string) ([]string, error) {
	return r.outside(dir, commits, "--not", "--branches", "--tags", "--remotes")
}

func (r *Reader) outside(dir string, names []string, not ...string) ([]string, error) {
	commitOf, err := r.commitsOf(dir, distinct(slices.Clone(names)))
	if err != nil || len(commitOf) == 0 {
		return nil, err
	}
	input := strings.Join(slices.Collect(maps.Values(commitOf)), "\n") + "\n"
	args := append([]string{"rev-list", "--ignore-missing", "--stdin"}, not...)
	args = append(args, "--")
	out, err := r.outputWithInput(dir, strings.NewReader(input), args...)
	if err != nil {
		return nil, err
	}
	outside := map[string]bool{}
	for _, commit := range strings.Fields(string(out)) {
		outside[commit] = true
	}
	maps.DeleteFunc(commitOf, func(_, commit string) bool { return !outside[commit] })
	return slices.Sorted(maps.Keys(commitOf)), nil
}

// commitsOf maps each object name to its commit, which for an annotated tag has another name. An
// object that is gone, or that is no commit, is left out.
func (r *Reader) commitsOf(dir string, names []string) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	input := strings.Join(names, "^{commit}\n") + "^{commit}\n"
	out, err := r.outputWithInput(dir, strings.NewReader(input), "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil, err
	}
	answers := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(answers) != len(names) {
		return nil, fmt.Errorf("git cat-file gave %d answers for %d objects", len(answers), len(names))
	}
	commitOf := map[string]string{}
	for i, answer := range answers {
		if objectName.MatchString(answer) {
			commitOf[names[i]] = answer
		}
	}
	return commitOf, nil
}

// StagedPaths lists what the index of a git directory holds besides its HEAD. It needs no working tree.
func (r *Reader) StagedPaths(gitDir string) ([]string, error) {
	return r.nulList(gitDir, "diff-index", "--cached", "--name-only", "-z", "HEAD")
}

// UpdateRefs applies the update-ref commands together or not at all. Git holds the lock of every
// reference in them while whileLocked runs, and an error from it leaves each reference as it was.
func UpdateRefs(dir string, commands []string, whileLocked func() error) error {
	cmd := exec.Command("git", "-C", dir, "update-ref", "--create-reflog", "--no-deref", "-m", "wk set-aside", "--stdin")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	answers := bufio.NewReader(stdout)
	step := func(want string, lines ...string) error {
		if _, err := fmt.Fprintln(stdin, strings.Join(lines, "\n")); err != nil {
			return err
		}
		answer, err := answers.ReadString('\n')
		if err != nil || strings.TrimSpace(answer) != want+": ok" {
			return errors.Join(fmt.Errorf("git update-ref did not %s", want), err)
		}
		return nil
	}
	err = step("start", "start")
	if err == nil {
		err = step("prepare", append(slices.Clone(commands), "prepare")...)
	}
	if err == nil && whileLocked != nil {
		err = whileLocked()
	}
	if err == nil {
		err = step("commit", "commit")
	}
	// Git drops a transaction that is still open when its input ends.
	closed := stdin.Close()
	waited := cmd.Wait()
	if err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return fmt.Errorf("%w: %s", err, text)
		}
		return err
	}
	return errors.Join(closed, waited)
}
