package wk

import (
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

type BranchJudgment struct {
	Branch  string
	Verdict Verdict
	Reason  string
	unread  error
}

type branchSurvey struct {
	base       string
	checkedOut map[string]bool
	now        time.Time
	quiet      time.Duration
}

func (e *Env) takeBranchSurvey() (branchSurvey, error) {
	list, err := e.git.Worktrees(e.Repo.Primary)
	if err != nil {
		return branchSurvey{}, err
	}
	checkedOut := map[string]bool{}
	for _, w := range list {
		if w.Branch != "" {
			checkedOut[w.Branch] = true
		}
	}
	return branchSurvey{
		base:       e.Cfg.Workspace.Base,
		checkedOut: checkedOut,
		now:        e.clock(),
		quiet:      time.Duration(e.Cfg.GC.QuietMinutes) * time.Minute,
	}, nil
}

func (e *Env) judgeBranches() ([]BranchJudgment, error) {
	e = e.limitingGitReads()
	s, err := e.takeBranchSurvey()
	if err != nil {
		return nil, err
	}
	out, err := e.git.Run(e.Repo.Primary, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	var judgments []BranchJudgment
	for ref := range strings.SplitSeq(out, "\n") {
		b, ok := strings.CutPrefix(ref, "refs/heads/")
		if ok && !s.checkedOut[b] && e.ownsBranch(b) {
			judgments = append(judgments, e.judgeBranch(s, b))
		}
	}
	return judgments, nil
}

func (e *Env) ownsBranch(b string) bool {
	if b == e.Cfg.Workspace.Base || "refs/heads/"+b == e.Cfg.Landing.Ref {
		return false
	}
	if fills(e.Cfg.Hook.Branch, config.NamePlaceholder, b, nil) || fills(e.Cfg.Workspace.Branch, config.RowPlaceholder, b, rowPattern) {
		return true
	}
	for _, p := range e.Cfg.GC.BranchPatterns {
		if ok, _ := path.Match(p, b); ok {
			return true
		}
	}
	return false
}

func fills(template, placeholder, b string, valid *regexp.Regexp) bool {
	prefix, suffix, ok := strings.Cut(template, placeholder)
	if !ok || len(b) <= len(prefix)+len(suffix) || !strings.HasPrefix(b, prefix) || !strings.HasSuffix(b, suffix) {
		return false
	}
	return valid == nil || valid.MatchString(b[len(prefix):len(b)-len(suffix)])
}

// judgeBranch keeps a branch with commits the base does not hold, and one that moved inside
// gc.quiet_minutes: a pool claim writes its branch a moment before the slot's HEAD points at it,
// and in that moment the new branch is an orphan at the base.
func (e *Env) judgeBranch(s branchSurvey, b string) BranchJudgment {
	item := e.limitingGitReads()
	j := item.judgeBranchFromReads(s, b)
	if err := item.git.Expired(); err != nil {
		return BranchJudgment{Branch: b, Verdict: Kept, Reason: unknownState(err), unread: err}
	}
	return j
}

func (e *Env) judgeBranchFromReads(s branchSurvey, b string) BranchJudgment {
	j := BranchJudgment{Branch: b, Verdict: Kept}
	ref := "refs/heads/" + b
	if !e.git.IsAncestor(e.Repo.Primary, ref, "refs/heads/"+s.base) {
		j.Reason = "no worktree has it; " + e.unheld(ref, s.base)
		return j
	}
	if err := e.refuseAlias(b); err != nil {
		j.Reason = err.Error()
		return j
	}
	moved, err := refMoved(e.git, e.Repo.Primary, ref)
	switch {
	case err != nil:
		j.Reason = "its last update cannot be read: " + err.Error()
	case s.now.Sub(moved) < s.quiet:
		j.Reason = fmt.Sprintf("it moved %d minutes ago; a new workspace may be taking it", int(s.now.Sub(moved).Minutes()))
	default:
		j.Verdict = Removable
		j.Reason = "no worktree has it, and it is an ancestor of " + s.base
	}
	return j
}

func (e *Env) unheld(ref, base string) string {
	out, err := e.git.Run(e.Repo.Primary, "rev-list", "--count", "refs/heads/"+base+".."+ref)
	if n, convErr := strconv.Atoi(out); err == nil && convErr == nil {
		return "it has " + count(n, "commit", "commits") + " " + base + " does not hold"
	}
	return "it has commits " + base + " does not hold"
}

func refMoved(git *gitx.Reader, dir, ref string) (time.Time, error) {
	out, err := git.Run(dir, "reflog", "-1", "--date=unix", "--format=%gd", ref)
	if err != nil {
		return time.Time{}, err
	}
	m := reflogTime.FindStringSubmatch(out)
	if m == nil {
		return time.Time{}, errors.New("it has no reflog")
	}
	sec, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, 0), nil
}

func (e *Env) gcBranches(out io.Writer) error {
	judgments, err := e.judgeBranches()
	if err != nil || len(judgments) == 0 {
		return err
	}
	removable := 0
	for _, j := range judgments {
		if j.Verdict == Removable {
			removable++
		}
		printBranch(out, j.Verdict, j.Branch, j.Reason)
	}
	_, _ = fmt.Fprintf(out, "%d of %d orphan branches removable; dry run, nothing deleted\n", removable, len(judgments))
	return nil
}

func (e *Env) applyBranches(out io.Writer) error {
	judgments, err := e.judgeBranches()
	if err != nil || len(judgments) == 0 {
		return err
	}
	deleted := 0
	var failures []error
	for _, j := range judgments {
		if j.Verdict != Removable {
			printBranch(out, j.Verdict, j.Branch, j.Reason)
			if j.unread != nil {
				failures = append(failures, fmt.Errorf("branch %s: %w", j.Branch, j.unread))
			}
			continue
		}
		ok, err := e.deleteBranch(out, j.Branch)
		if err != nil {
			failures = append(failures, err)
		}
		if ok {
			deleted++
		}
	}
	_, _ = fmt.Fprintf(out, "%d of %d orphan branches deleted\n", deleted, len(judgments))
	return errors.Join(failures...)
}

func (e *Env) deleteBranch(out io.Writer, b string) (bool, error) {
	lock, err := e.lockRemovals()
	if err != nil {
		printBranch(out, "kept", b, err.Error())
		return false, err
	}
	defer func() { _ = lock.Release() }()
	s, err := e.limitingGitReads().takeBranchSurvey()
	if err != nil {
		printBranch(out, "kept", b, "the re-check failed: "+err.Error())
		return false, err
	}
	if s.checkedOut[b] {
		printBranch(out, "kept", b, "a worktree has checked it out since the pass began")
		return false, nil
	}
	if j := e.judgeBranch(s, b); j.Verdict != Removable {
		printBranch(out, j.Verdict, b, j.Reason)
		if j.unread != nil {
			return false, fmt.Errorf("branch %s: %w", b, j.unread)
		}
		return false, nil
	}
	f, err := e.setAsideBranch(b)
	if err != nil {
		printBranch(out, "kept", b, err.Error())
		if isRefusal(err) {
			return false, nil
		}
		return false, err
	}
	printBranch(out, "deleted", b, "it was an ancestor of "+s.base+" and no worktree had it; wk gc restore "+f.id()+" brings it back")
	return true, nil
}

func printBranch(out io.Writer, verdict Verdict, b, reason string) {
	_, _ = fmt.Fprintf(out, "%-26s %-44s %s\n", verdict, "branch "+b, reason)
}
