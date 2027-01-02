package wk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
)

// A refusal is a reason to keep a worktree or a branch. It is not a failure of the pass.
type refusal struct{ reason string }

func (r refusal) Error() string { return r.reason }

func refuse(format string, args ...any) error { return refusal{fmt.Sprintf(format, args...)} }

func isRefusal(err error) bool {
	var r refusal
	return errors.As(err, &r)
}

func (f setAsideFolder) lockReason() string {
	return "wk set-aside " + f.id() + "; wk gc restore " + f.id() + " brings it back"
}

// setAsideWorktree moves the worktree w into a new entry with one rename and deletes nothing. A
// write before the rename moves with the worktree, and a write after it fails or lands in the entry,
// so no check has to win a race. recheck looks at the moved worktree, and an error from it puts the
// worktree back. The worktree stays registered and locked, so its index, logs and private
// references keep their objects, and its HEAD is detached, so its branch is free. The caller holds
// the removal lock.
func (e *Env) setAsideWorktree(w gitx.Worktree, recheck func(moved string) error) (setAsideFolder, error) {
	inside, err := isInside(e.setAsideDir(), w.Path)
	if err != nil {
		return setAsideFolder{}, fmt.Errorf("checking where %s is failed: %w", e.setAsideDir(), err)
	}
	if inside {
		return setAsideFolder{}, fmt.Errorf("the state directory %s is inside the worktree, so it cannot be set aside", e.State)
	}
	if err := e.refuseUnmovable(w); err != nil {
		return setAsideFolder{}, err
	}
	f, err := e.newEntry(setAsideRecord{Worktree: filepath.Clean(w.Path), Head: w.Head, Branch: w.Branch})
	if err != nil {
		return setAsideFolder{}, err
	}
	if _, err := gitx.Run(e.Repo.Primary, "worktree", "lock", "--reason", f.lockReason(), w.Path); err != nil {
		return setAsideFolder{}, errors.Join(err, dropEntry(f.entry))
	}
	err = e.moveWorktree(w.Path, f.moved())
	if err == nil {
		err = e.refuseInnerWorktrees(w.Path, f.moved())
	}
	if err == nil {
		err = recheck(f.moved())
	}
	if err == nil {
		err = e.settle(&f)
	}
	if err == nil {
		return f, nil
	}
	if back := e.putWorktreeBack(f); back != nil {
		return setAsideFolder{}, fmt.Errorf("%w; %s was not put back and is at %s: %w", err, printable(w.Path), f.moved(), back)
	}
	return setAsideFolder{}, err
}

// refuseInnerWorktree finds another worktree in the folder outer. The move would take it from its
// session, and git worktree prune would then clear its index and its log. Git keeps the path of an
// inner worktree when outer moves, so the answer is the same before and after the move.
func (e *Env) refuseInnerWorktree(outer string) error {
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	within := filepath.Clean(outer) + string(filepath.Separator)
	for _, w := range list {
		if len(w.Path) > len(within) && strings.EqualFold(w.Path[:len(within)], within) {
			return refuse("another worktree is in it: %s", e.display(w.Path))
		}
	}
	return nil
}

// moveWorktree forces only the lock that wk put on the worktree. It looks for the target first,
// because git moves a worktree into a directory that exists.
func (e *Env) moveWorktree(from, to string) error {
	return e.underAdminLock(func() error {
		if err := refuseExisting(to); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if _, err := gitx.Run(e.Repo.Primary, "worktree", "move", "--force", "--force", from, to); err != nil {
			return err
		}
		return e.undoNestedMove(from, to)
	})
}

// undoNestedMove moves the worktree back when a folder appeared at the target after the check,
// because git then moves the worktree into that folder.
func (e *Env) undoNestedMove(from, to string) error {
	nested := filepath.Join(to, filepath.Base(from))
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(w gitx.Worktree) bool { return physical(w.Path) == physical(nested) }) {
		return nil
	}
	if _, err := gitx.Run(e.Repo.Primary, "worktree", "move", "--force", "--force", nested, from); err != nil {
		return fmt.Errorf("a folder appeared at %s, and the worktree is in it now: %w", printable(to), err)
	}
	return errExists
}

