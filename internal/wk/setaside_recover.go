package wk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

// lockRemovals takes the removal lock and first repairs what a removal that stopped left, so each
// removal, restore and deletion starts from whole entries.
func (e *Env) lockRemovals() (*flock.Lock, error) {
	lock, err := takeRemovalLockVia(e.limitingGitReads().git, e.Repo.Primary)
	if err != nil {
		return nil, err
	}
	e.recoverStopped()
	return lock, nil
}

// recoverStopped puts back each worktree whose removal stopped, because a session may use it. An
// entry that it cannot repair stays, and nothing deletes it.
func (e *Env) recoverStopped() {
	err := e.eachSetAside(func(entry string, f setAsideFolder, unreadable error) error {
		if errors.Is(unreadable, fs.ErrNotExist) {
			dropBareEntry(entry)
			return nil
		}
		if unreadable != nil || f.record.RemovalFinished && !f.record.Deleting {
			return nil
		}
		if err := e.recoverEntry(f); err != nil {
			e.say("%s: a removal stopped, and wk could not repair it: %v", entry, err)
		}
		return nil
	})
	if err := errors.Join(err, e.healBranches()); err != nil {
		e.say("the set-aside entries could not all be checked: %v", err)
	}
}

// dropBareEntry clears the folder of a removal that was killed before it wrote its record. Anything
// else in the folder keeps it. An older wk takes no lock for a new entry, so a recent one stays.
func dropBareEntry(entry string) {
	if info, err := os.Lstat(entry); err != nil || time.Since(info.ModTime()) < gitLockLife {
		return
	}
	_ = os.Remove(filepath.Join(entry, setAsideRecordName+".tmp"))
	_ = os.Remove(entry)
}

func (e *Env) recoverEntry(f setAsideFolder) error {
	switch {
	case f.record.Deleting:
		return e.deleteEntry(f)
	case f.holdsWorktree():
		if err := e.putWorktreeBack(f); err != nil {
			return err
		}
		e.say("put %s back, because its removal stopped", e.display(f.record.Worktree))
		return nil
	case f.holdsFolder():
		return nil
	}
	retired, err := e.isRetired(f)
	if err != nil {
		return err
	}
	if !retired {
		return e.forgetBranch(f)
	}
	f.record.RemovalFinished = true
	return writeSetAsideRecord(f)
}
