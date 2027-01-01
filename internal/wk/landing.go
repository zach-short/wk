package wk

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/landing"
)

func (e *Env) queue() changeset.Queue {
	return changeset.Queue{Path: filepath.Join(e.State, "queue.jsonl")}
}

func (e *Env) LandingLogPath() string { return filepath.Join(e.State, "landing.log") }

func (e *Env) LandLoop(out io.Writer) error {
	if !e.Cfg.Landing.Enabled {
		return fmt.Errorf("landing.enabled is false in %s; the worker moves nothing", e.configPath())
	}
	lock, ok, err := flock.TryTake(filepath.Join(e.State, "landing.lock"), true)
	if err != nil {
		return err
	}
	if !ok {
		e.say("another worker holds landing.lock; leaving the queue to it")
		return nil
	}
	defer func() { _ = lock.Release() }()
	for {
		more, err := e.landPass(out)
		if err != nil || !more {
			return err
		}
	}
}

func (e *Env) landPass(out io.Writer) (more bool, err error) {
	tip, err := e.ensureLanding()
	if err != nil {
		return false, err
	}
	records, err := e.queue().Load()
	if err != nil {
		return false, err
	}
	if e.gatesOn() {
		err = e.gatePass(records, tip, out)
	} else {
		err = e.landAll(records, tip, out)
	}
	if err != nil {
		return false, err
	}
	if records, err = e.queue().Load(); err != nil {
		return false, err
	}
	for _, r := range records {
		if pending(r) {
			return true, nil
		}
	}
	return false, nil
}

func (e *Env) landAll(records []changeset.Record, tip string, out io.Writer) (err error) {
	for _, r := range records {
		if !pending(r) {
			continue
		}
		if tip, err = e.landOne(r, tip, out); err != nil {
			return err
		}
	}
	return nil
}

func pending(r changeset.Record) bool {
	return r.State == changeset.Submitted || r.State == changeset.Landing || r.State == changeset.Gated
}

// landOne predicts r onto tip and lands it, and returns the new tip. A review is demanded
// first, so an empty submit is refused like any other (audit 1, N5). A tree already on the tip
// (a landing record whose swap went through before a crash, or a submit that changed nothing)
// is landed without a commit, so no duplicate commit is written (F18); a conflict is refused
// with its paths (option P); otherwise the predicted tree is journalled as a landing line and
// then committed by the compare-and-swap. A refused swap ends the pass with the error, and the
// next pass predicts again from the submitted tree, never from the journalled prediction,
// which is right only against the tip it was made on (audit 1, F1).
func (e *Env) landOne(r changeset.Record, tip string, out io.Writer) (string, error) {
	tipTree, err := gitx.Run(e.Repo.Primary, "rev-parse", tip+"^{tree}")
	if err != nil {
		return "", err
	}
	if e.Cfg.Landing.RequireReview && r.Review == "" {
		return tip, e.refuse(r, nil, "no review; landing.require_review is true, submit again with --review", out)
	}
	if e.reached(r, tip) {
		return tip, e.markLanded(r, r.Commit, out)
	}
	if r.Tree == tipTree || r.Predicted == tipTree {
		return tip, e.markLanded(r, tip, out)
	}
	result, conflicts, err := landing.Predict(e.Repo.Primary, r.Base, tip, r.Tree)
	if err != nil {
		return "", err
	}
	if len(conflicts) > 0 {
		return tip, e.refuse(r, conflicts, "conflicts with the landing tip "+tip+"; run wk sync, fix the markers and submit again", out)
	}
	earlier, err := e.earlierLanded(r)
	if err != nil {
		return "", err
	}
	unsynced, err := e.unsyncedPaths(r, earlier, tip, result)
	if err != nil {
		return "", err
	}
	if len(unsynced) > 0 {
		return tip, e.refuse(r, unsynced, unsyncedReason, out)
	}
	if result == tipTree {
		return tip, e.markLanded(r, tip, out)
	}
	return e.landTree(r, tip, result, out)
}

// landTree journals the commit before the landing ref moves, so a worker that starts after a stop
// knows a finished move by the commit, also when main has moved on since.
func (e *Env) landTree(r changeset.Record, tip, result string, out io.Writer) (string, error) {
	commit, err := landing.Commit(e.Repo.Primary, tip, result, r.Message)
	if err != nil {
		return "", err
	}
	r.State, r.Predicted, r.Commit, r.At = changeset.Landing, result, commit, e.clock()
	if err := e.queue().Append(r); err != nil {
		return "", err
	}
	if err := landing.Move(e.Repo.Primary, e.Cfg.Landing.Ref, tip, commit); err != nil {
		return "", err
	}
	return commit, e.markLanded(r, commit, out)
}

