package disk

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RunState is what a run's owner said about it. Nothing is inferred from age: a folder nobody
// registered, or whose owner has not said it is done, is protected.
type RunState string

const (
	RunActive RunState = "active"
	RunDone   RunState = "done"
)

// Run registers one run's folder, in <dir>/runs/ and not in the folder itself, so registering a
// run writes nothing among its files.
type Run struct {
	Root  string `json:"root"`
	Owner string `json:"owner"`
	// Dev and Ino name the folder itself. A new folder at the same path, such as the next worktree
	// for the same row, is not this run.
	Ino   uint64    `json:"ino"`
	Born  time.Time `json:"born"`
	Proc  *Owner    `json:"proc,omitempty"`
	State RunState  `json:"state"`
	Keep  []string  `json:"keep,omitempty"` // absolute paths inside Root that cleanup never touches
	// Caches is the owner's word that idle build caches may go while the run is still active.
	Caches bool      `json:"caches,omitempty"`
	Made   time.Time `json:"made"`
	Ended  time.Time `json:"ended,omitempty"`
}

func (l *Ledger) runPath(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(l.cfg.Dir, "runs", hex.EncodeToString(sum[:8])+recordSuffix)
}

// Register records who owns root. It refuses to take a folder from a different live owner.
func (l *Ledger) Register(root, owner string, pid int, caches bool, keep []string) error {
	root, err := realDir(root)
	if err != nil {
		return err
	}
	if owner == "" {
		return errors.New("a run needs an owner")
	}
	run := Run{Root: root, Owner: owner, State: RunActive, Caches: caches, Made: time.Now()}
	if run.Ino, run.Born, err = birth(root); err != nil {
		return err
	}
	if pid > 0 {
		o, ok := OwnerOf(pid)
		if !ok {
			return fmt.Errorf("no process %d", pid)
		}
		run.Proc = &o
	}
	if run.Keep, err = keepPaths(root, keep); err != nil {
		return err
	}
	return l.withLock(func() error {
		old, found, err := l.readRun(root)
		if err != nil {
			return err
		}
		if found && old.current() {
			if old.Owner != owner && old.State == RunActive {
				return fmt.Errorf("%s belongs to %s, which has not finished", root, old.Owner)
			}
			run.Keep = append(run.Keep, old.Keep...) // registering again never gives up a kept path
		}
		return l.writeRun(run)
	})
}

// Finish marks root done: its owner has checked and handed off what it made. keep adds paths.
func (l *Ledger) Finish(root, owner string, keep []string) error {
	root, err := realDir(root)
	if err != nil {
		return err
	}
	more, err := keepPaths(root, keep)
	if err != nil {
		return err
	}
	return l.withLock(func() error {
		run, found, err := l.readRun(root)
		switch {
		case err != nil:
			return err
		case !found || !run.current():
			return fmt.Errorf("%s is not a registered run", root)
		case run.Owner != owner:
			return fmt.Errorf("%s belongs to %s, not %s", root, run.Owner, owner)
		}
		run.State, run.Ended, run.Keep = RunDone, time.Now(), append(run.Keep, more...)
		return l.writeRun(run)
	})
}

func (l *Ledger) readRun(root string) (Run, bool, error) {
	var run Run
	err := readJSON(l.runPath(root), &run)
	if errors.Is(err, fs.ErrNotExist) {
		return Run{}, false, nil
	}
	return run, err == nil, err
}

func (l *Ledger) writeRun(run Run) error {
	path := l.runPath(run.Root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := writeJSON(path+".tmp", run); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// current is false once the folder that was registered is gone, whatever is at its path now.
func (r Run) current() bool {
	ino, _, err := birth(r.Root)
	return err == nil && ino == r.Ino
}

// sure is false when the inode is the registered one and the birth time is not. macOS moves a birth
// time back when a tool such as rsync -a sets an older time on the folder. The registration then
// still protects, and lets nothing go until its owner registers the folder again.
func (r Run) sure() bool {
	_, born, err := birth(r.Root)
	return err == nil && born.Equal(r.Born)
}

// protectedBy says why the run's registration keeps f, or "" when it does not.
func (r Run) protectedBy(f found) string {
	path := f.path
	for _, k := range r.Keep {
		if overlaps(k, path) {
			return "its owner keeps " + k
		}
	}
	switch {
	case !r.sure():
		return r.Root + " changed its birth time since " + r.Owner + " registered it; run wk disk own again"
	case r.Caches && f.kind.isCache():
		return ""
	case r.State != RunDone:
		return "its run belongs to " + r.Owner + ", which has not said it is done"
	case r.Proc != nil && r.Proc.Alive():
		return fmt.Sprintf("its owner's process %d still runs", r.Proc.PID)
	}
	return ""
}

func keepPaths(root string, keep []string) ([]string, error) {
	var out []string
	for _, k := range keep {
		if !filepath.IsAbs(k) {
			k = filepath.Join(root, k)
		}
		real, err := truePath(k)
		if err != nil {
			return nil, fmt.Errorf("keep path: %w", err)
		}
		if !inside(root, real) {
			return nil, fmt.Errorf("keep path %s is outside %s", real, root)
		}
		out = append(out, real)
	}
	return out, nil
}

func realDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := truePath(abs)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(real)
	if err == nil && !fi.IsDir() {
		err = fmt.Errorf("%s is not a directory", real)
	}
	return real, err
}

func inside(root, path string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func overlaps(a, b string) bool { return inside(a, b) || inside(b, a) }
