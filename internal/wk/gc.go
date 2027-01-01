package wk

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/procs"
)

// TrialMarkerName is the file the land-worktrees trial.sh leaves in a trial worktree's private
// git directory (lib.sh trial_marker). The trial belongs to that skill, so gc leaves it alone.
const TrialMarkerName = "land-worktrees-trial"

// GateTrialMarkerName marks the landing worker's trial workspace at gates.trial_dir (PD-9 as
// amended 2026-10-16: /land-worktrees force-removes its own trial marker, so wk has its own).
// The worker reuses the trial for every batch, so gc leaves it alone.
const GateTrialMarkerName = "wk-trial"

type Verdict string

const (
	Removable      Verdict = "removable"
	Kept           Verdict = "kept"
	KeptForLanding Verdict = "kept, run /land-worktrees"
	Skipped        Verdict = "skip"
	Prunable       Verdict = "prunable"
)

type Judgment struct {
	Worktree     gitx.Worktree
	Verdict      Verdict
	Reasons      []string
	DeleteBranch bool
	Dirty        int
	Activity     time.Time
	// held lists the changed paths when every one is an untracked file the base commit holds
	// byte for byte, and base is that commit. Such a worktree is not kept for its changes:
	// removeOne checks the files again and deletes them, so `git worktree remove` can run
	// without --force.
	held          []heldFile
	base          string
	foldersToMove []string
	unread        error
}

type heldFile struct {
	path string
	blob string
}

type survey struct {
	base          string
	procs         []procs.Proc
	now           time.Time
	quiet         time.Duration
	stoppedQuiet  time.Duration
	unmarkedQuiet time.Duration
	primary       string
	template      string
}

func (e *Env) takeSurvey() (survey, error) {
	base, err := e.git.Commit(e.Repo.Primary, "refs/heads/"+e.Cfg.Workspace.Base)
	if err != nil {
		return survey{}, fmt.Errorf("base %q: %w", e.Cfg.Workspace.Base, err)
	}
	list, err := procs.Snapshot()
	if err != nil {
		return survey{}, err
	}
	return survey{
		base:          base,
		procs:         list,
		now:           e.clock(),
		quiet:         time.Duration(e.Cfg.GC.QuietMinutes) * time.Minute,
		stoppedQuiet:  time.Duration(e.Cfg.GC.StoppedQuietMinutes) * time.Minute,
		unmarkedQuiet: time.Duration(e.Cfg.GC.UnmarkedAgentQuietHours) * time.Hour,
		primary:       physical(e.Repo.Primary),
		template:      physical(e.TemplateDir()),
	}, nil
}

func (e *Env) GC(out io.Writer) error {
	e = e.limitingGitReads()
	judgments, err := e.judgeAll()
	if err != nil {
		return err
	}
	removable := 0
	for _, j := range judgments {
		if j.Verdict == Removable {
			removable++
		}
		e.printJudgment(out, j.Verdict, j)
	}
	_, _ = fmt.Fprintf(out, "%d of %d removable; dry run, nothing removed (wk gc --apply removes them)\n", removable, len(judgments))
	if err := e.listSetAside(out); err != nil {
		return fmt.Errorf("set-aside folders: %w", err)
	}
	return e.gcBranches(out)
}

func (e *Env) judgeAll() ([]Judgment, error) {
	s, err := e.takeSurvey()
	if err != nil {
		return nil, err
	}
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return nil, err
	}
	var judgments []Judgment
	for _, w := range list {
		if w.Bare || physical(w.Path) == s.primary {
			continue
		}
		judgments = append(judgments, e.judge(s, w))
	}
	return judgments, nil
}

func (e *Env) judge(s survey, w gitx.Worktree) Judgment {
	item := e.limitingGitReads()
	j := item.judgeFromReads(s, w)
	if err := item.git.Expired(); err != nil {
		return Judgment{Worktree: w, Verdict: Kept, Reasons: []string{unknownState(err)}, unread: err}
	}
	return j
}

