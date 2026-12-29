package proctree

import (
	"encoding/binary"
	"errors"
	"slices"
	"syscall"
	"testing"
	"time"
)

type fakeHost struct {
	table    []Process
	env      map[int][]string
	sessions map[int]int
	signals  map[int][]syscall.Signal
	deaf     map[int]bool
}

func (h *fakeHost) Processes() ([]Process, error)     { return slices.Clone(h.table), nil }
func (h *fakeHost) Environ(pid int) ([]string, error) { return h.env[pid], nil }

func (h *fakeHost) Session(pid int) (int, error) {
	if s, ok := h.sessions[pid]; ok {
		return s, nil
	}
	return 1, nil
}

func (h *fakeHost) Signal(pid int, sig syscall.Signal) error {
	h.signals[pid] = append(h.signals[pid], sig)
	if sig == syscall.SIGKILL || !h.deaf[pid] {
		h.table = slices.DeleteFunc(h.table, func(p Process) bool { return p.PID == pid })
	}
	return nil
}

var epoch = time.Unix(1_000_000, 0)

func proc(pid, ppid, second int) Process {
	return Process{PID: pid, PPID: ppid, UID: 501, Start: epoch.Add(time.Duration(second) * time.Second)}
}

func newHost(table ...Process) *fakeHost {
	return &fakeHost{table: table, env: map[int][]string{}, sessions: map[int]int{},
		signals: map[int][]syscall.Signal{}, deaf: map[int]bool{}}
}

const root = 10

func observed(t *testing.T, h *fakeHost) *Tree {
	t.Helper()
	tree := New(h, root, "m1", 501)
	if err := tree.Observe(); err != nil {
		t.Fatal(err)
	}
	return tree
}

func survivors(t *testing.T, tree *Tree) []int {
	t.Helper()
	list, err := tree.Survivors()
	if err != nil {
		t.Fatal(err)
	}
	pids := []int{}
	for _, p := range list {
		pids = append(pids, p.PID)
	}
	return pids
}

func TestDescendantsAreOwnedWhateverTheTableOrder(t *testing.T) {
	h := newHost(proc(12, 11, 2), proc(11, root, 1), proc(root, 2, 0), proc(20, 2, 3))
	tree := observed(t, h)
	if got := survivors(t, tree); !slices.Equal(got, []int{11, 12}) {
		t.Fatalf("owned %v", got)
	}
}

func TestAProcessStaysOwnedAfterItsParentIsGone(t *testing.T) {
	h := newHost(proc(root, 2, 0), proc(11, root, 1), proc(12, 11, 2))
	tree := observed(t, h)
	h.table = []Process{proc(12, 1, 2)}
	if got := survivors(t, tree); !slices.Equal(got, []int{12}) {
		t.Fatalf("owned %v", got)
	}
}

func TestANumberGivenAgainIsNotOwnedAndNeitherAreItsChildren(t *testing.T) {
	h := newHost(proc(root, 2, 0), proc(11, root, 1))
	tree := observed(t, h)
	h.table = []Process{proc(root, 2, 0), proc(11, 2, 50), proc(13, 11, 51)}
	if err := tree.Observe(); err != nil {
		t.Fatal(err)
	}
	if got := survivors(t, tree); len(got) != 0 {
		t.Fatalf("owned %v", got)
	}
}

func TestAnOrphanIsAdoptedOnlyWithThisRunsMark(t *testing.T) {
	h := newHost(proc(root, 2, 5))
	tree := observed(t, h)
	early, stranger, other := proc(30, 1, 1), proc(31, 1, 6), proc(33, 1, 6)
	other.UID = 0
	h.table = []Process{early, stranger, proc(32, 1, 6), other}
	mine := []string{MarkEnv + "=outer,m1"}
	h.env = map[int][]string{30: mine, 31: {MarkEnv + "=m2"}, 32: mine, 33: mine}
	if err := tree.Adopt(); err != nil {
		t.Fatal(err)
	}
	if got := survivors(t, tree); !slices.Equal(got, []int{32}) {
		t.Fatalf("owned %v", got)
	}
}

func TestEndKillsOnlyWhatDoesNotStopAndSparesDetached(t *testing.T) {
	h := newHost(proc(root, 2, 0), proc(11, root, 1), proc(12, root, 2), proc(13, root, 3), proc(20, 2, 3))
	h.deaf[12], h.sessions[13] = true, 13
	tree := observed(t, h)
	ending, err := tree.End(Choice{}, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ending.Stopped) != 1 || len(ending.Killed) != 1 || len(ending.Left) != 0 {
		t.Fatalf("ending %+v", ending)
	}
	want := map[int][]syscall.Signal{11: {syscall.SIGTERM}, 12: {syscall.SIGTERM, syscall.SIGKILL}}
	for pid, sent := range h.signals {
		if !slices.Equal(sent, want[pid]) {
			t.Fatalf("pid %d got %v", pid, sent)
		}
	}
	if got := survivors(t, tree); !slices.Equal(got, []int{13}) {
		t.Fatalf("left %v", got)
	}
}

