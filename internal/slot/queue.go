package slot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/disk"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/proctree"
)

type record struct {
	PID       int       `json:"pid"`
	Workspace string    `json:"workspace"`
	Command   string    `json:"command"`
	Start     time.Time `json:"start"`
	Checkout  string    `json:"checkout,omitempty"`
	// Child is the command's own process. A place stays taken while it lives, also when the
	// wk run that held the lock is gone.
	Child *disk.Owner `json:"child,omitempty"`
	Mark  string      `json:"mark,omitempty"`
	// Session is the session of that wk run, which wk stop cannot ask for once it is gone.
	Session int `json:"session,omitempty"`
}

type queue struct {
	dir       string
	class     string
	capacity  int
	fifo      bool
	minFreeMB int
	reserveMB int
	memFree   func() (int, error)
	space     *space

	onePerCheckout bool
	reload         func() Machine
	cpu            *cpuGate
}

// reserveYoung is how long a holder counts against the floor with its class's reserve_mb. A web
// build reaches its peak about 30 s into a 36 s run (docs/bench/data/D-capacity-samples.csv);
// after this window its growth is already in the vm_stat reading, and counting it again would
// count it twice.
const reserveYoung = time.Minute

type ticket struct {
	lock *flock.Lock
	path string
	seq  int64
}

type place struct {
	lock *flock.Lock
	path string
}

type waitState struct {
	standing
	holders   []record
	blocked   blocker
	memLow    bool
	memMB     int
	memErr    error
	young     int
	reserveMB int
	diskLow   bool
	disk      disk.State
	diskNeed  int
	diskErr   error
	limitsErr error
	cpuState
	cpuChecked bool
	cpuRuleErr error
	cpuErr     error
	niceness   int
	free       int
}

type queuedTicket struct {
	path string
	seq  int64
}

const (
	ticketSuffix = ".ticket"
	placeName    = "place-%d.lock"
)

func newQueue(m Machine, class string, memFree func() (int, error)) queue {
	return queue{
		dir:       filepath.Join(m.Dir, class),
		class:     class,
		capacity:  m.Classes[class].Capacity,
		fifo:      m.Order == orderFIFO,
		minFreeMB: m.MinFreeMB,
		reserveMB: m.Classes[class].ReserveMB,
		memFree:   memFree,

		onePerCheckout: m.Classes[class].OnePerCheckout,
	}
}

func (q queue) queueDir() string       { return filepath.Join(q.dir, "queue") }
func (q queue) tmpDir() string         { return filepath.Join(q.dir, "tmp") }
func (q queue) placePath(i int) string { return filepath.Join(q.dir, fmt.Sprintf(placeName, i)) }
func (q queue) admitPath() string      { return filepath.Join(q.dir, "admit.lock") }
func (q queue) seqPath() string        { return filepath.Join(q.dir, "seq") }
func ticketName(seq int64) string      { return fmt.Sprintf("%016d%s", seq, ticketSuffix) }
func (p *place) release() error        { return p.lock.Release() }

