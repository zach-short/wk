package disk

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

// Record is one claim in the ledger, <dir>/res/<id>.json.
type Record struct {
	ID        string    `json:"id"`
	MB        int       `json:"mb"`
	Class     string    `json:"class,omitempty"`
	Workspace string    `json:"workspace"`
	Command   string    `json:"command"`
	Made      time.Time `json:"made"`
	Holder    Owner     `json:"holder"`
	// Child is the command itself. When wk run is killed its lock is gone, but the command can
	// still be writing, so the claim stands until this process ends too.
	Child *Owner `json:"child,omitempty"`
	// Hold is a claim made for a process wk did not start. No lock backs it, only Holder.
	Hold bool `json:"hold,omitempty"`
}

// Ledger is every claim on one machine. Free reads the volume and is replaced in tests.
type Ledger struct {
	cfg  Config
	free func() (int, error)
}

// Reservation is a claim this process holds.
type Reservation struct {
	led  *Ledger
	rec  Record
	path string
	lock *flock.Lock
}

const recordSuffix = ".json"

func NewLedger(c Config, free func() (int, error)) *Ledger {
	if free == nil {
		free = func() (int, error) { return FreeMB(c.Path) }
	}
	return &Ledger{cfg: c, free: free}
}

// Free is the volume's free space in MB, as the gate reads it.
func (l *Ledger) Free() (int, error) { return l.free() }

func (l *Ledger) resDir() string   { return filepath.Join(l.cfg.Dir, "res") }
func (l *Ledger) tmpDir() string   { return filepath.Join(l.cfg.Dir, "tmp") }
func (l *Ledger) heldPath() string { return filepath.Join(l.cfg.Dir, "held") }

