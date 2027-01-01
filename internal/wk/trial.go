package wk

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gate"
	"github.com/zach-short/wk/internal/gitx"
)

func (e *Env) TrialDir() string { return e.inPrimary(e.Cfg.Gates.TrialDir) }

// withTrial puts tree in the trial and runs gate over it, holding ~/.wk/<repo>/trial.lock from
// the read to the last gate: next build type-checks the working tree, so nothing may gate a
// trial mid-read (DESIGN.md section 6). The trial is made once and reused; the next batch's read
// replaces whatever a red one left, so nothing is cleaned up after a gate.
func (e *Env) withTrial(tree string, gate func(dir string) error) error {
	lock, err := flock.Take(filepath.Join(e.State, "trial.lock"), true, func() { e.say("waiting for trial.lock") })
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	dir, err := e.ensureTrial()
	if err != nil {
		return err
	}
	if err := readTree(dir, tree); err != nil {
		return err
	}
	return gate(dir)
}

func readTree(dir, tree string) error {
	_, err := gitx.Run(dir, "read-tree", "-u", "--reset", tree)
	return err
}

func (e *Env) ensureTrial() (string, error) {
	dir := e.TrialDir()
	if _, err := os.Lstat(dir); err != nil {
		return dir, e.makeTrial(dir)
	}
	marked := checkTrialMarker(dir)
	if !e.interruptedTrial(dir) {
		return dir, marked
	}
	return dir, e.finishInterruptedTrial(dir, marked)
}

func (e *Env) finishInterruptedTrial(dir string, marked error) error {
	if marked == nil {
		return os.Remove(e.trialIntent())
	}
	if err := e.removeInterruptedTrial(dir); err != nil {
		return err
	}
	return e.makeTrial(dir)
}

func (e *Env) makeTrial(dir string) error {
	commit, err := e.baseCommit()
	if err != nil {
		return err
	}
	if err := os.WriteFile(e.trialIntent(), []byte(dir+"\n"), 0o644); err != nil {
		return err
	}
	if _, err := e.create(dir, "", commit, false); err != nil {
		return e.failedTrialCreate(dir, err)
	}
	if err := markTrial(dir); err != nil {
		return err
	}
	return os.Remove(e.trialIntent())
}

func markTrial(dir string) error {
	gd, err := gitx.GitDir(dir)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(gd, GateTrialMarkerName), []byte("wk gate trial: the landing worker reuses it; gc skips it\n"), 0o644)
}

// failedTrialCreate is makeTrial's error when Env.create fails. With nothing at dir, the record
// is removed, so it cannot outlive this pass and later name a directory someone else puts there.
// With dir there, the record stays, because dir is the unfinished trial it exists for and the
// next worker removes it and makes it again, unless removeInterruptedTrial keeps it, and then a
// person removes it. create's own error still ends
// "left for inspection", which is true for wk new, so the trial's error adds what happens here
// instead (row 15's audit F2). A dir that create found already there appeared after
// ensureTrial looked: create made nothing, so it is someone else's, and the record goes too, so
// the next worker refuses it as an unmarked directory instead of removing it (row 16's A1).
func (e *Env) failedTrialCreate(dir string, err error) error {
	if errors.Is(err, errExists) {
		_ = os.Remove(e.trialIntent())
		return fmt.Errorf("%w: it appeared after the worker looked, so it is not the trial; move it, and the next worker makes the trial there", err)
	}
	if _, lerr := os.Lstat(dir); lerr != nil {
		_ = os.Remove(e.trialIntent())
		return err
	}
	return fmt.Errorf("%w; but %s names it as an unfinished trial, so the next worker (the landing timer starts one every minute) removes it with git worktree remove --force and makes it again, or stops when something was added or changed in it: copy anything you need out of it first", err, e.trialIntent())
}

func (e *Env) trialIntent() string { return filepath.Join(e.State, "trial.making") }

func (e *Env) interruptedTrial(dir string) bool {
	data, err := os.ReadFile(e.trialIntent())
	return err == nil && strings.TrimSuffix(string(data), "\n") == dir
}

