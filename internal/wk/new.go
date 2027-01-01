package wk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zach-short/wk/internal/clone"
	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
)

var rowPattern = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)

var errExists = errors.New("already exists")

const maxRefreshes = 2

type Checkout int

const (
	DefaultCheckout Checkout = iota
	FullCheckout
	SparseCheckout
)

func (e *Env) sparseFor(c Checkout) bool {
	switch c {
	case FullCheckout:
		return false
	case SparseCheckout:
		return true
	}
	return e.Cfg.Workspace.Sparse
}

func (e *Env) New(row string, c Checkout) (string, error) {
	if !rowPattern.MatchString(row) {
		return "", fmt.Errorf("row %q is not a positive integer", row)
	}
	dir := e.inPrimary(strings.ReplaceAll(e.Cfg.Workspace.Dir, config.RowPlaceholder, row))
	branch := strings.ReplaceAll(e.Cfg.Workspace.Branch, config.RowPlaceholder, row)
	commit, err := gitx.Commit(e.Repo.Primary, e.Cfg.Workspace.Base)
	if err != nil {
		return "", fmt.Errorf("base %q: %w", e.Cfg.Workspace.Base, err)
	}
	return e.create(dir, branch, commit, e.sparseFor(c))
}

func (e *Env) create(dir, branch, commit string, sparse bool) (string, error) {
	path, _, err := e.createFrom(dir, branch, commit, sparse)
	return path, err
}

// The sources createFrom reports. The hook writes one at the end of its warm line in hook.log,
// and wk stats reads it there, so a rename changes what stats can read.
const (
	sourcePool     = "pool"
	sourceTemplate = "template"
)

func (e *Env) createFrom(dir, branch, commit string, sparse bool) (path, source string, err error) {
	if err := refuseExisting(dir); err != nil {
		return "", "", err
	}
	if branch != "" && gitx.BranchExists(e.Repo.Primary, branch) {
		return "", "", fmt.Errorf("branch %s already exists", branch)
	}
	defer e.refill()
	path, claimed, err := e.claim(dir, branch, commit, sparse)
	if claimed {
		return path, sourcePool, err
	}
	if errors.Is(err, errExists) {
		return "", "", err
	}
	if err != nil {
		e.say("pool: %v; making the workspace from the template", err)
	}
	path, err = e.createCold(dir, branch, commit, sparse)
	return path, sourceTemplate, err
}

func refuseExisting(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s %w", dir, errExists)
	}
	return nil
}

func (e *Env) createCold(dir, branch, commit string, sparse bool) (string, error) {
	slot, err := e.takeCreateSlot()
	if err != nil {
		return "", err
	}
	lock, state, err := e.takeFreshTemplate()
	if err != nil {
		_ = slot.Release()
		return "", err
	}
	err = e.timed("worktree add --no-checkout", func() error {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
		return e.underAdminLock(func() error {
			_, err := gitx.Run(e.Repo.Primary, worktreeAdd(dir, branch, commit)...)
			return err
		})
	})
	if err == nil {
		err = e.fill(dir, sparse)
	}
	err = errors.Join(err, lock.Release(), slot.Release())
	if err == nil {
		err = e.copyFiles(dir)
	}
	if err == nil {
		err = e.postClone(dir, commit, state.Commit)
	}
	if err != nil {
		return "", fmt.Errorf("%w; the workspace is left at %s for inspection", err, dir)
	}
	return dir, nil
}

func worktreeAdd(dir, branch, commit string) []string {
	args := []string{"worktree", "add", "--quiet", "--no-checkout"}
	if branch == "" {
		return append(args, "--detach", dir, commit)
	}
	return append(args, "-b", branch, dir, commit)
}

func (e *Env) postClone(dir, commit, clonedAt string) error {
	if commit == clonedAt {
		e.say("skip the post-clone commands: the clones were made at this commit")
		return nil
	}
	return e.runCommands(dir, e.Cfg.Template.PostClone, nil)
}

const adminWaitNotice = "waiting: another wk process is writing the shared git directory"

func (e *Env) adminLockPath() string { return adminLockFile(e.State) }

// adminLockFile is the admin lock in a state directory. The hook fallback takes it without an
// Env, from the same directory Open would have used.
func adminLockFile(state string) string { return filepath.Join(state, "git-admin.lock") }