// withLock runs fn under the one lock every claim on the machine goes through. Reading the free
// space, counting the claims and writing the new one happen inside it, so two jobs that start
// together cannot both be given the same space.
func (l *Ledger) withLock(fn func() error) error {
	for _, d := range []string{l.resDir(), l.tmpDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	lock, err := flock.Take(filepath.Join(l.cfg.Dir, "admit.lock"), true, nil)
	if err != nil {
		return err
	}
	return errors.Join(fn(), lock.Release())
}

// Reserve claims need MB, or returns a nil reservation and the reading that refused it.
func (l *Ledger) Reserve(class string, need int, workspace, command string) (r *Reservation, st State, err error) {
	rec := Record{MB: need, Class: class, Workspace: workspace, Command: command, Holder: self()}
	err = l.withLock(func() error {
		ok, err := l.admit(rec, &st)
		if err == nil && ok {
			r, err = l.write(rec, true)
		}
		return err
	})
	return r, st, err
}

// Hold claims need MB for a process outside wk, until that process ends or Drop is called.
func (l *Ledger) Hold(o Owner, class string, need int, note string) (id string, st State, err error) {
	rec := Record{MB: need, Class: class, Command: note, Holder: o, Hold: true}
	err = l.withLock(func() error {
		ok, err := l.admit(rec, &st)
		if err != nil || !ok {
			return err
		}
		r, err := l.write(rec, false)
		if err == nil {
			id = r.rec.ID
		}
		return err
	})
	return id, st, err
}

func (l *Ledger) admit(rec Record, st *State) (bool, error) {
	live, err := l.sweep()
	if err != nil {
		return false, err
	}
	freeMB, err := l.free()
	if err != nil {
		return false, err
	}
	held := l.held()
	ok, next, got := decide(l.cfg, rec.Class, rec.MB, freeMB, live, held)
	*st = got
	if err := l.note(freeMB, time.Now()); err != nil {
		return false, err
	}
	if next != held {
		err = l.setHeld(next)
	}
	return ok, err
}

// Status reads the gate for a request without claiming anything or changing the gate.
func (l *Ledger) Status(class string, need int) (ok bool, st State, live []Record, err error) {
	err = l.withLock(func() error {
		if live, err = l.sweep(); err != nil {
			return err
		}
		freeMB, err := l.free()
		if err == nil {
			ok, _, st = decide(l.cfg, class, need, freeMB, live, l.held())
		}
		return err
	})
	return ok, st, live, err
}

func (l *Ledger) held() bool {
	_, err := os.Stat(l.heldPath())
	return err == nil
}

func (l *Ledger) setHeld(on bool) error {
	if on {
		return os.WriteFile(l.heldPath(), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	}
	err := os.Remove(l.heldPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// write makes the record in tmp/ and locks it before the rename into res/, so a run's record in
// res/ is either locked by a live wk run or was left by a dead one.
func (l *Ledger) write(rec Record, locked bool) (*Reservation, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	rec.ID, rec.Made = hex.EncodeToString(b[:]), time.Now()
	r := &Reservation{led: l, rec: rec, path: filepath.Join(l.resDir(), rec.ID+recordSuffix)}
	tmp := filepath.Join(l.tmpDir(), rec.ID+recordSuffix)
	if err := writeJSON(tmp, rec); err != nil {
		return nil, err
	}
	if locked {
		lock, ok, err := flock.TryTake(tmp, true)
		if err != nil || !ok {
			return nil, errors.Join(err, os.Remove(tmp))
		}
		r.lock = lock
	}
	if err := os.Rename(tmp, r.path); err != nil {
		_ = r.Release()
		return nil, errors.Join(err, os.Remove(tmp))
	}
	return r, nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// SetChild records the command's process. It writes in place, because the lock belongs to this
// file and a rename would leave the new one unlocked, and under the ledger's lock, so no other
// job counts the claims while the file is half written.
func (r *Reservation) SetChild(pid int) error {
	if r == nil {
		return nil
	}
	o, ok := OwnerOf(pid)
	if !ok {
		return nil
	}
	r.rec.Child = &o
	return r.led.withLock(func() error { return writeJSON(r.path, r.rec) })
}

func (r *Reservation) MB() int { return r.rec.MB }

// Release gives the claim back. The file goes before the lock, so nobody sees it unlocked. It is
// safe on a nil reservation and safe to call twice.
func (r *Reservation) Release() error {
	if r == nil {
		return nil
	}
	err := os.Remove(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if r.lock != nil {
		err = errors.Join(err, r.lock.Release())
		r.lock = nil
	}
	return err
}

// Drop removes a Hold. It refuses a claim that a wk run holds, which ends with that run.
func (l *Ledger) Drop(id string) error {
	return l.withLock(func() error {
		path := filepath.Join(l.resDir(), filepath.Base(id)+recordSuffix)
		rec, err := readRecord(path)
		if err != nil {
			return err
		}
		if !rec.Hold {
			return fmt.Errorf("%s belongs to a wk run (pid %d) and ends with it", id, rec.Holder.PID)
		}
		return os.Remove(path)
	})
}

// sweep returns the live claims and removes the dead ones. The caller holds the ledger lock.
func (l *Ledger) sweep() ([]Record, error) {
	entries, err := os.ReadDir(l.resDir())
	if err != nil {
		return nil, err
	}
	var live []Record
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), recordSuffix) {
			continue
		}
		path := filepath.Join(l.resDir(), e.Name())
		rec, ok, err := liveRecord(path)
		if err != nil {
			return nil, err
		}
		if ok {
			live = append(live, rec)
		} else if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return live, nil
}

// liveRecord asks the kernel, not a timeout: the lock goes with wk run however it dies, and a
// process is matched by pid and start time. A locked record that cannot be read is an error, so
// a damaged claim stops the count instead of vanishing from it.
func liveRecord(path string) (Record, bool, error) {
	rec, readErr := readRecord(path)
	if errors.Is(readErr, fs.ErrNotExist) {
		return rec, false, nil
	}
	if rec.Hold {
		return rec, rec.Holder.Alive(), nil
	}
	lock, free, err := flock.TryTake(path, true)
	if err != nil {
		return rec, false, err
	}
	if !free {
		return rec, true, readErr
	}
	return rec, rec.Child != nil && rec.Child.Alive(), lock.Release()
}

func readRecord(path string) (Record, error) {
	var rec Record
	err := readJSON(path, &rec)
	return rec, err
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