func (e *Env) judgeFromReads(s survey, w gitx.Worktree) Judgment {
	j := Judgment{Worktree: w}
	absorbed, ancestor := e.git.IsAbsorbed(e.Repo.Primary, w.Head, s.base)
	holdsOnlyCopy := w.Branch == "" && !ancestor && !e.git.IsReferenced(e.Repo.Primary, w.Head)
	if w.Prunable && holdsOnlyCopy {
		j.Verdict = Kept
		j.Reasons = []string{"its directory is gone, and only its entry holds commit " + shortHash(w.Head) + "; git branch <name> " + shortHash(w.Head) + " saves it, and then the entry can go"}
		return j
	}
	if w.Prunable {
		j.Verdict = Prunable
		j.Reasons = []string{"its directory is gone; its entry can be cleared"}
		return j
	}
	if skip := e.skipReason(s, w); skip != "" {
		j.Verdict = Skipped
		j.Reasons = []string{skip}
		return j
	}
	if w.Branch != "" && w.Branch == e.Cfg.Workspace.Base {
		j.Verdict = Kept
		j.Reasons = []string{"it has " + w.Branch + " checked out"}
		return j
	}

	var reasons []string
	keep := func(format string, args ...any) { reasons = append(reasons, fmt.Sprintf(format, args...)) }
	if w.Locked {
		keep("it is locked (%s)", lockText(w.LockReason))
	}
	dir := physical(w.Path)
	if live := procs.In(s.procs, dir); len(live) > 0 {
		keep("a process is working in it: %s", procList(live))
	}
	dirty, dirtyErr := uncommittedPaths(e.git, w.Path)
	j.Dirty = len(dirty)
	if dirtyErr == nil {
		j.held, j.base = heldByBase(e.git, w.Path, s.base, dirty), s.base
	}
	work := len(dirty) - len(j.held)
	quiet, stopped, why := s.quietFor(e.git, w.Path)
	if last, err := lastActivity(e.git, w.Path, dirty); err != nil {
		keep("its last activity cannot be read: %v", err)
	} else if age := s.now.Sub(last); age < quiet {
		j.Activity = last
		keep("it changed %d minutes ago and %s", int(age.Minutes()), why)
	} else {
		j.Activity = last
	}
	keptOnBranch := stopped && w.Branch != ""
	switch {
	case w.Branch == "" && (holdsOnlyCopy || !absorbed):
		keep("its detached HEAD has commits %s does not hold", e.Cfg.Workspace.Base)
	case !absorbed && !keptOnBranch:
		keep("branch %s has commits %s does not hold", w.Branch, e.Cfg.Workspace.Base)
	}
	switch {
	case dirtyErr != nil:
		keep("git could not list its changes: %v", dirtyErr)
	case work > 0:
		keep("%s", count(work, "changed path", "changed paths"))
	}
	if private, err := privateState(e.git, w.Path); err != nil {
		keep("its own git data could not be checked: %s", printable(err.Error()))
	} else {
		reasons = append(reasons, private...)
	}
	if err := refuseSubmoduleFiles(e.git, w.Path); err != nil {
		keep("%v", err)
	}
	if ignored, err := e.ignoredContent(w.Path); err != nil {
		keep("its ignored files could not be checked: %s", printable(err.Error()))
	} else if len(ignored.holds) > 0 {
		keep("%s", ignoredReason(ignored.holds))
	} else {
		j.foldersToMove = ignored.foldersToMove
	}

	switch {
	case len(reasons) == 0 && keptOnBranch && !absorbed:
		j.Verdict = Removable
		j.Reasons = append([]string{stoppedReason(e.Cfg.Workspace.Base, w.Branch)}, heldReason(j.held)...)
	case len(reasons) == 0:
		j.Verdict = Removable
		j.DeleteBranch = ancestor && w.Branch != ""
		j.Reasons = append([]string{removableReason(e.Cfg.Workspace.Base, w.Branch, ancestor)}, heldReason(j.held)...)
	case absorbed && (dirtyErr != nil || work > 0):
		j.Verdict = KeptForLanding
		j.Reasons = reasons
	default:
		j.Verdict = Kept
		j.Reasons = reasons
	}
	return j
}