func (e *Env) settle(f *setAsideFolder) error {
	w, found, err := e.lockedFor(*f)
	if err != nil {
		return err
	}
	if !found || w.Head != f.record.Head || w.Branch != f.record.Branch {
		return refuse("its HEAD moved during the removal")
	}
	named, err := e.unlimitedReads().NamedCommits(f.moved())
	if err != nil {
		return fmt.Errorf("its history could not be read: %w", err)
	}
	if err := e.pin(*f, append(named, f.record.Head)); err != nil {
		return err
	}
	if f.record.Branch != "" {
		if _, err := gitx.Run(f.moved(), "update-ref", "--no-deref", "-m", "wk set-aside", "HEAD", f.record.Head, f.record.Head); err != nil {
			return refuse("its HEAD moved during the removal")
		}
	}
	digest, err := e.privateDigest(f.moved())
	if err != nil {
		return fmt.Errorf("its private git data could not be read: %w", err)
	}
	// The time of this file is from the same clock as the times of the files in the worktree.
	if err := os.WriteFile(filepath.Join(f.entry, setAsideSettledName), []byte(digest+"\n"), 0o644); err != nil {
		return err
	}
	finished := *f
	finished.record.RemovalFinished = true
	if err := writeSetAsideRecord(finished); err != nil {
		return err
	}
	*f = finished
	return nil
}

// reads gives each read its own limit, because one that passes it must not fail the reads that put
// a worktree back.
func (e *Env) reads() *gitx.Reader { return gitx.NewReader(e.gitReadLimit) }

func (e *Env) unlimitedReads() *gitx.Reader { return gitx.NewReader(0) }

func (f setAsideFolder) pins() string { return gitx.RetiredRefs + f.id() + "/" }

func (f setAsideFolder) pinOf(commit string) string { return f.pins() + "only/" + commit }

func (f setAsideFolder) tipRef() string { return f.pins() + "tip" }

// pin gives each commit that the base does not hold a reference, because git drops a commit that
// only a log names when the log entry expires.
func (e *Env) pin(f setAsideFolder, commits []string) error {
	outside, err := e.unlimitedReads().NotIn(e.Repo.Primary, commits, "refs/heads/"+e.Cfg.Workspace.Base)
	if err != nil {
		return fmt.Errorf("its history could not be compared with %s: %w", e.Cfg.Workspace.Base, err)
	}
	var commands []string
	for _, commit := range outside {
		commands = append(commands, "update "+f.pinOf(commit)+" "+commit)
	}
	if len(commands) == 0 {
		return nil
	}
	return gitx.UpdateRefs(e.Repo.Primary, commands, nil)
}

func (e *Env) pinned(f setAsideFolder) ([]string, error) {
	out, err := e.reads().Run(e.Repo.Primary, "for-each-ref", "--format=%(objectname)", f.pins()+"only/")
	return strings.Fields(out), err
}

func (e *Env) dropPins(f setAsideFolder, commits []string) error {
	var commands []string
	for _, commit := range commits {
		commands = append(commands, "delete "+f.pinOf(commit)+" "+commit)
	}
	if len(commands) == 0 {
		return nil
	}
	return gitx.UpdateRefs(e.Repo.Primary, commands, nil)
}

// putWorktreeBack undoes setAsideWorktree from any step at which it stopped, and continues a
// restore that stopped. It overwrites nothing.
func (e *Env) putWorktreeBack(f setAsideFolder) error {
	if err := e.reconnect(f); err != nil {
		return err
	}
	original, moved := f.record.Worktree, f.moved()
	isMoved, err := present(moved)
	if err != nil {
		return err
	}
	if isMoved {
		if err := e.moveWorktree(moved, original); err != nil {
			if errors.Is(err, errExists) {
				return errors.New("something is at its original path")
			}
			return err
		}
	}
	w, found, err := e.lockedFor(f)
	if err != nil {
		return err
	}
	if !found {
		if isMoved {
			return errors.New("git does not list it after the move")
		}
		if err := e.restoreBranch(f); err != nil && !isRefusal(err) {
			return err
		}
		if err := e.dropPinsNamedBy(f, ""); err != nil {
			return err
		}
		return dropEntry(f.entry)
	}
	if err := e.reattachBranch(f, w); err != nil {
		return err
	}
	if err := e.dropPinsNamedBy(f, original); err != nil {
		return err
	}
	if _, err := gitx.Run(e.Repo.Primary, "worktree", "unlock", w.Path); err != nil {
		return err
	}
	return dropEntry(f.entry)
}

