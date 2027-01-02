package wk

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

const StoppedMarkerName = "wk-agent-stopped"

var agentWorktree = regexp.MustCompile(`^agent-a[0-9a-f]{16}$`)

func isAgentWorktree(path string) bool { return agentWorktree.MatchString(filepath.Base(path)) }

type SubagentStopInput struct {
	AgentID string `json:"agent_id"`
	Cwd     string `json:"cwd"`
}

func SubagentStop(home string, in io.Reader) string {
	var input SubagentStopInput
	if err := json.NewDecoder(in).Decode(&input); err != nil {
		return "unreadable input: " + err.Error()
	}
	name := "agent-" + input.AgentID
	if !agentWorktree.MatchString(name) || !filepath.IsAbs(input.Cwd) {
		return fmt.Sprintf("agent %q in %q runs in no worktree of its own", input.AgentID, input.Cwd)
	}
	top, err := gitx.Run(input.Cwd, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Base(top) != name {
		return fmt.Sprintf("%s is not %s's worktree; nothing marked", input.Cwd, name)
	}
	gd, err := privateGitDir(top)
	if err != nil {
		return err.Error()
	}
	log, closeLog := openHookLogFor(home, top)
	defer closeLog()
	if common, err := commonDir(top); err == nil {
		recordMainCheckout(nil, home, filepath.Base(filepath.Dir(common)), top, common)
	}
	stamp := time.Now().Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(gd, StoppedMarkerName), []byte(stamp+"\n"), 0o644); err != nil {
		_, _ = fmt.Fprintf(log, "%s SubagentStop %s: marker not written: %v\n", stamp, top, err)
		return err.Error()
	}
	_, _ = fmt.Fprintf(log, "%s SubagentStop marked %s\n", stamp, top)
	return "marked " + top
}

type WorktreeRemoveInput struct {
	WorktreePath string `json:"worktree_path"`
}

// WorktreeRemove answers Claude Code's WorktreeRemove hook. Claude Code sends it when the owner
// discards a worktree, and also without a prompt when it finds no changed or untracked files, as
// when an unnamed session exits; it does not count ignored files. So a worktree with no such files
// that holds ignored files git does not show is refused, as is one with an initialized submodule. Any
// other is set aside whole, so wk gc restore brings it back; its branch goes only when the base
// already holds it (BD-11). It refuses the main checkout, anything
// that is not a worktree of the repository, and wk's own template and pool slots.
func WorktreeRemove(home string, in io.Reader) (string, error) {
	var input WorktreeRemoveInput
	if err := json.NewDecoder(in).Decode(&input); err != nil {
		return "", fmt.Errorf("WorktreeRemove input: %w", err)
	}
	path := input.WorktreePath
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("worktree_path %q is not absolute", path)
	}
	name, err := repoName(path)
	if err != nil {
		return "", err
	}
	log, closeLog := openHookLog(home, name)
	defer closeLog()
	note := lineTo(log, "")
	repo, err := resolveGuarded(nil, home, path, note, note)
	if err != nil {
		return "", err
	}
	env, envErr := openRepo(home, repo, io.Discard)
	if envErr != nil {
		env = &Env{Repo: repo, Cfg: config.Defaults(), State: filepath.Join(home, repo.Name), home: home, log: &syncWriter{w: io.Discard}, clock: time.Now}
	}
	lock, err := env.lockRemovals()
	if err != nil {
		err = fmt.Errorf("%s is kept: %w", path, err)
		_, _ = fmt.Fprintf(log, "%s WorktreeRemove refused: %v\n", time.Now().Format(time.RFC3339), err)
		return "", err
	}
	defer func() { _ = lock.Release() }()
	w, found := worktreeAt(repo.Primary, path)
	switch {
	case physical(path) == physical(repo.Primary):
		return "", fmt.Errorf("%s is the main checkout; wk never removes it", path)
	case !found:
		return "", fmt.Errorf("%s is not a worktree of %s", path, repo.Primary)
	}
	if gd, err := privateGitDir(path); err == nil && (exists(filepath.Join(gd, MarkerName)) || exists(filepath.Join(gd, PoolMarkerName))) {
		return "", fmt.Errorf("%s belongs to wk itself, not to a session", path)
	}
	keep := func(err error) (string, error) {
		_, _ = fmt.Fprintf(log, "%s WorktreeRemove refused: %v\n", time.Now().Format(time.RFC3339), err)
		return "", err
	}
	if err := refuseSubmoduleFiles(nil, path); err != nil {
		return keep(fmt.Errorf("%s is kept: %w", path, err))
	}
	if err := refuseUnlistedState(path); err != nil {
		return keep(fmt.Errorf("%s is kept: %w", path, err))
	}
	if err := refuseHiddenLoss(env, envErr, path); err != nil {
		return keep(err)
	}
	// Claude Code runs this hook from a session that can still be in the worktree, so the recheck
	// looks for no process. Everything that the session wrote is in the entry.
	f, err := env.setAsideWorktree(w, func(string) error { return nil })
	if isRefusal(err) {
		return keep(fmt.Errorf("%s is kept: %w", path, err))
	}
	if err != nil {
		_, _ = fmt.Fprintf(log, "%s WorktreeRemove %s failed: %v\n", time.Now().Format(time.RFC3339), path, err)
		return "", err
	}
	what := "removed " + path + "; " + f.notice()
	if w.Branch != "" {
		what += "; " + env.retireBranchIfHeld(f, w.Branch)
	}
	_, _ = fmt.Fprintf(log, "%s WorktreeRemove %s\n", time.Now().Format(time.RFC3339), what)
	return what, nil
}

