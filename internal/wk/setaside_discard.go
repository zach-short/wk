package wk

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/procs"
)

// DiscardSetAside deletes one entry. Only a person's command reaches it: no cleanup pass deletes.
func (e *Env) DiscardSetAside(out io.Writer, name string) error {
	e = e.limitingGitReads()
	lock, err := e.lockRemovals()
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	entry, err := e.entryNamed(name)
	if err != nil {
		return err
	}
	f, err := e.readSetAside(entry)
	if err != nil {
		return fmt.Errorf("nothing deleted: the record of %s cannot be used: %w", printable(name), err)
	}
	holds, err := e.onlyCopies(f)
	if err != nil {
		return fmt.Errorf("nothing deleted: %s could not be checked: %w", printable(name), err)
	}
	return e.discard(out, f, holds)
}

// DiscardExpired deletes each entry that is older than the retention time, except one that holds
// the only copy of something: that one needs its name in a command.
func (e *Env) DiscardExpired(out io.Writer) error {
	e = e.limitingGitReads()
	lock, err := e.lockRemovals()
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return e.eachSetAside(func(_ string, f setAsideFolder, unreadable error) error {
		if unreadable != nil || !e.hasExpired(f) {
			return nil
		}
		holds, err := e.onlyCopies(f)
		if err != nil {
			return fmt.Errorf("%s is kept: %w", f.id(), err)
		}
		if len(holds) > 0 {
			_, _ = fmt.Fprintf(out, "kept %s: it has %s; wk gc discard %s deletes it\n", f.entry, strings.Join(holds, "; "), f.id())
			return nil
		}
		return e.discard(out, f, nil)
	})
}

func (e *Env) discard(out io.Writer, f setAsideFolder, holds []string) error {
	if !f.record.RemovalFinished {
		return fmt.Errorf("nothing deleted: the removal of %s did not finish; wk gc restore %s brings it back", printable(f.source()), f.id())
	}
	f, err := e.withdrawEntry(f)
	if err != nil {
		return fmt.Errorf("nothing deleted from %s: %w", f.id(), err)
	}
	f.record.Deleting = true
	if err := writeSetAsideRecord(f); err != nil {
		return err
	}
	if err := e.deleteEntry(f); err != nil {
		return err
	}
	text := "deleted set-aside " + f.id() + ", which held " + printable(f.source())
	if len(holds) > 0 {
		text += "; it had " + strings.Join(holds, "; ")
	}
	_, _ = fmt.Fprintln(out, text)
	return nil
}

// withdrawEntry renames the entry before the last check, so a program that only knows its path can
// write nothing more in it.
func (e *Env) withdrawEntry(f setAsideFolder) (setAsideFolder, error) {
	withdrawn := f
	withdrawn.entry = filepath.Join(e.setAsideDir(), deletingPrefix+f.id())
	if f.entry == withdrawn.entry {
		f.entry = filepath.Join(e.setAsideDir(), f.id())
	} else if err := renameExclusive(f.entry, withdrawn.entry); err != nil {
		return f, err
	}
	err := refuseOpenFiles(withdrawn.entry)
	if err == nil {
		err = e.refuseLateChange(withdrawn)
	}
	if err != nil {
		return f, errors.Join(err, renameExclusive(withdrawn.entry, f.entry))
	}
	return withdrawn, nil
}

func refuseOpenFiles(dir string) error {
	open, err := procs.Open()
	if err != nil {
		return fmt.Errorf("the open files could not be read: %w", err)
	}
	if live := procs.In(open, physical(dir)); len(live) > 0 {
		return refuse("a process is working in it: %s", procList(live))
	}
	return nil
}

