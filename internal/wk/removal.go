package wk

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
)

const (
	removalLockName  = "wk-removal.lock"
	removalLockRetry = 50 * time.Millisecond
)

// The installed WorktreeRemove hook has a 120 s timeout (internal/settings), so the wait stays
// under it and leaves time for the removal itself.
var removalLockWait = time.Minute

func takeRemovalLock(primary string) (*flock.Lock, error) {
	return takeRemovalLockVia(nil, primary)
}

func takeRemovalLockVia(git *gitx.Reader, primary string) (*flock.Lock, error) {
	common, err := commonDirVia(git, primary)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(common, removalLockName)
	for deadline := time.Now().Add(removalLockWait); ; time.Sleep(removalLockRetry) {
		lock, ok, err := flock.TryTake(path, true)
		switch {
		case err != nil:
			return nil, err
		case ok:
			return lock, nil
		case time.Now().After(deadline):
			return nil, fmt.Errorf("another wk removal in this repository still held %s after %s", path, removalLockWait)
		}
	}
}

func refuseSubmoduleFiles(git *gitx.Reader, wt string) error {
	if err := refuseInitializedSubmodule(git, wt); err != nil {
		return err
	}
	return refuseFilesInSubmoduleFolders(git, wt)
}

func refuseInitializedSubmodule(git *gitx.Reader, wt string) error {
	gd, err := privateGitDir(wt)
	if err != nil {
		return err
	}
	modules, err := os.ReadDir(filepath.Join(gd, "modules"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(modules) > 0 {
		return errors.New("it has had a submodule initialized, and removing it would delete that submodule's git data")
	}
	submodules, err := submodulePaths(git, wt)
	if err != nil {
		return err
	}
	for _, rel := range submodules {
		switch _, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(rel), ".git")); {
		case err == nil:
			return fmt.Errorf("its submodule %s is initialized, and wk cannot check the ignored files in it", printable(rel))
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
	}
	return nil
}

func submodulePaths(git *gitx.Reader, wt string) ([]string, error) {
	staged, err := git.Run(wt, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range strings.Split(staged, "\x00") {
		if info, rel, _ := strings.Cut(entry, "\t"); strings.HasPrefix(info, "160000 ") {
			paths = append(paths, rel)
		}
	}
	return paths, nil
}

func refuseFilesInSubmoduleFolders(git *gitx.Reader, wt string) error {
	submodules, err := submodulePaths(git, wt)
	if err != nil {
		return err
	}
	for _, rel := range submodules {
		entries, err := os.ReadDir(filepath.Join(wt, filepath.FromSlash(rel)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("the folder of its submodule %s holds files that git does not list", printable(rel))
		}
	}
	return nil
}

// privateState says what a removal of wt would delete although git calls its files clean.
func privateState(git *gitx.Reader, wt string) ([]string, error) {
	reasons, err := unlistedState(git, wt)
	if err != nil {
		return nil, err
	}
	operation, err := git.UnfinishedOperation(wt)
	if err != nil {
		return nil, err
	}
	if operation != "" {
		reasons = append(reasons, "it has an unfinished "+operation)
	}
	return reasons, nil
}

// unlistedState is the part of privateState that git status does not show at all.
func unlistedState(git *gitx.Reader, wt string) ([]string, error) {
	var reasons []string
	refs, err := git.PrivateRefs(wt)
	if err != nil {
		return nil, err
	}
	if len(refs) > 0 {
		reasons = append(reasons, "it has "+count(len(refs), "reference", "references")+" that no other worktree has, such as "+printable(refs[0]))
	}
	settings, err := git.PrivateSettings(wt)
	if err != nil {
		return nil, err
	}
	if len(settings) > 0 {
		reasons = append(reasons, "it has "+count(len(settings), "git setting", "git settings")+" of its own, such as "+printable(settings[0]))
	}
	nested, err := git.NestedRepositories(wt)
	if err != nil {
		return nil, err
	}
	if len(nested) > 0 {
		reasons = append(reasons, "its folder "+printable(nested[0])+" holds a git repository of its own")
	}
	return reasons, nil
}

func refuseUnlistedState(wt string) error {
	return refuseAny(unlistedState(nil, wt))
}

func refusePrivateState(wt string) error {
	return refuseAny(privateState(nil, wt))
}

func refuseAny(reasons []string, err error) error {
	if err != nil {
		return fmt.Errorf("its own git data could not be checked: %s", printable(err.Error()))
	}
	if len(reasons) > 0 {
		return errors.New(strings.Join(reasons, "; "))
	}
	return nil
}

func refuseUse(wt string, refuseHead func(head string) error) error {
	if branch, err := gitx.Run(wt, "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		return errors.New("it is on branch " + branch)
	}
	head, err := gitx.Commit(wt, "HEAD")
	if err != nil {
		return errors.New("its HEAD cannot be read")
	}
	if err := refuseHead(head); err != nil {
		return err
	}
	if err := ensureIndex(wt); err != nil {
		return fmt.Errorf("its changes could not be checked: %w", err)
	}
	return refuseChanges(wt)
}

// ensureIndex gives a worktree whose checkout stopped early the index of its HEAD, because git
// cannot tell a file someone added from a checked-out one without it. It writes no file in the
// worktree itself.
func ensureIndex(wt string) error {
	gd, err := privateGitDir(wt)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(gd, "index")); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err = gitx.Run(wt, "read-tree", "HEAD")
	return err
}

func refuseChanges(wt string) error {
	staged, err := gitx.Staged(wt)
	if err != nil {
		return fmt.Errorf("git could not list its staged changes: %w", err)
	}
	if len(staged) > 0 {
		return errors.New("it has " + count(len(staged), "staged path", "staged paths"))
	}
	dirty, err := gitx.DirtyPaths(wt)
	if err != nil {
		return fmt.Errorf("git could not list its changes: %w", err)
	}
	hidden, err := gitx.HiddenEdits(wt)
	if err != nil {
		return fmt.Errorf("git could not list its hidden changes: %w", err)
	}
	changed := slices.Concat(dirty, hidden)
	slices.Sort(changed)
	copied := readCopied(wt)
	work := 0
	for _, rel := range slices.Compact(changed) {
		file := filepath.Join(wt, filepath.FromSlash(rel))
		if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if unchanged, err := copied.unchanged(file, rel); err != nil || !unchanged {
			work++
		}
	}
	if work > 0 {
		return errors.New("it has " + count(work, "changed path", "changed paths"))
	}
	return nil
}

// removeOwnWorktree removes a worktree wk made for itself. It moves the worktree to an entry first
// and checks it there, so a write that comes late is found or refused. It then deletes the entry,
// and keeps one that may hold more than caches. The caller holds the removal lock, and refuseHead
// says why the detached HEAD may hold a commit nothing else has.
func (e *Env) removeOwnWorktree(wt string, refuseHead func(head string) error) error {
	check := func(at string) error { return e.refuseOwnRemoval(at, refuseHead) }
	if err := check(wt); err != nil {
		return err
	}
	w, found := worktreeAt(e.Repo.Primary, wt)
	if !found {
		return errors.New("git does not list it")
	}
	f, err := e.setAsideWorktree(w, check)
	if err != nil {
		return err
	}
	if err := e.refuseOwnDeletion(f, check); err != nil {
		e.keepOwnEntry(f, err)
		return nil
	}
	err = e.discard(io.Discard, f, nil)
	if isRefusal(err) {
		e.keepOwnEntry(f, err)
		return nil
	}
	return err
}

// keepOwnEntry pins the commits again, because the reason can be one that came after the first pins.
func (e *Env) keepOwnEntry(f setAsideFolder, reason error) {
	named, err := e.unlimitedReads().NamedCommits(f.moved())
	if err == nil {
		err = e.pin(f, named)
	}
	e.say("%s: %v", f.notice(), errors.Join(reason, err))
}

// refuseOwnDeletion runs check again after the entry is settled. An earlier write is found here, and
// discard finds a later one by its time.
func (e *Env) refuseOwnDeletion(f setAsideFolder, check func(at string) error) error {
	if err := check(f.moved()); err != nil {
		return err
	}
	pins, err := e.pinned(f)
	if err != nil {
		return err
	}
	unnamed, err := e.unlimitedReads().NotOnBranches(e.Repo.Primary, pins)
	if err != nil {
		return err
	}
	if len(unnamed) > 0 {
		return refuse("only its log names commit %s", shortHash(unnamed[0]))
	}
	copies, err := e.copiesMainLacks(f.moved())
	if err != nil {
		return err
	}
	if len(copies) > 0 {
		return refuse("the main checkout no longer has %s as it was copied", printable(copies[0]))
	}
	files, err := privateFiles(e.git, f.moved())
	if err != nil {
		return err
	}
	if len(files) > 0 {
		return refuse("its git directory has %s, which git does not need", printable(files[0]))
	}
	more, err := e.mayHoldMoreThanCaches(f.moved())
	if err == nil && more {
		err = refuse("a folder in it may be more than a cache")
	}
	return err
}

func (e *Env) refuseOwnRemoval(wt string, refuseHead func(head string) error) error {
	if err := refuseUse(wt, refuseHead); err != nil {
		return err
	}
	if err := refuseSubmoduleFiles(nil, wt); err != nil {
		return err
	}
	if err := refusePrivateState(wt); err != nil {
		return err
	}
	ignored, err := e.ignoredContent(wt)
	if err != nil {
		return fmt.Errorf("its ignored files could not be checked: %s", printable(err.Error()))
	}
	if len(ignored.holds) > 0 {
		return errors.New(ignoredReason(ignored.holds))
	}
	return refuseOpenFiles(wt)
}

func (e *Env) mayHoldMoreThanCaches(wt string) (bool, error) {
	ignored, err := e.ignoredContent(wt)
	if err != nil || len(ignored.unsureFolders) > 0 {
		return true, err
	}
	nested, err := repositoriesIn(wt)
	return len(nested) > 0, err
}

func isInside(path, dir string) (bool, error) {
	target, err := os.Stat(dir)
	if err != nil {
		return false, err
	}
	return anyExistingParent(path, func(_ string, info os.FileInfo) bool { return os.SameFile(info, target) })
}

// anyExistingParent tests each existing directory above path, and path itself, with symlinks
// resolved.
func anyExistingParent(path string, test func(dir string, info os.FileInfo) bool) (bool, error) {
	existing := path
	for {
		if _, err := os.Stat(existing); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) || filepath.Dir(existing) == existing {
			return false, err
		}
		existing = filepath.Dir(existing)
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return false, err
	}
	for {
		info, err := os.Stat(resolved)
		if err != nil {
			return false, err
		}
		if test(resolved, info) {
			return true, nil
		}
		if filepath.Dir(resolved) == resolved {
			return false, nil
		}
		resolved = filepath.Dir(resolved)
	}
}
