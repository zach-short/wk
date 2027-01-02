package wk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
		err := e.holdEntriesBesides(w)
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

func (e *Env) holdEntriesBesides(target gitx.Worktree) error {
	s, err := e.takeSurvey()
	if err != nil {
		return err
	}
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	for _, w := range list {
		if w.Bare || w.Locked || physical(w.Path) == s.primary || w.Path == target.Path && e.judge(s, w).Verdict == Prunable {
			continue
		}
		if _, err := gitx.Run(e.Repo.Primary, "worktree", "lock", "--reason", heldDuringPrune, w.Path); err != nil {
			return err
		}
	}
	return nil
}

// entryHolds says what the private git data of a worktree holds that nothing else has, when the
// directory of the worktree is gone. Git runs in the private directory itself.
func (e *Env) entryHolds(s survey, w gitx.Worktree) ([]string, error) {
	dir, err := e.entryDir(w)
	if err != nil {
		return nil, err
	}
	var holds []string
	staged, err := e.git.StagedPaths(dir)
	if err != nil {
		return nil, err
	}
	if len(staged) > 0 {
		holds = append(holds, count(len(staged), "staged path", "staged paths")+" such as "+printable(staged[0]))
	}
	refs, err := e.git.PrivateRefs(dir)
	if err != nil {
		return nil, err
	}
	if len(refs) > 0 {
		holds = append(holds, count(len(refs), "reference", "references")+" such as "+printable(refs[0]))
	}
	settings, err := e.git.PrivateSettings(dir)
	if err != nil {
		return nil, err
	}
	if len(settings) > 0 {
		holds = append(holds, count(len(settings), "git setting", "git settings")+" such as "+printable(settings[0]))
	}
	operation, err := e.git.UnfinishedOperation(dir)
	if err != nil {
		return nil, err
	}
	if operation != "" {
		holds = append(holds, "an unfinished "+operation)
	}
	files, err := privateFiles(e.git, dir)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(name string) bool { return name == commitMessageName })
	if len(files) > 0 {
		holds = append(holds, "a file that git does not know, "+printable(files[0]))
	}
	named, err := e.git.NamedCommits(dir)
	if err != nil {
		return nil, err
	}
	outside, err := e.git.NotIn(e.Repo.Primary, named, s.base)
	if err != nil {
		return nil, err
	}
	outside = slices.DeleteFunc(outside, func(commit string) bool { return e.git.IsReferenced(e.Repo.Primary, commit) })
	if len(outside) > 0 {
		holds = append(holds, count(len(outside), "commit", "commits")+" such as "+shortHash(outside[0]))
	}
	return holds, nil
}

func (e *Env) entryDir(w gitx.Worktree) (string, error) {
	dirs, err := e.gitDirs()
	if err != nil {
		return "", err
	}
	for _, dir := range dirs[1:] {
		data, err := os.ReadFile(filepath.Join(dir, "gitdir"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		path := strings.TrimRight(string(data), "\n")
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if filepath.Dir(filepath.Clean(path)) == filepath.Clean(w.Path) {
			return dir, nil
		}
	}
	return "", errors.New("its private git directory was not found")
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