// refuseHiddenLoss lets a worktree with visible changes go, because its owner saw them and chose to
// discard it.
func refuseHiddenLoss(env *Env, envErr error, wt string) error {
	closed, err := gitx.ClosedFolders(wt)
	if err != nil {
		return fmt.Errorf("%s is kept: git could not list its changes: %w", wt, err)
	}
	if len(closed) > 0 {
		return fmt.Errorf("%s is kept: git cannot open %s in it, such as %s", wt,
			count(len(closed), "folder", "folders"), printable(closed[0]))
	}
	dirty, err := gitx.DirtyPaths(wt)
	if err != nil {
		return fmt.Errorf("%s is kept: git could not list its changes: %w", wt, err)
	}
	hidden, err := gitx.HiddenEdits(wt)
	if err != nil {
		return fmt.Errorf("%s is kept: git could not list its hidden changes: %w", wt, err)
	}
	if len(hidden) > 0 {
		return fmt.Errorf("%s is kept: it has %s that git status does not show, such as %s", wt,
			count(len(hidden), "changed path", "changed paths"), printable(hidden[0]))
	}
	if len(dirty) > 0 {
		return nil
	}
	if envErr != nil {
		return uncheckedIgnored(wt, envErr)
	}
	ignored, err := env.ignoredContent(wt)
	if err != nil {
		return uncheckedIgnored(wt, err)
	}
	if len(ignored.holds) > 0 {
		return fmt.Errorf("%s is kept: %s", wt, ignoredReason(ignored.holds))
	}
	return nil
}

func uncheckedIgnored(wt string, err error) error {
	return fmt.Errorf("%s is kept: its ignored files could not be checked: %s", wt, printable(err.Error()))
}

func (e *Env) retireBranchIfHeld(f setAsideFolder, branch string) string {
	if !gitx.IsAncestor(e.Repo.Primary, "refs/heads/"+branch, "refs/heads/"+e.Cfg.Workspace.Base) {
		return "branch " + branch + " kept: " + e.Cfg.Workspace.Base + " does not hold it"
	}
	if _, err := e.retireBranch(f, branch); err != nil {
		return "branch " + branch + " kept: " + err.Error()
	}
	return "branch " + branch + " deleted"
}

func worktreeAt(primary, dir string) (gitx.Worktree, bool) {
	list, err := gitx.Worktrees(primary)
	if err != nil {
		return gitx.Worktree{}, false
	}
	for _, w := range list {
		if physical(w.Path) == physical(dir) && !w.Prunable {
			return w, true
		}
	}
	return gitx.Worktree{}, false
}

func openHookLogFor(home, dir string) (io.Writer, func()) {
	name, err := repoName(dir)
	if err != nil {
		return io.Discard, func() {}
	}
	return openHookLog(home, name)
}
