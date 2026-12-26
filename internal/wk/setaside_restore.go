package wk

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (e *Env) ListSetAside(out io.Writer) error {
	found := false
	err := e.eachSetAside(func(entry string, f setAsideFolder, unreadable error) error {
		found = true
		_, err := fmt.Fprintln(out, e.setAsideRow(filepath.Base(entry), f, unreadable))
		return err
	})
	if err == nil && !found {
		_, err = fmt.Fprintln(out, "no set-aside folders")
	}
	return err
}

func (e *Env) setAsideRow(name string, f setAsideFolder, unreadable error) string {
	const row = "%-24s %-11s %-11s %s"
	if unreadable != nil {
		return fmt.Sprintf(row, printable(name), "unreadable", "never", printable(unreadable.Error()))
	}
	state, deletion := "finished", f.deletionDate()
	if !f.record.RemovalFinished {
		state, deletion = "unfinished", "never"
	}
	switch _, err := os.Lstat(f.moved()); {
	case errors.Is(err, fs.ErrNotExist):
		state = "missing"
	case e.hasExpired(f):
		state = "expired"
	}
	return fmt.Sprintf(row, printable(name), state, deletion, printable(f.record.Original))
}

// RestoreSetAside restores an unfinished entry too: the removal lock shows that no removal is
// still running, and the move cannot overwrite what a worktree that survived holds.
func (e *Env) RestoreSetAside(out io.Writer, name string) error {
	e = e.limitingGitReads()
	lock, err := takeRemovalLockVia(e.git, e.Repo.Primary)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	entry, err := e.entryNamed(name)
	if err != nil {
		return err
	}
	f, err := e.restorable(entry)
	if err != nil {
		return fmt.Errorf("nothing restored from %s: %w", printable(name), err)
	}
	if err := f.putBack(); err != nil {
		return fmt.Errorf("restoring %s to %s: %w", printable(name), printable(f.record.Original), err)
	}
	_, err = fmt.Fprintf(out, "restored %s from set-aside %s\n", printable(f.record.Original), printable(name))
	return err
}

// entryNamed compares name with the directory's own list, so no spelling of a path can match.
func (e *Env) entryNamed(name string) (string, error) {
	entries, err := os.ReadDir(e.setAsideDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, d := range entries {
		if d.IsDir() && d.Name() == name {
			return filepath.Join(e.setAsideDir(), name), nil
		}
	}
	return "", fmt.Errorf("%q is not the name of a set-aside entry; wk gc set-aside lists them", name)
}

func (e *Env) restorable(entry string) (setAsideFolder, error) {
	f, err := e.readSetAside(entry)
	if err != nil {
		return setAsideFolder{}, fmt.Errorf("its record cannot be used: %w", err)
	}
	if _, err := os.Lstat(f.moved()); err != nil {
		return setAsideFolder{}, fmt.Errorf("its folder cannot be read: %w", err)
	}
	return f, e.refuseRestoreTarget(f.record.Original)
}

// refuseRestoreTarget does not require the path to be in a worktree: the worktree is usually
// gone, and workspaces can live outside the main checkout.
func (e *Env) refuseRestoreTarget(original string) error {
	inGit, err := reachesGitDir(original)
	if err != nil {
		return err
	}
	if inGit {
		return fmt.Errorf("its original path %s is in a git directory", printable(original))
	}
	common, err := commonDirVia(e.git, e.Repo.Primary)
	if err != nil {
		return err
	}
	for _, dir := range []string{common, e.State} {
		inside, err := isInside(original, dir)
		if err != nil {
			return err
		}
		if inside {
			return fmt.Errorf("its original path %s is inside %s", printable(original), dir)
		}
	}
	return nil
}

func reachesGitDir(path string) (bool, error) {
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return true, nil
		}
	}
	return anyExistingParent(path, func(dir string, _ os.FileInfo) bool {
		return strings.EqualFold(filepath.Base(dir), ".git") || looksLikeGitDir(dir)
	})
}

func looksLikeGitDir(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) && exists(filepath.Join(dir, "objects")) && exists(filepath.Join(dir, "refs"))
}