func (e *Env) reached(r changeset.Record, tip string) bool {
	return r.State == changeset.Landing && r.Commit != "" && gitx.IsAncestor(e.Repo.Primary, r.Commit, tip)
}

const unsyncedReason = "the workspace did not sync after its last changeset landed, so these paths can be an undo of that changeset or only lack it; run wk sync, make the change again and submit"

// unsyncedPaths compares the merge of r from its fork point with the merge from the tree that its
// workspace submitted before. Where they differ, r takes back a part of what it submitted before,
// and the merge from the fork point drops that without a conflict.
func (e *Env) unsyncedPaths(r changeset.Record, earlier, tip, result string) ([]string, error) {
	if earlier == "" || earlier == r.Base {
		return nil, nil
	}
	other, conflicts, err := landing.Predict(e.Repo.Primary, earlier, tip, r.Tree)
	if err != nil || len(conflicts) > 0 || other == result {
		return conflicts, err
	}
	names, err := gitx.Run(e.Repo.Primary, "diff-tree", "-r", "-z", "--name-only", "--no-renames", other, result)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(names, "\x00"), "\x00"), nil
}

func (e *Env) earlierLanded(r changeset.Record) (tree string, err error) {
	records, err := e.queue().Load()
	if err != nil {
		return "", err
	}
	for _, other := range records {
		if other.ID == r.ID {
			break
		}
		if other.State == changeset.Landed && other.Workspace == r.Workspace && other.Base == r.Base {
			tree = other.Tree
		}
	}
	return tree, nil
}

func (e *Env) refuse(r changeset.Record, paths []string, reason string, out io.Writer) error {
	r.State, r.Paths, r.Reason, r.At = changeset.Refused, paths, reason, e.clock()
	_, _ = fmt.Fprintf(out, "refused %s: %s\n", r.ID, reason)
	return e.queue().Append(r)
}

func (e *Env) markLanded(r changeset.Record, commit string, out io.Writer) error {
	r.State, r.Commit, r.At = changeset.Landed, commit, e.clock()
	if err := e.queue().Append(r); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "landed %s as %s\n", r.ID, commit)
	e.releaseLanded(r.Workspace)
	return nil
}

func (e *Env) releaseLanded(root string) {
	if !exists(root) {
		return
	}
	err := e.changeLeases(root, func(f *leaseFile) error {
		f.Release(root)
		return nil
	})
	if err != nil {
		e.say("leases of %s not released: %v", root, err)
	}
}

func (e *Env) ensureLanding() (string, error) {
	main, err := e.baseCommit()
	if err != nil {
		return "", err
	}
	return landing.Ensure(e.Repo.Primary, e.Cfg.Landing.Ref, main)
}

func (e *Env) baseCommit() (string, error) {
	return gitx.Commit(e.Repo.Primary, "refs/heads/"+e.Cfg.Workspace.Base)
}

func (e *Env) landingTip() (string, error) {
	if tip, err := gitx.Commit(e.Repo.Primary, e.Cfg.Landing.Ref); err == nil {
		return tip, nil
	}
	return e.baseCommit()
}

func (e *Env) Sync(dir string, out io.Writer) error {
	root, err := e.workspaceOnly(dir)
	if err != nil {
		return err
	}
	tip, err := e.landingTip()
	if err != nil {
		return err
	}
	if err := e.foldCommits(root, tip); err != nil {
		return err
	}
	base, err := changeset.Base(root, tip)
	if err != nil {
		return err
	}
	conflicts, err := landing.Sync(root, base, tip)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "synced: %s at %s\n", root, tip)
	for _, p := range conflicts {
		_, _ = fmt.Fprintf(out, "conflict: %s\n", p)
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("%s with markers in the working tree; fix them, then wk submit", count(len(conflicts), "path conflicts", "paths conflict"))
	}
	return nil
}

