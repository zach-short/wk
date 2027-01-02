package wk

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// admittedMarkerName is in the private git directory of a worktree that wk gave to a session. Its
// time counts as activity, so a cleanup that runs next waits for the quiet window.
const admittedMarkerName = "wk-admitted"

func admit(gitDir string) error {
	path := filepath.Join(gitDir, admittedMarkerName)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(path, now, now)
}

// underAdmission gives an existing worktree to a session. No removal runs at the same time: one that
// was first is complete, or is repaired, before run looks for the worktree.
func (e *Env) underAdmission(run func() error) error {
	lock, err := e.lockRemovals()
	if err != nil {
		return err
	}
	return errors.Join(run(), lock.Release())
}

// claimReason says who has the worktree claimed, or returns "".
func (e *Env) claimReason(wt string) (string, error) {
	claims, err := loadLeases(e.State)
	if err != nil {
		return "", err
	}
	claim, ok := claims.Workspaces[canonical(wt)]
	if !ok {
		return "", nil
	}
	return "it is claimed for row " + printable(claim.Row) + "; wk release in it ends the claim", nil
}
