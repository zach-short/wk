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
	state, until := "finished", f.keptUntil()
	if !f.record.RemovalFinished {
		state, until = "unfinished", "never"
	}
	if e.hasExpired(f) {
		state = "expired"
	}
	if f.holdsWorktree() || f.holdsFolder() {
		if _, err := os.Lstat(f.moved()); errors.Is(err, fs.ErrNotExist) {
			state = "missing"
		}
	}
	return fmt.Sprintf(row, printable(f.id()), state, until, printable(f.source()))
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
	if err := e.putBack(f); err != nil {
		return fmt.Errorf("restoring %s to %s: %w", printable(name), printable(f.source()), err)
	}
	_, err = fmt.Fprintf(out, "restored %s from set-aside %s\n", printable(f.source()), printable(name))
	return err
}

func (e *Env) putBack(f setAsideFolder) error {
	switch {
	case f.holdsFolder():
		return f.putFolderBack()
	case f.holdsWorktree():
		return e.restoreWorktree(f)
	}
	if err := e.restoreBranch(f); err != nil {
		return err
	}
	return e.forgetBranch(f)
}

// restoreWorktree marks the entry as unfinished first, so that the next wk command completes a
// restore that stopped.
func (e *Env) restoreWorktree(f setAsideFolder) error {
	if there, err := present(f.record.Worktree); err != nil {
		return err
	} else if there {
		if moved, err := present(f.moved()); err != nil || moved {
			return errors.Join(err, errors.New("something is at its original path"))
		}
	}
	before := f
	f.record.RemovalFinished = false
	if err := writeSetAsideRecord(f); err != nil {
		return err
	}
	err := e.putWorktreeBack(f)
	if err == nil {
		return nil
	}
	if unmoved, unread := present(f.moved()); unread != nil || !unmoved {
		return errors.Join(err, unread)
	}
	return errors.Join(err, writeSetAsideRecord(before))
}

// entryNamed compares name with the directory's own list, so no spelling of a path can match.
func (e *Env) entryNamed(name string) (string, error) {
	entries, err := os.ReadDir(e.setAsideDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, d := range entries {
		if d.IsDir() && strings.TrimPrefix(d.Name(), deletingPrefix) == name {
			return filepath.Join(e.setAsideDir(), d.Name()), nil
		}
	}
	return "", fmt.Errorf("%q is not the name of a set-aside entry; wk gc set-aside lists them", name)
}

func (e *Env) restorable(entry string) (setAsideFolder, error) {
	f, err := e.readSetAside(entry)
	if err != nil {
		return setAsideFolder{}, fmt.Errorf("its record cannot be used: %w", err)
	}
	if f.record.Deleting {
		return setAsideFolder{}, errors.New("its deletion has started")
	}
	switch {
	case f.holdsFolder():
		if _, err := os.Lstat(f.moved()); err != nil {
			return setAsideFolder{}, fmt.Errorf("its folder cannot be read: %w", err)
		}
		return f, e.refuseRestoreTarget(f.record.Original)
	case f.holdsWorktree():
		if err := e.refuseRestoreTarget(f.record.Worktree); err != nil {
			return f, err
		}
		return f, e.refuseRestoreBeforeOuter(f)
	}
	retired, err := e.isRetired(f)
	if err == nil && !retired {
		err = fmt.Errorf("its branch %s has no kept commit", f.record.Branch)
	}
	return f, err
}

// refuseRestoreBeforeOuter waits for the worktree that f was in, because the folders that the
// restore of f makes would take its path.
func (e *Env) refuseRestoreBeforeOuter(f setAsideFolder) error {
	return e.eachSetAside(func(_ string, other setAsideFolder, unreadable error) error {
		if unreadable == nil && other.holdsWorktree() && other.record.Worktree != f.record.Worktree && isBelow(f.record.Worktree, other.record.Worktree) {
			if back, err := present(other.record.Worktree); err != nil || back {
				return err
			}
			return fmt.Errorf("it was in %s, which is set aside too; wk gc restore %s comes first", printable(other.record.Worktree), other.id())
		}
		return nil
	})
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