// refuseLateChange finds a file or a commit that came after the worktree was set aside and checked.
func (e *Env) refuseLateChange(f setAsideFolder) error {
	if !f.holdsWorktree() {
		return nil
	}
	if err := e.refuseLateCommit(f); err != nil {
		return err
	}
	if err := e.refuseLatePrivateChange(f); err != nil {
		return err
	}
	settled, err := os.Lstat(filepath.Join(f.entry, setAsideSettledName))
	if err != nil {
		return err
	}
	limit := changeTime(settled)
	return filepath.WalkDir(f.moved(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if changeTime(info).After(limit) {
			rel, _ := filepath.Rel(f.moved(), p)
			return refuse("%s changed after the worktree was set aside", printable(rel))
		}
		return nil
	})
}

func (e *Env) refuseLateCommit(f setAsideFolder) error {
	head, err := e.reads().Commit(f.moved(), "HEAD")
	if err != nil {
		return err
	}
	if head != f.record.Head {
		return refuse("its HEAD moved after the worktree was set aside")
	}
	outside, err := e.commitsAfterRemoval(f)
	if err != nil {
		return err
	}
	pins, err := e.pinned(f)
	if err != nil {
		return err
	}
	for _, commit := range outside {
		if !slices.Contains(pins, commit) {
			return refuse("commit %s was made in it after the worktree was set aside", shortHash(commit))
		}
	}
	return nil
}

// commitsAfterRemoval leaves out the history of the recorded HEAD, because the base can lose it later.
func (e *Env) commitsAfterRemoval(f setAsideFolder) ([]string, error) {
	named, err := e.unlimitedReads().NamedCommits(f.moved())
	if err != nil {
		return nil, err
	}
	return e.unlimitedReads().NotIn(e.Repo.Primary, named, "refs/heads/"+e.Cfg.Workspace.Base, f.record.Head)
}

// onlyCopies says what a deletion of the entry would lose for good.
func (e *Env) onlyCopies(f setAsideFolder) ([]string, error) {
	commits, err := e.keptCommits(f)
	if err != nil {
		return nil, err
	}
	var holds []string
	if len(commits) > 0 {
		holds = append(holds, count(len(commits), "commit", "commits")+" that "+e.Cfg.Workspace.Base+" does not hold, such as "+shortHash(commits[0]))
	}
	if !f.holdsWorktree() && !f.holdsFolder() {
		return holds, nil
	}
	nested, err := repositoriesIn(f.moved())
	if err != nil {
		return nil, err
	}
	if len(nested) > 0 {
		holds = append(holds, "a git repository of its own in "+printable(nested[0]))
	}
	if !f.holdsWorktree() {
		return holds, nil
	}
	changed, err := uncommittedPaths(e.git, f.moved())
	if err != nil {
		return nil, err
	}
	if len(changed) > 0 {
		holds = append(holds, count(len(changed), "changed path", "changed paths"))
	}
	ignored, err := e.ignoredContent(f.moved())
	if err != nil {
		return nil, err
	}
	if len(ignored.holds) > 0 {
		holds = append(holds, "ignored files such as "+printable(ignored.holds[0]))
	}
	if len(ignored.unsureFolders) > 0 {
		holds = append(holds, "a folder that may be more than a cache, "+printable(ignored.unsureFolders[0]))
	}
	copies, err := e.copiesMainLacks(f.moved())
	if err != nil {
		return nil, err
	}
	if len(copies) > 0 {
		holds = append(holds, "a copied file that the main checkout has no more or has with other content, "+printable(copies[0]))
	}
	private, err := privateState(e.git, f.moved())
	if err != nil {
		return nil, err
	}
	files, err := privateFiles(e.git, f.moved())
	if err != nil {
		return nil, err
	}
	// Each commit leaves its message there, so that file alone says nothing.
	files = slices.DeleteFunc(files, func(name string) bool { return name == commitMessageName })
	if len(files) > 0 {
		private = append(private, "its git directory has "+printable(files[0])+", which git does not know")
	}
	return append(holds, private...), nil
}