func TestAddMarkKeepsTheOuterRunsMark(t *testing.T) {
	env := AddMark(AddMark([]string{"A=1"}, "outer"), "inner")
	if !HasMark(env, "outer") || !HasMark(env, "inner") || HasMark(env, "out") || len(env) != 2 {
		t.Fatalf("env %v", env)
	}
}

func TestParseArgsGivesTheEnvironment(t *testing.T) {
	raw := binary.NativeEndian.AppendUint32(nil, 2)
	raw = append(raw, "/bin/x\x00\x00\x00x\x00\x00A=1\x00B=2\x00\x00junk"...)
	env, err := parseArgs(raw)
	if err != nil || !slices.Equal(env, []string{"A=1", "B=2"}) {
		t.Fatalf("env %q, %v", env, err)
	}
	if _, err := parseArgs(raw[:3]); err == nil {
		t.Fatal("parsed a cut record")
	}
}

func TestATracedProcessIsNotTakenForAChildOfItsDebugger(t *testing.T) {
	h := newHost(proc(root, 2, 0), proc(11, root, 1))
	tree := observed(t, h)
	attached := proc(40, 11, 2)
	attached.Traced = true
	h.table = append(h.table, attached)
	if err := tree.Observe(); err != nil {
		t.Fatal(err)
	}
	h.table = []Process{proc(root, 2, 0), proc(11, root, 1), proc(40, 2, 2)}
	if got := survivors(t, tree); !slices.Equal(got, []int{11}) {
		t.Fatalf("owned %v", got)
	}
}

func TestWhatRunsUnderAnAdoptedOrphanIsOwned(t *testing.T) {
	h := newHost(proc(root, 2, 5))
	tree := observed(t, h)
	h.table = []Process{proc(31, 30, 7), proc(30, 1, 6)}
	h.env = map[int][]string{30: {MarkEnv + "=m1"}}
	if err := tree.Adopt(); err != nil {
		t.Fatal(err)
	}
	if got := survivors(t, tree); !slices.Equal(got, []int{30, 31}) {
		t.Fatalf("owned %v", got)
	}
}

// A server can be older than the run or newer, and macOS can show its environment or hide it.
func TestAServersWorkerForTheRunIsNotAdopted(t *testing.T) {
	marked := []string{MarkEnv + "=m1"}
	for name, server := range map[string]struct {
		at  int
		env []string
	}{
		"older":             {at: 1},
		"newer and visible": {at: 6, env: []string{"PATH=/bin"}},
		"newer and hidden":  {at: 6},
	} {
		h := newHost(proc(root, 2, 5))
		tree := observed(t, h)
		h.table = []Process{proc(30, 1, server.at), proc(31, 30, 7)}
		h.env = map[int][]string{30: server.env, 31: marked}
		if err := tree.Adopt(); err != nil {
			t.Fatal(err)
		}
		if got := survivors(t, tree); len(got) != 0 {
			t.Fatalf("%s: owned %v", name, got)
		}
	}
}

func TestARecordedSessionCountsForACallerOutsideTheRun(t *testing.T) {
	h := newHost(proc(root, 1, 0), proc(11, root, 1), proc(12, root, 1))
	h.sessions = map[int]int{0: 9, root: root, 11: 5, 12: 12}
	tree := observed(t, h)
	tree.UseSession(5)
	if _, err := tree.End(Choice{Root: true}, time.Second, nil); err != nil {
		t.Fatal(err)
	}
	if len(h.signals[root]) != 1 || len(h.signals[11]) != 1 || len(h.signals[12]) != 0 {
		t.Fatalf("signals %v", h.signals)
	}
}

type failsOnce struct {
	*fakeHost
	failed bool
}

func (h *failsOnce) Processes() ([]Process, error) {
	if !h.failed {
		h.failed = true
		return nil, errors.New("no table")
	}
	return h.fakeHost.Processes()
}

func TestATreeThatCouldNotSeeItsRootAtFirstOwnsNothing(t *testing.T) {
	h := &failsOnce{fakeHost: newHost(proc(root, 2, 50), proc(11, root, 51))}
	tree := New(h, root, "m1", 501)
	if err := tree.Observe(); err == nil {
		t.Fatal("no error")
	}
	if err := tree.Observe(); err != nil {
		t.Fatal(err)
	}
	if got := survivors(t, tree); len(got) != 0 {
		t.Fatalf("owned %v", got)
	}
}
