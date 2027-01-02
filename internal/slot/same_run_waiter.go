package slot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const sameRunWaiterSuffix = ".waiter"

func (q queue) sameRunDir() string { return filepath.Join(q.dir, "same-run") }

// enrollSameRunWaiter records a run that waits outside the queue, so it never counts as ahead of
// another run. The file name must never be used twice: a file without a lock is then a dead
// waiter's for good, and anyone may remove it.
func (q queue) enrollSameRunWaiter(uniqueName string, rec record) (*ticket, error) {
	for _, dir := range []string{q.sameRunDir(), q.tmpDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	if err := q.removeDeadSameRunWaiters(); err != nil {
		return nil, err
	}
	return q.writeLockedRecord(q.sameRunDir(), uniqueName+sameRunWaiterSuffix, rec)
}

func (q queue) removeDeadSameRunWaiters() error {
	paths, err := q.sameRunWaiterPaths()
	if err != nil {
		return err
	}
	for _, path := range paths {
		held, err := heldElsewhere(path)
		if err != nil {
			return err
		}
		if held {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (q queue) sameRunWaiterPaths() ([]string, error) {
	entries, err := os.ReadDir(q.sameRunDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), sameRunWaiterSuffix) {
			paths = append(paths, filepath.Join(q.sameRunDir(), e.Name()))
		}
	}
	return paths, nil
}

// sameRunWaiters reads each record before it asks for the lock: a waiter that leaves in between
// then drops out, and does not show as an unknown run.
func (q queue) sameRunWaiters() ([]record, error) {
	paths, err := q.sameRunWaiterPaths()
	if err != nil {
		return nil, err
	}
	var waiters []record
	for _, path := range paths {
		rec := readRecord(path)
		held, err := heldElsewhere(path)
		if err != nil {
			return nil, err
		}
		if held && rec.PID != 0 {
			waiters = append(waiters, rec)
		}
	}
	slices.SortFunc(waiters, func(a, b record) int { return a.Start.Compare(b.Start) })
	return waiters, nil
}

func (q queue) listSameRunWaiters(cs *ClassStatus, now time.Time) error {
	waiters, err := q.sameRunWaiters()
	for _, rec := range waiters {
		o := rec.occupant(now)
		o.BlockedBy = blockedBySameRun
		cs.Waiters = append(cs.Waiters, o)
	}
	return err
}

func (q queue) findSameRunWaiter(pid int) (rec record, found bool, err error) {
	waiters, err := q.sameRunWaiters()
	if err != nil {
		return record{}, false, err
	}
	i := slices.IndexFunc(waiters, func(w record) bool { return w.PID == pid })
	if i < 0 {
		return record{}, false, nil
	}
	return waiters[i], true, nil
}

// recordSameRunWait gives nil for a run without a usable class, which has no record anywhere.
func (r *runner) recordSameRunWait() *ticket {
	m, found, err := LoadMachine(r.opts.Home)
	if _, hasClass := m.Classes[r.opts.Class]; err != nil || !found || !hasClass {
		return nil
	}
	waiting, err := newQueue(m, r.opts.Class, nil).enrollSameRunWaiter(r.own.mark, r.record())
	if err != nil {
		said := "wk slots does not list this wait: " + err.Error()
		r.say("%s", said)
		r.logError(m.Dir, said)
	}
	return waiting
}