func (e *Env) removeInterruptedTrial(dir string) error {
	if _, err := gitx.Run(dir, "symbolic-ref", "-q", "HEAD"); err == nil {
		return fmt.Errorf("%s names %s as an unfinished trial, but it is on a branch, so it is not the trial; move it, or remove it with git worktree remove", e.trialIntent(), dir)
	}
	e.say("%s is a trial a stopped worker did not finish making; checking that it can be removed and made again", dir)
	lock, err := takeRemovalLock(e.Repo.Primary)
	if err == nil {
		defer func() { _ = lock.Release() }()
		err = e.forceRemoveSparingData(dir, e.refuseCommitBaseLacks)
	}
	if err != nil {
		return fmt.Errorf("%s names %s as an unfinished trial, but wk did not remove it: %w; save what you need from it and remove it by hand, and the worker makes the trial there", e.trialIntent(), dir, err)
	}
	return nil
}

func (e *Env) refuseCommitBaseLacks(head string) error {
	base, err := e.baseCommit()
	if err != nil {
		return err
	}
	if !gitx.IsAncestor(e.Repo.Primary, head, base) {
		return fmt.Errorf("its detached HEAD has commits %s does not hold", e.Cfg.Workspace.Base)
	}
	return nil
}

const trialDepsName = "wk-trial-deps"

func (e *Env) refreshDeps(dir, tree, tipTree string, out io.Writer) (verdict, error) {
	on := e.Cfg.Template.RefreshOn
	if on == "" || len(e.Cfg.Template.PostClone) == 0 {
		return verdict{}, nil
	}
	d, err := readDeps(dir, tree, on)
	if err != nil || d.made == d.want {
		return verdict{}, err
	}
	_, _ = fmt.Fprintf(out, "trial: the batch changes %s, so the post-clone commands run first\n", on)
	r, err := e.remakeDeps(dir, d, out)
	if err != nil || r.Status != gate.Fail {
		return verdict{}, err
	}
	return postCloneFailed(r, on, blobAt(dir, tipTree, on) != d.want)
}

type trialDeps struct{ record, made, want string }

func readDeps(dir, tree, on string) (trialDeps, error) {
	gd, err := gitx.GitDir(dir)
	if err != nil {
		return trialDeps{}, err
	}
	d := trialDeps{record: filepath.Join(gd, trialDepsName)}
	data, err := os.ReadFile(d.record)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = []byte(blobAt(dir, "HEAD", on)), nil
	}
	if err != nil {
		return trialDeps{}, err
	}
	d.made, d.want = strings.TrimSuffix(string(data), "\n"), blobAt(dir, tree, on)
	return d, nil
}

func (e *Env) remakeDeps(dir string, d trialDeps, out io.Writer) (gate.Result, error) {
	if err := os.WriteFile(d.record, []byte("unknown\n"), 0o644); err != nil {
		return gate.Result{}, err
	}
	rs, err := gate.Run(dir, postCloneGates(e.Cfg.Template.PostClone), nil, nil, out)
	if err != nil {
		return gate.Result{}, err
	}
	if r := rs[len(rs)-1]; r.Status == gate.Fail {
		return r, nil
	}
	return gate.Result{}, os.WriteFile(d.record, []byte(d.want+"\n"), 0o644)
}

func postCloneFailed(r gate.Result, on string, batchChangesIt bool) (verdict, error) {
	if !batchChangesIt {
		return verdict{}, fmt.Errorf("post_clone in the trial: %s, and the batch does not change %s, so the failure says nothing about it; the next batch runs post_clone again", r.Reason, on)
	}
	return verdict{results: []gate.Result{r}, red: &r, paths: []string{on}}, nil
}

func blobAt(dir, rev, path string) string {
	out, err := gitx.Run(dir, "rev-parse", "--verify", "--quiet", rev+":"+path)
	if err != nil {
		return ""
	}
	return out
}

func postCloneGates(cmds []config.Command) []gate.Gate {
	gates := make([]gate.Gate, len(cmds))
	for i, c := range cmds {
		gates[i] = gate.Gate{Name: "post_clone", Dir: c.Dir, Run: c.Run}
	}
	return gates
}

func checkTrialMarker(dir string) error {
	gd, err := gitx.GitDir(dir)
	if err == nil && exists(filepath.Join(gd, GateTrialMarkerName)) {
		return nil
	}
	return fmt.Errorf("%s exists without the %s marker, so it is not the trial; move it, or remove it with git worktree remove, and the worker makes the trial there", dir, GateTrialMarkerName)
}