func (e *Env) foldCommits(root, tip string) error {
	head, branch, err := changeset.Head(root)
	if err != nil || branch == "" || gitx.IsAncestor(root, head, tip) {
		return err
	}
	base, err := changeset.Base(root, tip)
	if err != nil {
		return err
	}
	n, err := gitx.Run(root, "rev-list", "--count", base+".."+head)
	if err != nil {
		return err
	}
	if _, err := gitx.Run(root, "update-ref", "refs/heads/"+branch, base, head); err != nil {
		return err
	}
	e.say("folded %s commits of %s into the working tree; they stay in the branch's reflog at %s", n, branch, head)
	return nil
}

func (e *Env) Land(out io.Writer) error {
	st, err := e.landingState()
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s %s (%s)\n%s %s\n%s", e.Cfg.Landing.Ref, orMissing(st.tip), st.note, e.Cfg.Workspace.Base, st.main, st.remote)
	if !st.ahead {
		return nil
	}
	blockers, err := landing.Blockers(e.Repo.Primary, e.Cfg.Workspace.Base, st.tip)
	if err != nil {
		return err
	}
	for _, p := range blockers {
		_, _ = fmt.Fprintf(out, "blocker: %s\n", p)
	}
	if len(blockers) > 0 {
		_, _ = fmt.Fprintf(out, "%s in %s would be overwritten; their owner commits or stashes them first\n", count(len(blockers), "dirty path", "dirty paths"), e.Repo.Primary)
		return nil
	}
	_, _ = fmt.Fprintf(out, "fast-forward possible: wk land --apply --expect %s\n", st.tip)
	return nil
}

func (e *Env) LandApply(expect string, out io.Writer) error {
	blockers, err := landing.FastForward(e.Repo.Primary, e.Cfg.Workspace.Base, e.Cfg.Landing.Ref, expect)
	for _, p := range blockers {
		_, _ = fmt.Fprintf(out, "blocker: %s\n", p)
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s is at %s\n", e.Cfg.Workspace.Base, expect)
	if !e.Cfg.Landing.Push {
		return nil
	}
	if err := landing.Push(e.Repo.Primary, e.Cfg.Landing.Remote, e.Cfg.Workspace.Base); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "pushed %s to %s\n", e.Cfg.Workspace.Base, e.Cfg.Landing.Remote)
	return nil
}

type landingState struct {
	main, tip, note, remote string
	ahead                   bool
}

func (e *Env) landingState() (landingState, error) {
	main, err := e.baseCommit()
	if err != nil {
		return landingState{}, err
	}
	st := landingState{main: main, remote: e.remoteBehind(main)}
	st.tip, _ = gitx.Commit(e.Repo.Primary, e.Cfg.Landing.Ref)
	repo := e.Repo.Primary
	switch {
	case st.tip == "":
		st.note = "missing; the first worker pass creates it at " + e.Cfg.Workspace.Base
	case st.tip == main:
		st.note = "at " + e.Cfg.Workspace.Base + "; nothing to land"
	case gitx.IsAncestor(repo, main, st.tip):
		n, _ := gitx.Run(repo, "rev-list", "--count", main+".."+st.tip)
		st.note, st.ahead = n+" commits ahead of "+e.Cfg.Workspace.Base, true
	case gitx.IsAncestor(repo, st.tip, main):
		st.note = "behind " + e.Cfg.Workspace.Base + "; the next worker pass moves it there"
	default:
		st.note = fmt.Sprintf("diverged from %s: the worker stops; merge by hand, or reset it with git update-ref %s %s %s", e.Cfg.Workspace.Base, e.Cfg.Landing.Ref, main, st.tip)
	}
	return st, nil
}

func (e *Env) remoteBehind(main string) string {
	remote, branch := e.Cfg.Landing.Remote, e.Cfg.Workspace.Base
	at, err := gitx.Commit(e.Repo.Primary, "refs/remotes/"+remote+"/"+branch)
	if err != nil || at == main || gitx.IsAncestor(e.Repo.Primary, main, at) {
		return ""
	}
	if !gitx.IsAncestor(e.Repo.Primary, at, main) {
		return fmt.Sprintf("%s/%s at %s and %s have different commits, so a push is refused; merge %s/%s into %s by hand, then push\n", remote, branch, shortHash(at), branch, remote, branch, branch)
	}
	return fmt.Sprintf("%s/%s is behind %s at %s, so the push did not go through; wk land --apply --expect %s pushes it\n", remote, branch, branch, shortHash(at), main)
}

func orMissing(hash string) string {
	if hash == "" {
		return "missing"
	}
	return hash
}

func shortHash(h string) string {
	if len(h) > 12 && !strings.ContainsAny(h, " ") {
		return h[:12]
	}
	return h
}