// uncommittedPaths adds what DirtyPaths does not show: a staged path such as the pointer of a
// submodule set to ignore = all, which git worktree remove refuses, and an edit that an index flag
// hides, which git worktree remove deletes.
func uncommittedPaths(git *gitx.Reader, wt string) ([]string, error) {
	dirty, err := git.DirtyPaths(wt)
	if err != nil {
		return nil, err
	}
	staged, err := git.Staged(wt)
	if err != nil {
		return nil, err
	}
	hidden, err := git.HiddenEdits(wt)
	if err != nil {
		return nil, err
	}
	all := slices.Concat(dirty, staged, hidden)
	slices.Sort(all)
	return slices.Compact(all), nil
}

// heldByBase is the held list for judge: every changed path, when git status sees nothing but
// untracked files and HeldBlob finds each one byte-equal to base's blob, and nil otherwise. A
// staged change is work even when the working tree matches HEAD, as after `git rm --cached` or
// a staged edit undone on disk, so any one keeps the whole worktree. A worktree with one path
// that is not held keeps all its paths, so gc never deletes part of its work. A .gitignore is
// never held: deleting it can make the files it hides untracked, and git then refuses the
// removal after gc deleted files. The name is matched in any case, because on a
// case-insensitive volume (APFS by default) git reads sub/.GITIGNORE as sub/.gitignore.
func heldByBase(git *gitx.Reader, wt, base string, dirty []string) []heldFile {
	if len(dirty) == 0 {
		return nil
	}
	if only, err := git.OnlyUntracked(wt); err != nil || !only {
		return nil
	}
	untracked, err := git.Untracked(wt)
	if err != nil {
		return nil
	}
	isUntracked := make(map[string]bool, len(untracked))
	for _, p := range untracked {
		isUntracked[p] = true
	}
	held := make([]heldFile, 0, len(dirty))
	for _, rel := range dirty {
		if !isUntracked[rel] || strings.EqualFold(path.Base(rel), ".gitignore") {
			return nil
		}
		blob, err := git.HeldBlob(wt, base, rel)
		if err != nil || blob == "" {
			return nil
		}
		held = append(held, heldFile{path: rel, blob: blob})
	}
	return held
}

func heldReason(held []heldFile) []string {
	if len(held) == 0 {
		return nil
	}
	return []string{count(len(held), "untracked file the base already holds is", "untracked files the base already holds are") + " deleted with it"}
}

func (e *Env) skipReason(s survey, w gitx.Worktree) string {
	if physical(w.Path) == s.template {
		return "the wk template"
	}
	gd, err := e.git.GitDir(w.Path)
	if err != nil {
		return ""
	}
	if exists(filepath.Join(gd, MarkerName)) {
		return "a wk template"
	}
	if exists(filepath.Join(gd, PoolMarkerName)) {
		return "a wk pool slot; wk pool fill manages it"
	}
	if exists(filepath.Join(gd, TrialMarkerName)) {
		return "a land-worktrees trial; that skill removes it"
	}
	if exists(filepath.Join(gd, GateTrialMarkerName)) {
		return "the wk gate trial; the landing worker reuses it"
	}
	return ""
}

// quietFor is the quiet window a worktree needs, whether it is a stopped subagent's, and the
// reason a kept line gives. A running subagent leaves no process in its worktree between tool
// calls, so one without a stop marker gets the long window.
func (s survey) quietFor(git *gitx.Reader, path string) (time.Duration, bool, string) {
	if !isAgentWorktree(path) {
		return s.quiet, false, "a session may still be in it"
	}
	if gd, err := privateGitDirVia(git, path); err == nil && exists(filepath.Join(gd, StoppedMarkerName)) {
		return s.stoppedQuiet, true, fmt.Sprintf("a stopped subagent's worktree waits %d minutes", int(s.stoppedQuiet.Minutes()))
	}
	return max(s.quiet, s.unmarkedQuiet), false, fmt.Sprintf("a subagent worktree with no stop marker waits %d hours", int(s.unmarkedQuiet.Hours()))
}

