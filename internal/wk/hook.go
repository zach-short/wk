package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

const HookFailEnv = "WK_HOOK_FAIL"

type HookInput struct {
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

// A name becomes one path component and one branch suffix, so it may hold no separator and no
// dot segment, which Claude Code also refuses in the printed path.
var hookName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// WorktreeCreate answers the hook and returns the path to print. It never fails while git can
// still make a plain worktree (BD-6), because Claude Code gives a session no worktree at all when
// the hook fails. Progress goes to hook.log; stderr gets only the reason for a fallback or a
// failure. configure runs on the Env before any workspace is made, to set Refill.
func WorktreeCreate(home string, in io.Reader, stderr io.Writer, configure func(*Env)) (string, error) {
	var input HookInput
	if err := json.NewDecoder(in).Decode(&input); err != nil {
		return "", fmt.Errorf("WorktreeCreate input: %w", err)
	}
	if !hookName.MatchString(input.Name) || strings.Contains(input.Name, "..") {
		return "", fmt.Errorf("WorktreeCreate name %q cannot be a directory name", input.Name)
	}
	if !filepath.IsAbs(input.Cwd) {
		return "", fmt.Errorf("%q is relative; wk takes absolute paths only", input.Cwd)
	}
	name, err := repoName(input.Cwd)
	if err != nil {
		return "", err
	}
	log, closeLog := openHookLog(home, name)
	defer closeLog()
	repo, err := resolveGuarded(nil, home, input.Cwd, lineTo(stderr, "wk hook: "), lineTo(log, ""))
	if err != nil {
		return "", err
	}
	base, err := gitx.Commit(input.Cwd, "HEAD")
	if err != nil {
		return "", fmt.Errorf("HEAD of %s: %w", input.Cwd, err)
	}
	start := time.Now()
	_, _ = fmt.Fprintf(log, "%s WorktreeCreate name=%s cwd=%s base=%.10s\n", start.Format(time.RFC3339), input.Name, input.Cwd, base)

	h := hookRun{repo: repo, name: input.Name, base: base, log: log, stderr: stderr}
	path, how, err := h.create(home, configure)
	if err != nil {
		_, _ = fmt.Fprintf(log, "%s failed after %.2fs: %v\n", time.Now().Format(time.RFC3339), time.Since(start).Seconds(), err)
		return "", err
	}
	from := ""
	if how == "warm" {
		from = " from " + h.source
	}
	_, _ = fmt.Fprintf(log, "%s %s %s in %.2fs%s\n", time.Now().Format(time.RFC3339), how, path, time.Since(start).Seconds(), from)
	return path, nil
}

type hookRun struct {
	repo   gitx.Repo
	name   string
	base   string
	log    io.Writer
	stderr io.Writer
	dir    string
	branch string
	source string
}

func (h *hookRun) create(home string, configure func(*Env)) (path, how string, err error) {
	env, openErr := openRepo(home, h.repo, h.log)
	cfg := config.Defaults().Hook
	if openErr == nil {
		cfg = env.Cfg.Hook
	}
	h.dir = filepath.Join(h.repo.Primary, filepath.FromSlash(strings.ReplaceAll(cfg.Dir, config.NamePlaceholder, h.name)))
	h.branch = strings.ReplaceAll(cfg.Branch, config.NamePlaceholder, h.name)
	reused, err := h.reuse(env)
	if err != nil {
		return "", "", err
	}
	if reused {
		return h.dir, "reused", nil
	}

	warmErr := openErr
	switch {
	case os.Getenv(HookFailEnv) != "":
		warmErr = errors.New(HookFailEnv + " is set")
	case openErr == nil:
		if configure != nil {
			configure(env)
		}
		var source string
		_, source, warmErr = env.createFrom(h.dir, h.branch, h.base, env.Cfg.Workspace.Sparse)
		h.source = source
	}
	if warmErr == nil {
		return h.dir, "warm", nil
	}
	_, _ = fmt.Fprintf(h.stderr, "wk hook: warm workspace failed: %v\n", warmErr)
	_, _ = fmt.Fprintf(h.log, "warm workspace failed: %v\n", warmErr)
	if isWorktree(h.repo.Primary, h.dir) {
		if err := h.finishCheckout(); err != nil {
			return "", "", err
		}
		return h.dir, "cold after a partial warm failure", nil
	}
	if err := h.plain(home); err != nil {
		return "", "", fmt.Errorf("the plain worktree fallback failed too: %w", err)
	}
	return h.dir, "plain fallback", nil
}

// reuse gives the session the worktree that is at h.dir, if there is one. It never fails on the
// removal lock, because Claude Code then gives the session no worktree at all.
func (h *hookRun) reuse(env *Env) (reused bool, err error) {
	take := func() error {
		if !isWorktree(h.repo.Primary, h.dir) {
			return nil
		}
		if err := h.finishCheckout(); err != nil {
			return err
		}
		h.clearStopMarker()
		if gd, err := privateGitDir(h.dir); err == nil {
			if err := admit(gd); err != nil {
				_, _ = fmt.Fprintf(h.log, "%s could not be marked as in use: %v\n", h.dir, err)
			}
		}
		reused = true
		return nil
	}
	if env == nil {
		err = take()
		return reused, err
	}
	lock, lockErr := env.lockRemovals()
	if lockErr != nil {
		_, _ = fmt.Fprintf(h.log, "no removal lock: %v\n", lockErr)
		err = take()
		return reused, err
	}
	err = errors.Join(take(), lock.Release())
	return reused, err
}

func (h *hookRun) clearStopMarker() {
	gd, err := privateGitDir(h.dir)
	if err != nil {
		return
	}
	if err := os.Remove(filepath.Join(gd, StoppedMarkerName)); err == nil {
		_, _ = fmt.Fprintf(h.log, "cleared the stop marker in %s\n", h.dir)
	}
}

// finishCheckout fills a worktree that `git worktree add --no-checkout` made and nothing filled.
// Git writes a worktree's index at its first checkout, so a worktree that has one may hold
// somebody's work and stays as it is. Without an index, git reports every file as a staged
// deletion, and the next commit would delete them all.
func (h *hookRun) finishCheckout() error {
	gd, err := privateGitDir(h.dir)
	if err != nil {
		return fmt.Errorf("the git directory of %s: %w", h.dir, err)
	}
	if _, err := os.Lstat(filepath.Join(gd, "index")); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := gitx.Run(h.dir, "read-tree", "-m", "-u", "HEAD"); err != nil {
		return fmt.Errorf("%s never had its files checked out, and the checkout failed again: %w", h.dir, err)
	}
	_, _ = fmt.Fprintf(h.log, "finished the checkout of %s\n", h.dir)
	return nil
}

func (h *hookRun) plain(home string) error {
	if err := os.MkdirAll(filepath.Dir(h.dir), 0o755); err != nil {
		return err
	}
	args := []string{"worktree", "add", "--quiet", "-b", h.branch, h.dir, h.base}
	if gitx.BranchExists(h.repo.Primary, h.branch) {
		args = []string{"worktree", "add", "--quiet", h.dir, h.branch}
	}
	lock := takeAdminLockBounded(filepath.Join(home, h.repo.Name), true, lineTo(h.stderr, "wk hook: "), lineTo(h.log, ""))
	_, err := gitx.Run(h.repo.Primary, args...)
	release(lock)
	return err
}

func isWorktree(primary, dir string) bool {
	_, found := worktreeAt(primary, dir)
	return found
}

func openHookLog(home, repo string) (io.Writer, func()) {
	dir := filepath.Join(home, repo)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return io.Discard, func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "hook.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return io.Discard, func() {}
	}
	return f, func() { _ = f.Close() }
}
