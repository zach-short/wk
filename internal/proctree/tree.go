// Package proctree knows which processes one run started, so that the run can end them and
// nothing else. A process is owned when it was seen as a child of an owned process that was still
// the same process, or when its environment carries the run's own mark.
package proctree

import (
	"slices"
	"strings"
	"syscall"
	"time"
)

// MarkEnv holds the marks of every run a process is inside, so that a nested run keeps the outer
// run's mark.
const MarkEnv = "WK_RUN_TREE"

// Process is one row of the kernel's process table. PID and Start together name it for good:
// macOS gives a PID out again, but not with the same start time.
type Process struct {
	PID, PPID, UID int
	Start          time.Time
	Name           string
	Zombie         bool
	// Traced means a debugger has attached, and PPID is then the debugger and not the parent.
	Traced bool
}

func (p Process) same(q Process) bool { return p.PID == q.PID && p.Start.Equal(q.Start) }

// Host is the process table and the two things a Tree does with it.
type Host interface {
	Processes() ([]Process, error)
	Environ(pid int) ([]string, error)
	Session(pid int) (int, error)
	Signal(pid int, sig syscall.Signal) error
}

// Tree is every process seen to belong to one run. It is not safe for concurrent use.
type Tree struct {
	host    Host
	root    int
	mark    string
	since   time.Time
	uid     int
	members map[int]Process
	looked  bool
	// session is the session of the run, or 0 where the caller's own session is it.
	session int
	// unmarked holds the processes whose environment was read and had no mark of this run.
	unmarked map[int]time.Time
}

// New follows the tree under root, a process the caller started and has not yet waited for.
func New(host Host, root int, mark string, uid int) *Tree {
	return &Tree{host: host, root: root, mark: mark, uid: uid, members: map[int]Process{}, unmarked: map[int]time.Time{}}
}

// Observe records the processes that belong to the tree now. A process that loses its parent
// stays owned once it has been seen. The first call alone says which process the root is, because
// the root's number names another process once the root has been waited for. When that call fails,
// the tree owns nothing.
func (t *Tree) Observe() error {
	first := !t.looked
	t.looked = true
	table, err := t.host.Processes()
	if err != nil {
		return err
	}
	live := byPID(table)
	if root, ok := live[t.root]; ok && first {
		t.since = root.Start
		t.members[t.root] = root
	}
	t.addChildren(table, live)
	return nil
}

// UseRootSession makes the root's session the run's, for a caller that is not inside the run.
func (t *Tree) UseRootSession() error {
	session, err := t.host.Session(t.root)
	if err != nil {
		return err
	}
	t.session = session
	return nil
}

func (t *Tree) addChildren(table []Process, live map[int]Process) {
	for added := true; added; {
		added = false
		for _, p := range table {
			if t.owns(p) || !t.childOfMember(p, live) {
				continue
			}
			t.members[p.PID] = p
			added = true
		}
	}
}

func (t *Tree) owns(p Process) bool {
	known, ok := t.members[p.PID]
	return ok && known.same(p)
}

// childOfMember leaves out a traced process: its debugger is shown as its parent.
func (t *Tree) childOfMember(p Process, live map[int]Process) bool {
	if p.Traced {
		return false
	}
	parent, ok := t.members[p.PPID]
	if !ok {
		return false
	}
	now, ok := live[p.PPID]
	return ok && now.same(parent) && !p.Start.Before(parent.Start)
}

// Adopt adds the processes that no Observe saw as a child of an owned one, which only the run's
// mark can show: one that lost its parent between two looks, and what runs under it. macOS does
// not give the environment of its own programs, so those are found by Observe alone.
func (t *Tree) Adopt() error {
	table, err := t.host.Processes()
	if err != nil {
		return err
	}
	live := byPID(table)
	for _, p := range table {
		if t.markedByThisRun(p, live) {
			t.members[p.PID] = p
		}
	}
	t.addChildren(table, live)
	return nil
}

// markedByThisRun takes a marked process that has no parent left, or that is in the run's session
// with no stranger above it.
func (t *Tree) markedByThisRun(p Process, live map[int]Process) bool {
	if p.UID != t.uid || t.since.IsZero() || p.Start.Before(t.since) || t.owns(p) {
		return false
	}
	if at, ok := t.unmarked[p.PID]; ok && at.Equal(p.Start) {
		return false
	}
	env, err := t.host.Environ(p.PID)
	if err != nil {
		return false
	}
	if !HasMark(env, t.mark) {
		t.unmarked[p.PID] = p.Start
		return false
	}
	return p.PPID == 1 || !t.Detached(p) && t.noStrangerAbove(p, live)
}

// noStrangerAbove walks up from p to an owned process, or to one that lost its parent. A process
// on that way that ran before the run, or that shows an environment without the mark, is not the
// run's: p is then something it made, such as a server's worker for a request of this run.
func (t *Tree) noStrangerAbove(p Process, live map[int]Process) bool {
	for range live {
		if p.PPID == 1 {
			return true
		}
		parent, ok := live[p.PPID]
		if !ok {
			return false
		}
		if t.owns(parent) {
			return true
		}
		if parent.Start.Before(t.since) {
			return false
		}
		// An empty environment is one that macOS hides.
		if env, err := t.host.Environ(parent.PID); err == nil && len(env) > 0 && !HasMark(env, t.mark) {
			return false
		}
		p = parent
	}
	return false
}

// Survivors is every owned process that still runs, apart from the root, oldest first.
func (t *Tree) Survivors() ([]Process, error) {
	return t.living(false)
}

func (t *Tree) living(withRoot bool) ([]Process, error) {
	table, err := t.host.Processes()
	if err != nil {
		return nil, err
	}
	var out []Process
	for _, p := range table {
		if t.owns(p) && !p.Zombie && (withRoot || p.PID != t.root) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Process) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return a.PID - b.PID
	})
	return out, nil
}

// Detached reports whether p started a session of its own, as a daemon does to outlive the
// command that started it. Such a process can serve other runs.
func (t *Tree) Detached(p Process) bool {
	run := t.session
	if run == 0 {
		own, err := t.host.Session(0)
		if err != nil {
			return true
		}
		run = own
	}
	theirs, err := t.host.Session(p.PID)
	return err != nil || theirs != run
}

// HasMark reports whether env places a process inside the run that owns mark.
func HasMark(env []string, mark string) bool {
	if mark == "" {
		return false
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, MarkEnv+"="); ok && slices.Contains(strings.Split(v, ","), mark) {
			return true
		}
	}
	return false
}

// AddMark gives env the mark of one more run.
func AddMark(env []string, mark string) []string {
	marks := []string{mark}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, MarkEnv+"="); ok {
			if v != "" {
				marks = append([]string{v}, mark)
			}
			continue
		}
		out = append(out, kv)
	}
	return append(out, MarkEnv+"="+strings.Join(marks, ","))
}

func byPID(table []Process) map[int]Process {
	m := make(map[int]Process, len(table))
	for _, p := range table {
		m[p.PID] = p
	}
	return m
}