func stoppedReason(base, branch string) string {
	return "stopped subagent, clean and idle; branch " + branch + " is kept, with commits " + base + " does not hold"
}

func removableReason(base, branch string, ancestor bool) string {
	how := "an ancestor of " + base
	if !ancestor {
		how = "absorbed by " + base + " by content only"
	}
	switch {
	case branch == "":
		return "detached HEAD is " + how + "; clean and idle"
	case ancestor:
		return "branch " + branch + " is " + how + "; clean and idle; the branch is deleted with it"
	default:
		return "branch " + branch + " is " + how + "; clean and idle; the branch is kept (BD-11)"
	}
}

var reflogTime = regexp.MustCompile(`@\{([0-9]+)\}`)

// lastActivity is BD-10: the newest of the HEAD reflog entry, the worktree's private HEAD and
// index, its top directory, and every changed path. An empty reflog never means "old": a
// worktree made a minute ago by some tools has none, and lib.sh read one such as 56 years idle.
func lastActivity(git *gitx.Reader, wt string, dirty []string) (time.Time, error) {
	var newest time.Time
	seen := func(t time.Time) {
		if t.After(newest) {
			newest = t
		}
	}
	if out, err := git.Run(wt, "reflog", "-1", "--date=unix", "--format=%gd", "HEAD"); err == nil {
		if m := reflogTime.FindStringSubmatch(out); m != nil {
			if sec, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				seen(time.Unix(sec, 0))
			}
		}
	}
	gd, err := git.GitDir(wt)
	if err != nil {
		return time.Time{}, err
	}
	for _, p := range []string{filepath.Join(gd, "HEAD"), filepath.Join(gd, "index"), wt} {
		info, err := os.Lstat(p)
		if err != nil && !os.IsNotExist(err) {
			return time.Time{}, err
		}
		if err == nil {
			seen(info.ModTime())
		}
	}
	for _, rel := range dirty {
		if info, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(rel))); err == nil {
			seen(info.ModTime())
		}
	}
	if newest.IsZero() {
		return time.Time{}, errors.New("no reflog entry and no file time")
	}
	return newest, nil
}

