package gitx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RetiredRefs holds the references that wk keeps for what it set aside.
const RetiredRefs = "refs/wk/retired/"

var anyObjectName = regexp.MustCompile(`\b(?:[0-9a-f]{64}|[0-9a-f]{40})\b`)

// NamedCommits lists the commits that only the private records of the worktree or git directory dir
// name: its HEAD log, its root references and FETCH_HEAD.
func (r *Reader) NamedCommits(dir string) ([]string, error) {
	commits, err := r.LogCommits(dir, "HEAD")
	if err != nil {
		return nil, err
	}
	gitDir, err := r.GitDir(dir)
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

// LogCommits lists the commits in the reflog of ref. A reference without a log has none.
func (r *Reader) LogCommits(dir, ref string) ([]string, error) {
	out, err := r.Run(dir, "log", "--walk-reflogs", "--format=%H", ref, "--")
	if err != nil {
		return nil, err
	}
	return distinct(strings.Fields(out)), nil
}

func distinct(names []string) []string {
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(name string) bool { return name == "" })
}

// NotIn returns the commits that base does not contain. An object that is gone already is left out.
func (r *Reader) NotIn(dir string, commits []string, base string) ([]string, error) {
	return r.outside(dir, commits, "--not", base)
}

// NotOnBranches returns the commits that no branch, tag or remote branch contains.
func (r *Reader) NotOnBranches(dir string, commits []string) ([]string, error) {
	return r.outside(dir, commits, "--not", "--branches", "--tags", "--remotes")
}

func (r *Reader) outside(dir string, commits []string, not ...string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	input := strings.Join(commits, "\n") + "\n"
	args := append([]string{"rev-list", "--ignore-missing", "--stdin"}, not...)
	out, err := r.outputWithInput(dir, strings.NewReader(input), args...)
	if err != nil {
		return nil, err
	}
	outside := map[string]bool{}
	for _, commit := range strings.Fields(string(out)) {
		outside[commit] = true
	}
	return slices.DeleteFunc(distinct(slices.Clone(commits)), func(commit string) bool { return !outside[commit] }), nil
}

// StagedPaths lists what the index of a git directory holds besides its HEAD. It needs no working tree.
func (r *Reader) StagedPaths(gitDir string) ([]string, error) {
	return r.nulList(gitDir, "diff-index", "--cached", "--name-only", "-z", "HEAD")
}

// UpdateRefs applies the update-ref commands together or not at all. Git holds the lock of every
// reference in them while whileLocked runs, and an error from it leaves each reference as it was.
func UpdateRefs(dir string, commands []string, whileLocked func() error) error {
	cmd := exec.Command("git", "-C", dir, "update-ref", "--create-reflog", "-m", "wk set-aside", "--stdin")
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