// noteCommand writes into the held place in the same file, which the lock belongs to.
func (p *place) noteCommand(pid int, mark string) error {
	child, ok := disk.OwnerOf(pid)
	if !ok {
		return nil
	}
	rec := readRecord(p.path)
	rec.Child, rec.Mark = &child, mark
	// Without it wk stop takes its own session, and so spares more.
	if session, err := (proctree.System{}).Session(0); err == nil {
		rec.Session = session
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return overwrite(p.path, data)
}

// overwrite replaces content that data extends, in the same file and without cutting it first, so
// that a reader without the lock finds the old record or the new one.
func overwrite(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(data, 0)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (rec record) commandAlive() bool { return rec.Child != nil && rec.Child.Alive() }
func (st waitState) withinReach(c int) bool {
	return !st.memLow && !st.diskLow && !st.cpuLow && !st.pressureHigh && st.ahead < c
}

func (q queue) prepare() error {
	for _, dir := range []string{q.queueDir(), q.tmpDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (q queue) withAdmit(fn func() error) error {
	lock, err := flock.Take(q.admitPath(), true, nil)
	if err != nil {
		return err
	}
	err = fn()
	if relErr := lock.Release(); err == nil {
		err = relErr
	}
	return err
}

func (q queue) enqueue(rec record) (*ticket, error) {
	if !q.fifo {
		return nil, nil
	}
	var t *ticket
	err := q.withAdmit(func() error {
		seq, err := q.nextSeq()
		if err == nil {
			t, err = q.writeTicket(seq, rec)
		}
		return err
	})
	return t, err
}

func (q queue) nextSeq() (int64, error) {
	data, err := os.ReadFile(q.seqPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	var seq int64
	if s := strings.TrimSpace(string(data)); s != "" {
		if seq, err = strconv.ParseInt(s, 10, 64); err != nil {
			return 0, fmt.Errorf("%s: %w", q.seqPath(), err)
		}
	}
	seq++
	return seq, writeByRename(q.seqPath(), []byte(strconv.FormatInt(seq, 10)+"\n"))
}

func writeByRename(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (q queue) writeTicket(seq int64, rec record) (*ticket, error) {
	t, err := q.writeLockedRecord(q.queueDir(), ticketName(seq), rec)
	if err != nil {
		return nil, err
	}
	t.seq = seq
	return t, nil
}

// writeLockedRecord makes the file in tmp/ and locks it before the rename into dir, so a file in
// dir is either locked by a live waiter or left behind by a dead one.
func (q queue) writeLockedRecord(dir, name string, rec record) (*ticket, error) {
	tmp := filepath.Join(q.tmpDir(), name)
	data, err := json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(tmp, data, 0o644)
	}
	if err != nil {
		return nil, err
	}
	lock, ok, err := flock.TryTake(tmp, true)
	if err == nil && !ok {
		err = fmt.Errorf("%s: locked by another process", tmp)
	}
	t := &ticket{lock: lock, path: filepath.Join(dir, name)}
	if err == nil {
		err = os.Rename(tmp, t.path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		t.cancel()
		return nil, err
	}
	return t, nil
}

func (t *ticket) cancel() {
	if t == nil || t.lock == nil {
		return
	}
	_ = os.Remove(t.path)
	_ = t.lock.Release()
	t.lock = nil
}

func (q *queue) tryAdmit(t *ticket, rec record) (*place, waitState, error) {
	var p *place
	var st waitState
	seen := q.cpu.observe()
	err := q.withAdmit(func() (err error) {
		q.applyReload(&st)
		p, err = q.pass(t, rec, seen, &st)
		return err
	})
	if err != nil {
		return nil, st, err
	}
	return p, st, nil
}

func (q *queue) applyReload(st *waitState) {
	if q.reload == nil {
		return
	}
	m := q.reload()
	q.capacity, q.onePerCheckout = m.Classes[q.class].Capacity, m.Classes[q.class].OnePerCheckout
	st.limitsErr = m.LimitsErr
	if q.cpu != nil {
		q.cpu.machine = m
	}
}

func (q queue) pass(t *ticket, rec record, seen machineSeen, st *waitState) (*place, error) {
	earlier, err := q.liveEarlier(t)
	if err != nil {
		return nil, err
	}
	free, holders, err := q.probePlaces()
	if err != nil {
		return nil, err
	}
	st.holders = holders
	st.standing = q.standing(rec.Checkout, holders, earlier)
	// The disk comes last, so a run that lacks a place or memory never holds space it cannot use.
	// admit.lock is held here and the ledger's lock is taken inside it, never the other way round.
	st.free = min(len(free), q.capacity-len(holders))
	st.blocked = q.blockedBy(seen, st.free, st)
	if st.blocked != "" || !q.space.take(rec, st) {
		releaseAll(free)
		return nil, nil
	}
	releaseAll(free[1:])
	if err := q.hold(free[0], t, rec); err != nil {
		return nil, errors.Join(err, q.space.release())
	}
	return free[0], nil
}

// blockedBy is every admission rule but the disk's, for a run and for the query alike.
func (q queue) blockedBy(seen machineSeen, free int, st *waitState) blocker {
	switch {
	case st.ownHolder != nil || free <= 0:
		return blockedByPlace
	case st.ownWaiting || st.ahead >= free:
		return blockedByQueue
	}
	if b := q.cpuBlocker(seen, st); b != "" {
		return b
	}
	if !q.memoryAdmits(st) {
		return blockedByMemory
	}
	return ""
}

func (q queue) memoryAdmits(st *waitState) bool {
	if q.minFreeMB <= 0 {
		return true
	}
	mb, err := q.memFree()
	if err != nil {
		st.memErr = err
		return true
	}
	young := q.youngHolders(st.holders, time.Now())
	if mb-young*q.reserveMB < q.minFreeMB {
		st.memLow, st.memMB = true, mb
		if young > 0 && q.reserveMB > 0 {
			st.young, st.reserveMB = young, young*q.reserveMB
		}
		return false
	}
	return true
}

func (q queue) youngHolders(holders []record, now time.Time) int {
	if q.reserveMB <= 0 {
		return 0
	}
	n := 0
	for _, h := range holders {
		if !h.Start.IsZero() && now.Sub(h.Start) < reserveYoung {
			n++
		}
	}
	return n
}

func (q queue) hold(p *place, t *ticket, rec record) error {
	rec.Start = time.Now()
	data, err := json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(p.path, data, 0o644)
	}
	if err != nil {
		_ = p.release()
		return err
	}
	t.cancel()
	return nil
}

func (q queue) standing(checkout string, holders, earlier []record) standing {
	if !q.onePerCheckout {
		return standing{ahead: len(earlier)}
	}
	return standingOf(checkout, holders, earlier)
}

func (q queue) liveEarlier(t *ticket) ([]record, error) {
	if t == nil {
		return nil, nil
	}
	tickets, err := q.tickets()
	if err != nil {
		return nil, err
	}
	var earlier []record
	for _, other := range tickets {
		if other.seq >= t.seq {
			break
		}
		live, err := ticketLive(other.path)
		if err != nil {
			return nil, err
		}
		if live {
			earlier = append(earlier, readRecord(other.path))
		}
	}
	return earlier, nil
}

func (q queue) tickets() ([]queuedTicket, error) {
	entries, err := os.ReadDir(q.queueDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []queuedTicket
	for _, e := range entries {
		digits, ok := strings.CutSuffix(e.Name(), ticketSuffix)
		seq, err := strconv.ParseInt(digits, 10, 64)
		if ok && err == nil {
			out = append(out, queuedTicket{path: filepath.Join(q.queueDir(), e.Name()), seq: seq})
		}
	}
	return out, nil
}

func ticketLive(path string) (bool, error) {
	lock, ok, err := flock.TryTake(path, true)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	err = os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if relErr := lock.Release(); err == nil {
		err = relErr
	}
	return false, err
}

// probePlaces reads every place file, since a run admitted under a larger capacity holds a place
// above the current one. Only places under the capacity are returned as free.
func (q queue) probePlaces() (free []*place, holders []record, err error) {
	indices, err := q.placeIndices()
	if err != nil {
		return nil, nil, err
	}
	for _, i := range indices {
		path := q.placePath(i)
		lock, ok, err := flock.TryTake(path, true)
		if err != nil {
			releaseAll(free)
			return nil, nil, err
		}
		if !ok {
			holders = append(holders, readHolder(path))
			continue
		}
		orphan := readHolder(path)
		switch {
		case orphan.commandAlive():
			holders = append(holders, orphan)
		case i < q.capacity:
			free = append(free, &place{lock: lock, path: path})
			continue
		}
		if err := lock.Release(); err != nil {
			releaseAll(free)
			return nil, nil, err
		}
	}
	return free, holders, nil
}

// placeIndices gives every place under the capacity and every other one that has a file.
func (q queue) placeIndices() ([]int, error) {
	entries, err := os.ReadDir(q.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var indices []int
	for i := range q.capacity {
		indices = append(indices, i)
	}
	for _, e := range entries {
		var i int
		if _, err := fmt.Sscanf(e.Name(), placeName, &i); err == nil && i >= q.capacity && e.Name() == fmt.Sprintf(placeName, i) {
			indices = append(indices, i)
		}
	}
	slices.Sort(indices)
	return indices, nil
}

// readHolder finds the checkout of a holder from an older wk, which records only its directory.
func readHolder(path string) record {
	rec := readRecord(path)
	if rec.Checkout == "" && rec.Workspace != "" {
		rec.Checkout = checkoutOf(rec.Workspace)
	}
	return rec
}

func releaseAll(places []*place) {
	for _, p := range places {
		_ = p.release()
	}
}

func readRecord(path string) record {
	var rec record
	if data, err := os.ReadFile(path); err == nil {
		_ = decodeRecord(data, &rec)
	}
	return rec
}

// decodeRecord takes the first value of the file. A reader without the lock can see a record as it
// was and then the end of the longer one that noteCommand writes over it.
func decodeRecord(data []byte, rec *record) error {
	return json.NewDecoder(bytes.NewReader(data)).Decode(rec)
}

func (st waitState) interval(capacity int) time.Duration {
	if st.withinReach(capacity) {
		return 100 * time.Millisecond
	}
	return time.Second
}

var vmStatLine = regexp.MustCompile(`^Pages (free|inactive|speculative):\s+(\d+)\.?$`)
var vmStatPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

func vmStatFreeMB() (int, error) {
	out, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		return 0, fmt.Errorf("vm_stat: %w", err)
	}
	return parseVMStat(string(out))
}

func parseVMStat(out string) (int, error) {
	size := vmStatPageSize.FindStringSubmatch(out)
	if size == nil {
		return 0, errors.New("vm_stat: no page size in its output")
	}
	pageBytes, _ := strconv.ParseInt(size[1], 10, 64)
	var pages int64
	found := 0
	for _, line := range strings.Split(out, "\n") {
		if m := vmStatLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			n, _ := strconv.ParseInt(m[2], 10, 64)
			pages += n
			found++
		}
	}
	if found != 3 {
		return 0, errors.New("vm_stat: free, inactive or speculative pages missing from its output")
	}
	return int(pages * pageBytes / (1 << 20)), nil
}