// GCApply removes every worktree gc judges removable, then deletes every orphan branch it
// judges removable (applyBranches), judging each again from a fresh survey
// at the moment of removal, because a session may have moved into it since the pass began. It
// takes the template lock only to clear the entry of a worktree whose directory is gone, the one
// step that must not race a `wk new` between `worktree add` and its clones; holding it for the
// whole pass would make every new workspace wait for gc.
func (e *Env) GCApply(out io.Writer) error {
	e = e.limitingGitReads()
	_, _ = fmt.Fprintf(out, "wk gc --apply at %s\n", e.clock().Format(time.RFC3339))

	judgments, err := e.judgeAll()
	if err != nil {
		return err
	}
	var failures []error
	removed := 0
	for _, j := range judgments {
		switch j.Verdict {
		case Removable:
			ok, err := e.removeOne(out, j.Worktree)
			if err != nil {
				failures = append(failures, err)
			}
			if ok {
				removed++
			}
		case Prunable:
			if err := e.clearEntry(j.Worktree); err != nil {
				e.printLine(out, "kept", j.Worktree, err.Error())
				failures = append(failures, err)
				continue
			}
			e.printJudgment(out, "pruned", j)
		default:
			e.printJudgment(out, j.Verdict, j)
			if j.unread != nil {
				failures = append(failures, e.unreadFailure(j))
			}
		}
	}
	_, _ = fmt.Fprintf(out, "%d of %d removed\n", removed, len(judgments))
	if err := e.expireSetAside(out); err != nil {
		failures = append(failures, fmt.Errorf("set-aside folders: %w", err))
	}
	if err := e.applyBranches(out); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// clearEntry clears one entry. `git worktree prune` clears every entry without a directory, also one
// that holds the only reference to a commit.
func (e *Env) clearEntry(w gitx.Worktree) error {
	lock, err := flock.Take(e.lockPath(), true, func() { e.say("waiting for the template lock to prune") })
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return e.underAdminLock(func() error {
		_, err := gitx.Run(e.Repo.Primary, "worktree", "remove", w.Path)
		return err
	})
}

func (e *Env) removeOne(out io.Writer, w gitx.Worktree) (bool, error) {
	lock, err := takeRemovalLockVia(e.limitingGitReads().git, e.Repo.Primary)
	if err != nil {
		e.printLine(out, "kept", w, err.Error())
		return false, err
	}
	defer func() { _ = lock.Release() }()
	j, err := e.rejudge(w)
	if err != nil {
		e.printLine(out, "kept", w, "the re-check failed: "+err.Error())
		return false, err
	}
	if j.Verdict != Removable {
		e.printJudgment(out, j.Verdict, j)
		if j.unread != nil {
			return false, e.unreadFailure(j)
		}
		return false, nil
	}
	moved, err := e.setAsideAll(j.Worktree.Path, j.foldersToMove)
	if err != nil {
		e.printLine(out, "kept", w, err.Error())
		return false, err
	}
	if changed := e.changeSince(j); changed != "" {
		e.printLine(out, "kept", w, changed)
		return false, putBack(moved)
	}
	if ok, err := e.limitingGitReads().deleteHeld(out, j); !ok {
		return false, errors.Join(err, putBack(moved))
	}
	if _, err := gitx.Run(e.Repo.Primary, "worktree", "remove", j.Worktree.Path); err != nil {
		notRestored := putBack(moved)
		reason := "git worktree remove refused: " + err.Error()
		if len(j.held) > 0 {
			reason += "; the " + count(len(j.held), "file deleted before it is", "files deleted before it are") + " still in " + e.Cfg.Workspace.Base
		}
		if notRestored != nil {
			reason += "; " + notRestored.Error()
		}
		e.printLine(out, "kept", w, reason)
		return false, errors.Join(err, notRestored)
	}
	moved, unmarked := markRemovalFinished(moved)
	defer printSetAside(out, moved)
	if unmarked != nil {
		_, _ = fmt.Fprintln(out, unmarked)
	}
	if !j.DeleteBranch {
		e.printJudgment(out, "removed", j)
		return true, nil
	}
	after := e.limitingGitReads()
	ancestor := after.git.IsAncestor(e.Repo.Primary, "refs/heads/"+j.Worktree.Branch, "refs/heads/"+e.Cfg.Workspace.Base)
	if err := after.git.Expired(); err != nil {
		e.printLine(out, "removed", w, "branch "+j.Worktree.Branch+" kept: "+unknownState(err))
		return true, err
	}
	if !ancestor {
		e.printLine(out, "removed", w, "branch "+j.Worktree.Branch+" moved off "+e.Cfg.Workspace.Base+" during the pass, so it is kept")
		return true, nil
	}
	if _, err := gitx.Run(e.Repo.Primary, "branch", "-d", j.Worktree.Branch); err != nil {
		e.printLine(out, "removed", w, "branch "+j.Worktree.Branch+" kept: "+err.Error())
		return true, nil
	}
	e.printLine(out, "removed", w, "branch "+j.Worktree.Branch+" deleted")
	return true, nil
}

func printSetAside(out io.Writer, moved []setAsideFolder) {
	for _, f := range moved {
		_, _ = fmt.Fprintln(out, f.notice())
	}
}

func (e *Env) deleteHeld(out io.Writer, j Judgment) (bool, error) {
	for _, h := range j.held {
		blob, err := e.git.HeldBlob(j.Worktree.Path, j.base, h.path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			e.printLine(out, "kept", j.Worktree, "the second check of "+h.path+" failed: "+err.Error()+"; nothing deleted")
			return false, err
		}
		if blob != h.blob {
			e.printLine(out, "kept", j.Worktree, h.path+" changed after it was judged; nothing deleted")
			return false, nil
		}
	}
	for i, h := range j.held {
		if err := os.Remove(filepath.Join(j.Worktree.Path, filepath.FromSlash(h.path))); err != nil {
			e.printLine(out, "kept", j.Worktree, fmt.Sprintf("deleting %s failed: %v; the %s still in %s", h.path, err, count(i, "file deleted before it is", "files deleted before it are"), e.Cfg.Workspace.Base))
			return false, err
		}
	}
	return true, nil
}

func (e *Env) RemoveDead(out io.Writer, path string) error {
	e = e.limitingGitReads()
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.Repo.Primary, path)
	}
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return err
	}
	var target *gitx.Worktree
	for i := range list {
		if physical(list[i].Path) == physical(path) {
			target = &list[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("%s is not a worktree of this repository", path)
	}
	if physical(target.Path) == physical(e.Repo.Primary) {
		return errors.New("the main checkout is never removed")
	}
	j, err := e.rejudge(*target)
	if err != nil {
		return err
	}
	switch j.Verdict {
	case Removable:
		_, err := e.removeOne(out, j.Worktree)
		return err
	case Prunable:
		if err := e.clearEntry(j.Worktree); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "pruned %s: its directory was gone\n", e.display(path))
		return nil
	default:
		return fmt.Errorf("%s is %s, not dead, so it is kept: %s", e.display(path), j.Verdict, strings.Join(j.Reasons, "; "))
	}
}