// keptCommits lists the commits of the entry that the base does not hold now. The base can lose a
// commit that it held at the removal, when someone undoes a merge.
func (e *Env) keptCommits(f setAsideFolder) ([]string, error) {
	pins, err := e.pinned(f)
	if err != nil {
		return nil, err
	}
	var held []string
	for _, commit := range []string{f.record.Head, f.record.BranchTip} {
		if commit != "" {
			held = append(held, commit)
		}
	}
	dropped, err := e.unlimitedReads().NotIn(e.Repo.Primary, held, "refs/heads/"+e.Cfg.Workspace.Base)
	commits := append(pins, dropped...)
	slices.Sort(commits)
	return slices.Compact(commits), err
}

// copiesMainLacks lists the copied files whose text the main checkout does not have now.
func (e *Env) copiesMainLacks(wt string) ([]string, error) {
	var lacking []string
	sources := readHashes(e.git, wt, copySourcesName)
	for rel := range readCopiedVia(e.git, wt) {
		file := filepath.Join(wt, filepath.FromSlash(rel))
		if there, err := present(file); err != nil {
			return nil, err
		} else if !there {
			continue
		}
		if same, err := sources.unchanged(e.inPrimary(rel), rel); same && err == nil {
			continue
		}
		info, err := os.Lstat(file)
		if err != nil {
			return nil, err
		}
		same, err := sameAsPrimary(file, e.inPrimary(rel), info.Mode().Type())
		if err != nil {
			return nil, err
		}
		if !same {
			lacking = append(lacking, rel)
		}
	}
	slices.Sort(lacking)
	return lacking, nil
}

// repositoriesIn lists the folders below dir that hold a git repository, also in folders that git
// ignores, where no git command looks.
func repositoriesIn(dir string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == filepath.Join(dir, ".git") {
			return nil
		}
		if d.Name() == ".git" || p != dir && d.IsDir() && looksLikeGitDir(p) {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			found = append(found, rel)
			return skipContents(d)
		}
		return nil
	})
	return found, err
}

// deleteEntry also continues a deletion that stopped. Each step is safe to run again.
func (e *Env) deleteEntry(f setAsideFolder) error {
	if f.holdsWorktree() || f.holdsFolder() {
		if err := os.RemoveAll(f.moved()); err != nil {
			return fmt.Errorf("delete %s: %w", f.moved(), err)
		}
	}
	if f.holdsWorktree() {
		if err := e.clearDeletedWorktree(f); err != nil {
			return err
		}
	}
	if err := e.dropAllPins(f); err != nil {
		return err
	}
	return dropEntry(f.entry)
}

func (e *Env) clearDeletedWorktree(f setAsideFolder) error {
	return e.underAdminLock(func() error {
		w, found, err := e.registered(f)
		if err != nil || !found {
			return err
		}
		if there, err := present(w.Path); err != nil || there {
			return errors.Join(err, fmt.Errorf("git has %s at %s, so its private git data stays", f.id(), w.Path))
		}
		if w.Locked {
			if _, err := gitx.Run(e.Repo.Primary, "worktree", "unlock", w.Path); err != nil {
				return err
			}
		}
		_, err = gitx.Run(e.Repo.Primary, "worktree", "remove", w.Path)
		return err
	})
}

// registered finds the worktree of f also after a deletion stopped between the unlock and the removal.
func (e *Env) registered(f setAsideFolder) (gitx.Worktree, bool, error) {
	w, found, err := e.lockedFor(f)
	if err != nil || found {
		return w, found, err
	}
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return gitx.Worktree{}, false, err
	}
	place := string(filepath.Separator) + filepath.Join(setAsideDirName, f.id(), setAsideWorktreeName, filepath.Base(f.record.Worktree))
	for _, w := range list {
		if strings.HasSuffix(w.Path, place) {
			return w, true, nil
		}
	}
	return gitx.Worktree{}, false, nil
}

func (e *Env) dropAllPins(f setAsideFolder) error {
	pins, err := e.pinned(f)
	if err != nil {
		return err
	}
	if err := e.dropPins(f, pins); err != nil {
		return err
	}
	if retired, err := e.isRetired(f); err != nil || !retired {
		return err
	}
	return gitx.UpdateRefs(e.Repo.Primary, []string{"delete " + f.tipRef() + " " + f.record.BranchTip}, nil)
}
