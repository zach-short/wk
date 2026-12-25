package wk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
)

const (
	removalLockName  = "wk-removal.lock"
	removalLockRetry = 50 * time.Millisecond
)

// The installed WorktreeRemove hook has a 120 s timeout (internal/settings), so the wait stays
// under it and leaves time for the removal itself.
var removalLockWait = time.Minute

func takeRemovalLock(primary string) (*flock.Lock, error) {
	common, err := commonDir(primary)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(common, removalLockName)
	for deadline := time.Now().Add(removalLockWait); ; time.Sleep(removalLockRetry) {
		lock, ok, err := flock.TryTake(path, true)
		switch {
		case err != nil:
			return nil, err
		case ok:
			return lock, nil
		case time.Now().After(deadline):
			return nil, fmt.Errorf("another wk removal in this repository still held %s after %s", path, removalLockWait)
		}
	}
}

func refuseInitializedSubmodule(wt string) error {
	gd, err := privateGitDir(wt)
	if err != nil {
		return err
	}
	modules, err := os.ReadDir(filepath.Join(gd, "modules"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(modules) > 0 {
		return errors.New("it has had a submodule initialized, and removing it would delete that submodule's git data")
	}
	staged, err := gitx.Run(wt, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(staged, "\x00") {
		info, rel, _ := strings.Cut(entry, "\t")
		if !strings.HasPrefix(info, "160000 ") {
			continue
		}
		switch _, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(rel), ".git")); {
		case err == nil:
			return fmt.Errorf("its submodule %s is initialized, and wk cannot check the ignored files in it", printable(rel))
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
	}
	return nil
}

func isInside(path, dir string) (bool, error) {
	target, err := os.Stat(dir)
	if err != nil {
		return false, err
	}
	existing := path
	for {
		if _, err := os.Stat(existing); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) || filepath.Dir(existing) == existing {
			return false, err
		}
		existing = filepath.Dir(existing)
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return false, err
	}
	for {
		info, err := os.Stat(resolved)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, target) {
			return true, nil
		}
		if filepath.Dir(resolved) == resolved {
			return false, nil
		}
		resolved = filepath.Dir(resolved)
	}
}