// underAdminLock runs one short git call that writes the repository's shared git directory
// while no other wk process runs one. Two such calls race inside git (row 42): a `git worktree
// add` dies on a sibling's commondir that the sibling has opened but not yet written, after it
// has made its branch, and the first `git sparse-checkout set` writes extensions.worktreeConfig
// to the shared config under a lock that a second one cannot take. A lock prevents both, where a
// retry would first have to delete the branch the failed add left. Hold it around the git call
// only, never around a checkout or a clone, and take no other lock while it is held. Row 45 added
// the template's add and list, the pool claim's list and move, and the hook's first list and
// its fallback add, which take the lock from hook.go with a bound.
func (e *Env) underAdminLock(run func() error) error {
	lock, err := flock.Take(e.adminLockPath(), true, func() { e.say(adminWaitNotice) })
	if err != nil {
		return err
	}
	return errors.Join(run(), lock.Release())
}

func (e *Env) takeCreateSlot() (*flock.Lock, error) {
	said := false
	for {
		for i := range e.Cfg.New.MaxParallel {
			lock, ok, err := flock.TryTake(filepath.Join(e.State, fmt.Sprintf("create-%d.lock", i)), true)
			if err != nil || ok {
				return lock, err
			}
		}
		if !said {
			e.say("waiting: %d workspaces are already cloning (new.max_parallel)", e.Cfg.New.MaxParallel)
			said = true
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (e *Env) takeFreshTemplate() (*flock.Lock, templateState, error) {
	for refreshes := 0; ; refreshes++ {
		lock, err := flock.Take(e.lockPath(), false, func() { e.say("waiting: the template is being refreshed") })
		if err != nil {
			return nil, templateState{}, err
		}
		why, _, err := e.staleNow()
		if err == nil && why == "" {
			state, _, err := e.readState()
			if err == nil {
				return lock, state, nil
			}
		}
		if relErr := lock.Release(); err == nil {
			err = relErr
		}
		if err != nil {
			return nil, templateState{}, err
		}
		if refreshes == maxRefreshes {
			return nil, templateState{}, fmt.Errorf("the template is still stale after %d refreshes: %s", maxRefreshes, why)
		}
		if err := e.refreshStale(); err != nil {
			return nil, templateState{}, fmt.Errorf("template refresh: %w", err)
		}
	}
}

func (e *Env) fill(dir string, sparse bool) error {
	var wg sync.WaitGroup
	errs := make([]error, len(e.Cfg.Template.CloneDirs)+1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs[0] = e.checkout(dir, sparse)
	}()
	template := e.TemplateDir()
	for i, rel := range e.Cfg.Template.CloneDirs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i+1] = e.cloneOne(template, dir, rel)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (e *Env) checkout(dir string, sparse bool) error {
	step := "checkout"
	if sparse {
		step = "sparse checkout"
	}
	return e.timed(step, func() error {
		if err := e.setPatterns(dir, sparse); err != nil {
			return err
		}
		_, err := gitx.Run(dir, "read-tree", "-m", "-u", "HEAD")
		return err
	})
}

func (e *Env) setPatterns(dir string, sparse bool) error {
	if sparse {
		patterns := append([]string{"set", "--no-cone", "/*"}, sparseExcludes(e.Cfg.Workspace.SparseExclude)...)
		return e.sparseCheckout(dir, patterns...)
	}
	if !gitSettingIsOn(dir, "core.sparseCheckout") {
		return nil
	}
	return e.sparseCheckout(dir, "disable")
}

func (e *Env) sparseCheckout(dir string, args ...string) error {
	run := func() error {
		_, err := gitx.Run(dir, append([]string{"sparse-checkout"}, args...)...)
		return err
	}
	if gitSettingIsOn(dir, "extensions.worktreeConfig") {
		return run()
	}
	return e.underAdminLock(run)
}

func gitSettingIsOn(dir, name string) bool {
	value, err := gitx.Run(dir, "config", "--type=bool", "--get", name)
	return err == nil && value == "true"
}

func sparseExcludes(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, p := range entries {
		p = strings.Trim(filepath.ToSlash(p), "/")
		if strings.ContainsAny(p, "*?[") {
			out = append(out, "!/"+p)
		} else {
			out = append(out, "!/"+p+"/")
		}
	}
	return out
}

func (e *Env) cloneOne(template, dir, rel string) error {
	src := filepath.Join(template, filepath.FromSlash(rel))
	if _, err := os.Lstat(src); os.IsNotExist(err) {
		e.say("skip clone of %s: the template has none", rel)
		return nil
	}
	dst := filepath.Join(dir, filepath.FromSlash(rel))
	return e.timed("clone "+rel, func() error {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := clone.Dir(src, dst); err != nil {
			return fmt.Errorf("clone %s: %w", rel, err)
		}
		return nil
	})
}
