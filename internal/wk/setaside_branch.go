package wk

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zach-short/wk/internal/gitx"
)

// A lock file this old is left from a git that was killed.
const gitLockLife = time.Hour

// retireBranch deletes the branch in one transaction that also keeps its tip under the entry f. Git
// refuses the transaction when the branch moved. A checkout does not take the lock of the branch, so
// the worktrees are read while git holds it and again after it, and a branch that a checkout took in
// between comes back. The commits that only its log names stay pinned.
func (e *Env) retireBranch(f setAsideFolder, branch string) (setAsideFolder, error) {
	if err := e.refuseAlias(branch); err != nil {
		return f, err
	}
	ref := "refs/heads/" + branch
	tip, err := e.reads().Commit(e.Repo.Primary, ref)
	if err != nil {
		return f, err
	}
	if !e.reads().IsAncestor(e.Repo.Primary, tip, "refs/heads/"+e.Cfg.Workspace.Base) {
		return f, refuse("it moved off %s during the pass", e.Cfg.Workspace.Base)
	}
	retired := f
	retired.record.Branch, retired.record.BranchTip = branch, tip
	err = gitx.UpdateRefs(e.Repo.Primary, []string{"delete " + ref + " " + tip, "create " + retired.tipRef() + " " + tip}, func() error {
		if err := e.refuseBranchUse(branch); err != nil {
			return err
		}
		return e.recordBranch(&retired)
	})
	if err != nil {
		return f, errors.Join(err, writeSetAsideRecord(f))
	}
	if err := e.refuseBranchUse(branch); err != nil {
		if back := e.restoreBranch(retired); back != nil {
			return retired, fmt.Errorf("%w; the branch could not be made again, and its tip is at %s: %w", err, retired.tipRef(), back)
		}
		return f, errors.Join(err, writeSetAsideRecord(f))
	}
	e.dropBranchSettings(branch, retired.record.Settings)
	return retired, nil
}