// reconnect repairs the path git has for a moved worktree when the process stopped between the
// rename and git's own record of it. Git lists no worktree whose record it had only begun to write.
func (e *Env) reconnect(f setAsideFolder) error {
	w, found, err := e.lockedFor(f)
	if err != nil {
		return err
	}
	if found {
		if ok, err := present(w.Path); err != nil || ok {
			return err
		}
	} else if known, err := e.hasPrivateDir(f); err != nil || !known {
		return err
	}
	for _, p := range []string{f.moved(), f.record.Worktree} {
		if ok, err := present(filepath.Join(p, ".git")); err != nil {
			return err
		} else if ok {
			_, err := gitx.Run(e.Repo.Primary, "worktree", "repair", p)
			return err
		}
	}
	return errors.New("git lists it, but its folder is not at either path")
}

func (e *Env) hasPrivateDir(f setAsideFolder) (bool, error) {
	dirs, err := e.gitDirs()
	if err != nil {
		return false, err
	}
	for _, dir := range dirs[1:] {
		if locked, err := hasLine(filepath.Join(dir, "locked"), f.lockReason()); err != nil || locked {
			return locked, err
		}
	}
	return false, nil
}

func (e *Env) lockedFor(f setAsideFolder) (gitx.Worktree, bool, error) {
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return gitx.Worktree{}, false, err
	}
	i := slices.IndexFunc(list, func(w gitx.Worktree) bool { return w.LockReason == f.lockReason() })
	if i < 0 {
		return gitx.Worktree{}, false, nil
	}
	return list[i], true, nil
}

// reattachBranch leaves HEAD detached when the branch is not as it was, because the worktree would
// otherwise show the difference as its own changes.
func (e *Env) reattachBranch(f setAsideFolder, w gitx.Worktree) error {
	if f.record.Branch == "" || w.Branch != "" {
		return nil
	}
	if w.Head != f.record.Head {
		e.say("%s stays detached: its HEAD is not the commit it had", e.display(w.Path))
		return nil
	}
	if err := e.restoreBranch(f); err != nil && !isRefusal(err) {
		return err
	}
	ref := "refs/heads/" + f.record.Branch
	own, err := e.reads().GitDir(w.Path)
	if err != nil {
		return err
	}
	holder, err := e.branchHolder(f.record.Branch, own)
	if err != nil {
		return err
	}
	if tip, err := e.reads().Commit(e.Repo.Primary, ref); err != nil || tip != w.Head || holder != "" {
		e.say("%s stays detached at %s: branch %s is not as it was", e.display(w.Path), shortHash(w.Head), f.record.Branch)
		return nil
	}
	_, err = gitx.Run(w.Path, "symbolic-ref", "-m", "wk restore", "HEAD", ref)
	return err
}

// dropPinsNamedBy keeps a pin whose commit no log names any more.
func (e *Env) dropPinsNamedBy(f setAsideFolder, worktree string) error {
	pins, err := e.pinned(f)
	if err != nil || len(pins) == 0 {
		return err
	}
	var named []string
	if worktree != "" {
		if named, err = e.unlimitedReads().NamedCommits(worktree); err != nil {
			return err
		}
	}
	if f.record.Branch != "" && gitx.BranchExists(e.Repo.Primary, f.record.Branch) {
		log, err := e.unlimitedReads().LogCommits(e.Repo.Primary, "refs/heads/"+f.record.Branch)
		if err != nil {
			return err
		}
		named = append(named, log...)
	}
	held := slices.DeleteFunc(slices.Clone(pins), func(commit string) bool { return !slices.Contains(named, commit) })
	if left := len(pins) - len(held); left > 0 {
		e.say("%s that no log names any more stays at %s", count(left, "commit", "commits"), f.pins())
	}
	return e.dropPins(f, held)
}

func present(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
