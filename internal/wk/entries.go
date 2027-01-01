package wk

import (
	"errors"
	"fmt"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
)

// A pass that stops between the lock and the unlock leaves this reason, and the next pass finds it.
const heldDuringPrune = "wk gc holds this entry while it clears others"

// clearEntry clears the entry of a worktree whose directory is gone. It uses `git worktree prune`,
// because `git worktree remove` deletes a directory that came back in the meantime. prune takes no
// list of entries, so each one that must stay is locked while it runs.
func (e *Env) clearEntry(w gitx.Worktree) error {
	return e.underEntryLocks(func() error {
		err := e.holdEntriesThatStay()
		if err == nil {
			_, err = gitx.Run(e.Repo.Primary, "worktree", "prune")
		}
		if err := errors.Join(err, e.releaseHeldEntries()); err != nil {
			return err
		}
		return e.refuseRemainingEntry(w)
	})
}

func (e *Env) releaseEntriesOfAStoppedPass() error {
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	for _, w := range list {
		if w.LockReason == heldDuringPrune {
			return e.underEntryLocks(e.releaseHeldEntries)
		}
	}
	return nil
}

func (e *Env) underEntryLocks(run func() error) error {
	lock, err := flock.Take(e.lockPath(), true, func() { e.say("waiting for the template lock to prune") })
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return e.underAdminLock(run)
}

func (e *Env) holdEntriesThatStay() error {
	s, err := e.takeSurvey()
	if err != nil {
		return err
	}
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	for _, w := range list {
		if w.Bare || w.Locked || physical(w.Path) == s.primary || e.mayLoseEntry(s, w) {
			continue
		}
		if _, err := gitx.Run(e.Repo.Primary, "worktree", "lock", "--reason", heldDuringPrune, w.Path); err != nil {
			return err
		}
	}
	return nil
}

// A live directory can go away before prune runs. Only a detached HEAD can then lose a commit.
func (e *Env) mayLoseEntry(s survey, w gitx.Worktree) bool {
	if w.Prunable {
		return e.judge(s, w).Verdict == Prunable
	}
	return w.Branch != ""
}

func (e *Env) releaseHeldEntries() error {
	list, err := gitx.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	var failures []error
	for _, w := range list {
		if w.LockReason == heldDuringPrune {
			_, err := gitx.Run(e.Repo.Primary, "worktree", "unlock", w.Path)
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (e *Env) refuseRemainingEntry(w gitx.Worktree) error {
	list, err := gitx.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	for _, now := range list {
		if now.Path == w.Path {
			return fmt.Errorf("%s changed since it was judged, so its entry stays", e.display(w.Path))
		}
	}
	return nil
}