func (e *Env) recordBranch(f *setAsideFolder) error {
	branch := f.record.Branch
	log, err := e.unlimitedReads().LogCommits(e.Repo.Primary, "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("its log could not be read: %w", err)
	}
	if err := e.pin(*f, log); err != nil {
		return err
	}
	switch text, err := os.ReadFile(e.branchLogPath(branch)); {
	case err == nil:
		if err := os.WriteFile(filepath.Join(f.entry, setAsideBranchLog), text, 0o644); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if f.record.Settings, err = e.branchSettings(branch); err != nil {
		return err
	}
	for _, s := range f.record.Settings {
		if !utf8.ValidString(s.Name + s.Value) {
			return refuse("its setting %s is not UTF-8, which the record of an entry cannot hold", printable(s.Name))
		}
	}
	return writeSetAsideRecord(*f)
}

// branchLogPath names no file in a repository with the reftable format, where the pins alone hold
// what the log named.
func (e *Env) branchLogPath(branch string) string {
	return filepath.Join(e.Repo.CommonDir, "logs", "refs", "heads", filepath.FromSlash(branch))
}

func (e *Env) branchSettings(branch string) ([]gitSetting, error) {
	out, err := e.reads().Run(e.Repo.Primary, "config", "--local", "--null", "--list")
	if err != nil {
		return nil, err
	}
	var settings []gitSetting
	for _, item := range strings.Split(out, "\x00") {
		name, value, hasValue := strings.Cut(item, "\n")
		if !hasValue {
			value = "true" // git reads a name without a value as this
		}
		if key, ok := strings.CutPrefix(name, "branch."+branch+"."); ok && !strings.Contains(key, ".") {
			settings = append(settings, gitSetting{Name: name, Value: value})
		}
	}
	return settings, nil
}

func (e *Env) dropBranchSettings(branch string, settings []gitSetting) {
	if len(settings) == 0 {
		return
	}
	err := e.underAdminLock(func() error {
		_, err := gitx.Run(e.Repo.Primary, "config", "--local", "--remove-section", "branch."+branch)
		return err
	})
	if err != nil {
		e.say("the settings of branch %s stay in the git config: %v", branch, err)
	}
}

// restoreBranch makes the retired branch of f again with its exact tip, log and settings. It refuses
// when the name has another commit now.
func (e *Env) restoreBranch(f setAsideFolder) error {
	branch, tip := f.record.Branch, f.record.BranchTip
	if tip == "" {
		return nil
	}
	if retired, err := e.isRetired(f); err != nil || !retired {
		return err
	}
	ref := "refs/heads/" + branch
	if now, err := e.reads().Commit(e.Repo.Primary, ref); err == nil {
		if now != tip {
			return refuse("branch %s has commit %s now, and it had %s; git branch <name> %s makes it under another name", branch, shortHash(now), shortHash(tip), shortHash(tip))
		}
		if err := e.putBranchSettingsBack(f); err != nil {
			return err
		}
		return gitx.UpdateRefs(e.Repo.Primary, []string{"delete " + f.tipRef() + " " + tip}, nil)
	}
	// The transaction is last: until it is done, a restore that stopped starts again from here.
	if err := e.putBranchLogBack(f); err != nil {
		return err
	}
	if err := e.putBranchSettingsBack(f); err != nil {
		return err
	}
	return gitx.UpdateRefs(e.Repo.Primary, []string{"create " + ref + " " + tip, "delete " + f.tipRef() + " " + tip}, nil)
}

func (e *Env) putBranchLogBack(f setAsideFolder) error {
	text, err := os.ReadFile(filepath.Join(f.entry, setAsideBranchLog))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	path := e.branchLogPath(f.record.Branch)
	if there, err := present(path); err != nil || there {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	whole := filepath.Join(e.Repo.CommonDir, "wk-branch-log.tmp")
	if err := os.WriteFile(whole, text, 0o644); err != nil {
		return err
	}
	return os.Rename(whole, path)
}

// putBranchSettingsBack leaves a setting that the branch has now with a value of its own.
func (e *Env) putBranchSettingsBack(f setAsideFolder) error {
	now, err := e.branchSettings(f.record.Branch)
	if err != nil {
		return err
	}
	for _, s := range f.record.Settings {
		if slices.Contains(now, s) {
			continue
		}
		isNew := func(other gitSetting) bool { return other.Name == s.Name && !slices.Contains(f.record.Settings, other) }
		if slices.ContainsFunc(now, isNew) {
			e.say("%s has a new value; it had %s", s.Name, printable(s.Value))
			continue
		}
		err := e.underAdminLock(func() error {
			_, err := gitx.Run(e.Repo.Primary, "config", "--local", "--add", s.Name, s.Value)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) refuseBranchUse(branch string) error {
	holder, err := e.branchHolder(branch, "")
	if err == nil && holder == "" {
		holder, err = e.runningCheckout()
	}
	if err != nil {
		return fmt.Errorf("the worktrees could not be checked for it: %w", err)
	}
	if holder != "" {
		return refuse("%s", holder)
	}
	return nil
}

// branchHolder says which worktree has the branch checked out, or has it in a rebase or a bisect,
// where HEAD is detached. It reads the files of each worktree as well as git's list, because git
// fails to list a worktree that is half made. It leaves out the worktree with the git directory except.
func (e *Env) branchHolder(branch, except string) (string, error) {
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return "", err
	}
	for _, w := range list {
		if w.Branch == branch {
			return "a worktree has checked it out: " + e.display(w.Path), nil
		}
	}
	dirs, err := e.gitDirs()
	if err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	for _, dir := range dirs {
		if physical(dir) == physical(except) {
			continue
		}
		for file, text := range map[string]string{
			"HEAD": "ref: " + ref, "rebase-merge/head-name": ref, "rebase-apply/head-name": ref, "rebase-merge/update-refs": ref, "BISECT_START": branch,
		} {
			named, err := hasLine(filepath.Join(dir, filepath.FromSlash(file)), text)
			if err != nil {
				return "", err
			}
			if named {
				return "a worktree uses it: " + filepath.Join(dir, file), nil
			}
		}
	}
	return "", nil
}

func (e *Env) gitDirs() ([]string, error) {
	dirs := []string{e.Repo.CommonDir}
	entries, err := os.ReadDir(filepath.Join(e.Repo.CommonDir, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, d := range entries {
		dirs = append(dirs, filepath.Join(e.Repo.CommonDir, "worktrees", d.Name()))
	}
	return dirs, nil
}

func hasLine(file, text string) (bool, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(bytes.Split(content, []byte("\n")), func(line []byte) bool { return strings.TrimSpace(string(line)) == text }), nil
}

// runningCheckout finds a git that may be about to write HEAD. A checkout reads its branch first,
// then holds the lock of the index while it writes the files, and writes HEAD last.
func (e *Env) runningCheckout() (string, error) {
	dirs, err := e.gitDirs()
	if err != nil {
		return "", err
	}
	for _, dir := range dirs {
		for _, name := range []string{"index.lock", "HEAD.lock"} {
			info, err := os.Lstat(filepath.Join(dir, name))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			if time.Since(info.ModTime()) < gitLockLife {
				return "a git command that may check it out is running: " + filepath.Join(dir, name), nil
			}
		}
	}
	return "", nil
}

// healBranches makes a retired branch again when a checkout that read it before the transaction
// wrote its HEAD after it. An index that differs from the old tip is a new branch of that name.
func (e *Env) healBranches() error {
	list, err := e.reads().Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	unborn := map[string]gitx.Worktree{}
	for _, w := range list {
		if w.Branch != "" && strings.Trim(w.Head, "0") == "" {
			unborn[w.Branch] = w
		}
	}
	if len(unborn) == 0 {
		return nil
	}
	return e.eachSetAside(func(_ string, f setAsideFolder, unreadable error) error {
		w, ok := unborn[f.record.Branch]
		if unreadable != nil || !ok || f.record.BranchTip == "" {
			return nil
		}
		if _, err := e.reads().Run(w.Path, "diff-index", "--cached", "--quiet", f.record.BranchTip); err != nil {
			e.say("%s is on branch %s, which has no commit; the branch of that name that wk set aside had %s", e.display(w.Path), f.record.Branch, shortHash(f.record.BranchTip))
			return nil
		}
		if err := e.restoreBranch(f); err != nil {
			return err
		}
		if err := e.forgetBranch(f); err != nil {
			return err
		}
		e.say("branch %s is back at %s, because %s checked it out during its removal", f.record.Branch, shortHash(f.record.BranchTip), e.display(w.Path))
		return nil
	})
}

// forgetBranch ends the part of the entry f that describes a branch, once the branch is back.
func (e *Env) forgetBranch(f setAsideFolder) error {
	if f.holdsWorktree() {
		f.record.BranchTip, f.record.Settings = "", nil
		return writeSetAsideRecord(f)
	}
	if err := e.dropPinsNamedBy(f, ""); err != nil {
		return err
	}
	return dropEntry(f.entry)
}

func (e *Env) isRetired(f setAsideFolder) (bool, error) {
	if f.record.BranchTip == "" {
		return false, nil
	}
	tip, err := e.reads().Run(e.Repo.Primary, "for-each-ref", "--format=%(objectname)", f.tipRef())
	return err == nil && strings.TrimSpace(tip) == f.record.BranchTip, err
}

// setAsideBranch retires a branch that no worktree has, in an entry of its own.
func (e *Env) setAsideBranch(branch string) (setAsideFolder, error) {
	tip, err := e.reads().Commit(e.Repo.Primary, "refs/heads/"+branch)
	if err != nil {
		return setAsideFolder{}, err
	}
	f, err := e.newEntry(setAsideRecord{Branch: branch, BranchTip: tip})
	if err != nil {
		return setAsideFolder{}, err
	}
	retired, err := e.retireBranch(f, branch)
	if err != nil {
		isRetired, unread := e.isRetired(retired)
		if unread == nil && !isRetired {
			unread = e.forgetBranch(f)
		}
		return setAsideFolder{}, errors.Join(err, unread)
	}
	retired.record.RemovalFinished = true
	return retired, writeSetAsideRecord(retired)
}
