package disk

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	GoCache   string    `json:"go_cache,omitempty"`
	Made      time.Time `json:"made"`
	Holder    Owner     `json:"holder"`
	// Child is the command itself. When wk run is killed its lock is gone, but the command can
	// still be writing, so the claim stands until this process ends too.
	Child *Owner `json:"child,omitempty"`
	// Hold is a claim made for a process wk did not start. No lock backs it, only Holder.
	Hold bool `json:"hold,omitempty"`
	// Parent is the claim of the job this one was started by, and DrawnMB is the part of that claim
	// it uses. MB is only what it needs on top.
	Parent  string `json:"parent,omitempty"`
	DrawnMB int    `json:"drawn_mb,omitempty"`
	// Unreadable marks a live claim whose file is damaged, so nobody knows what it uses.
	Unreadable bool `json:"unreadable,omitempty"`
}

// Ledger is every claim on one machine. Free reads the volume and is replaced in tests.
type Ledger struct {
	cfg  Config
	free func() (int, error)
}

// Job is what a run says about itself when it asks for space.
type Job struct {
	Class, Workspace, Command, GoCache string
	NeedMB                             int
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

// Reserve claims the job's space, or returns a nil reservation and the reading that refused it.
//
// A job started by another job that holds a claim uses what its siblings left of the outer claim
// first, and asks the gate for the rest. The only inner job of an outer one is let in even when the
// gate refuses: the outer job waits for it, so two such pairs would wait for each other for ever.
func (l *Ledger) Reserve(j Job) (r *Reservation, st State, err error) {
	rec := Record{MB: j.NeedMB, Class: j.Class, Workspace: physical(j.Workspace), Command: j.Command, GoCache: physical(j.GoCache), Holder: self()}
	err = l.withLock(func() error {
		live, err := l.sweep()
		if err != nil {
			return err
		}
		alone := false
		if outer, ok := outerClaim(live); ok {
			alone = rec.drawFrom(outer, live)
		}
		ok, err := l.admit(rec, live, &st)
		ok = ok || rec.Parent != "" && (alone || rec.MB == 0)
		if err == nil && ok {
			r, err = l.write(rec, true)
		}
		return err
	})
	return r, st, l.fullIsRefusal(err, &st)
}

// fullIsRefusal turns "no space left" into a wait. Any other fault of the ledger lets the job run
// without a claim, and a full disk is the one time when that would be wrong.
func (l *Ledger) fullIsRefusal(err error, st *State) error {
	if !errors.Is(err, syscall.ENOSPC) {
		return err
	}
	st.Full = true
	st.FreeMB, err = l.free()
	return err
}

// drawFrom takes what it can from the outer claim. alone is true when no other job draws on it.
func (r *Record) drawFrom(outer Record, live []Record) (alone bool) {
	left := outer.MB + outer.DrawnMB
	alone = true
	for _, o := range live {
		if o.Parent == outer.ID {
			left -= o.DrawnMB
			alone = false
		}
	}
	r.Parent, r.DrawnMB = outer.ID, min(r.MB, max(0, left))
	r.MB -= r.DrawnMB
	return alone
}

// outerClaim finds the live claim of a process this one was started by. It asks the kernel and not
// the environment, which env -i clears.
func outerClaim(live []Record) (Record, bool) {
	for pid, n := parentOf(os.Getpid()), 0; pid > 1 && n < 64; pid, n = parentOf(pid), n+1 {
		for _, r := range live {
			if !r.Hold && (r.Holder.is(pid) || r.Child != nil && r.Child.is(pid)) {
				return r, true
			}
		}
	}
	return Record{}, false
}

// Hold claims need MB for a process outside wk, until that process ends or Drop is called.
func (l *Ledger) Hold(o Owner, class string, need int, note string) (id string, st State, err error) {
	rec := Record{MB: need, Class: class, Command: note, Holder: o, Hold: true}
	err = l.withLock(func() error {
		live, err := l.sweep()
		if err != nil {
			return err
		}
		ok, err := l.admit(rec, live, &st)
		if err != nil || !ok {
			return err
		}
		r, err := l.write(rec, false)
		if err == nil {
			id = r.rec.ID
		}
		return err
	})
	return id, st, l.fullIsRefusal(err, &st)
}

func (l *Ledger) admit(rec Record, live []Record, st *State) (bool, error) {
	freeMB, err := l.free()
	if err != nil {
		return false, err
	}
	held := l.held()
	ok, next, got := decide(l.cfg, rec.Class, rec.MB, freeMB, live, held)
	*st = got
	l.keepSpare(freeMB)
	_ = l.note(freeMB, time.Now()) // only the report reads it
	if next != held {
		err = l.setHeld(next)
	}
	if !ok {
		return false, nil // a refusal stands, also when the disk is too full to write it down
	}
	return true, err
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
	if err := writePadded(tmp, rec, os.O_CREATE|os.O_EXCL); err != nil {
		return nil, errors.Join(err, os.Remove(tmp))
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

// recordBytes leaves room in a record for the child that SetChild adds.
const recordBytes = 1024

// writePadded writes rec over the file without cutting it short first, so a write that fails on a
// full disk leaves the old record readable. Spaces after the JSON fill the rest.
func writePadded(path string, rec Record, flags int) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	size := (len(data)/recordBytes + 1) * recordBytes
	if fi, err := os.Stat(path); err == nil {
		size = max(size, int(fi.Size()))
	}
	f, err := os.OpenFile(path, os.O_WRONLY|flags, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(append(data, bytes.Repeat([]byte{' '}, size-len(data))...), 0)
	return errors.Join(err, f.Close())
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
	return r.led.withLock(func() error { return writePadded(r.path, r.rec, 0) })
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
		rec, ok, err := l.liveRecord(path)
		if err != nil {
			return nil, err
		}
		if ok {
			live = append(live, rec)
		} else if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return orphansPayInFull(live), nil
}

// orphansPayInFull counts all of an inner job's need once the outer claim it drew on has ended.
func orphansPayInFull(live []Record) []Record {
	ids := map[string]bool{}
	for _, r := range live {
		ids[r.ID] = true
	}
	for i, r := range live {
		if r.Parent != "" && !ids[r.Parent] {
			live[i].MB, live[i].DrawnMB = r.MB+r.DrawnMB, 0
		}
	}
	return live
}

// liveRecord asks the kernel, not a timeout: the lock goes with wk run however it dies, and a
// process is matched by pid and start time. A locked record that cannot be read counts as the
// largest claim a class can make, so damage to one never lets every other job in.
func (l *Ledger) liveRecord(path string) (Record, bool, error) {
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
		if readErr != nil {
			rec = Record{ID: strings.TrimSuffix(filepath.Base(path), recordSuffix), MB: l.cfg.largest(), Command: "unreadable claim", Unreadable: true}
		}
		return rec, true, nil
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

// spareMB is held back in one file so that a cleanup can still write its journal on a disk that
// has no space left.
const spareMB = 8

func (l *Ledger) sparePath() string { return filepath.Join(l.cfg.Dir, "spare") }

func (l *Ledger) keepSpare(freeMB int) {
	if freeMB < 100*spareMB || isFile(l.sparePath()) {
		return
	}
	if err := os.WriteFile(l.sparePath(), make([]byte, spareMB<<20), 0o644); err != nil {
		_ = os.Remove(l.sparePath())
	}
}

// makeRoom gives the spare file up when the disk is nearly full.
func (l *Ledger) makeRoom() {
	if freeMB, err := l.free(); err == nil && freeMB < 10*spareMB {
		_ = os.Remove(l.sparePath())
	}
}