// changeSince says what a session did in a worktree after its judgment that git worktree remove
// does not refuse: a commit, a file that git ignores, or a program that started there.
func (e *Env) changeSince(j Judgment) string {
	e = e.limitingGitReads()
	wt := j.Worktree.Path
	head, err := e.git.Commit(wt, "HEAD")
	if err != nil || head != j.Worktree.Head {
		return "its HEAD moved during the removal"
	}
	running, err := procs.Snapshot()
	if err != nil {
		return "its processes could not be checked: " + err.Error()
	}
	if live := procs.In(running, physical(wt)); len(live) > 0 {
		return "a process is working in it: " + procList(live)
	}
	ignored, err := e.ignoredContent(wt)
	switch {
	case err != nil:
		return "its ignored files could not be checked: " + printable(err.Error())
	case len(ignored.holds) > 0:
		return ignoredReason(ignored.holds)
	case len(ignored.foldersToMove) > 0:
		return "it has a new ignored folder " + printable(ignored.foldersToMove[0])
	}
	return ""
}

func (e *Env) rejudge(w gitx.Worktree) (Judgment, error) {
	e = e.limitingGitReads()
	s, err := e.takeSurvey()
	if err != nil {
		return Judgment{}, err
	}
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return Judgment{}, err
	}
	for _, now := range list {
		if physical(now.Path) == physical(w.Path) {
			return e.judge(s, now), nil
		}
	}
	return Judgment{}, fmt.Errorf("%s is no longer a worktree", w.Path)
}

func (e *Env) unreadFailure(j Judgment) error {
	return fmt.Errorf("%s: %w", e.display(j.Worktree.Path), j.unread)
}

func (e *Env) printJudgment(out io.Writer, verdict Verdict, j Judgment) {
	e.printLine(out, verdict, j.Worktree, strings.Join(j.Reasons, "; "))
}

func (e *Env) printLine(out io.Writer, verdict Verdict, w gitx.Worktree, reason string) {
	_, _ = fmt.Fprintf(out, "%-26s %-44s %s\n", verdict, e.display(w.Path), reason)
}

func (e *Env) display(path string) string {
	if rel, err := filepath.Rel(e.Repo.Primary, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

func lockText(reason string) string {
	if reason == "" {
		return "git worktree unlock releases it"
	}
	return reason
}

func procList(list []procs.Proc) string {
	shown := list
	if len(shown) > 3 {
		shown = shown[:3]
	}
	parts := make([]string, len(shown))
	for i, p := range shown {
		parts[i] = p.String()
	}
	text := strings.Join(parts, ", ")
	if more := len(list) - len(shown); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

func count(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
