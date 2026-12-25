package slot

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	swiftOne   = "[slots.swift]\ncapacity = 1\n"
	swiftLimit = "[slots.swift]\ncapacity = 2\none_per_checkout = true\n"
)

func limitedFixture(t *testing.T, machineTOML, limits string) fixture {
	t.Helper()
	f := newFixture(t, machineTOML)
	writeFile(t, filepath.Join(f.home, checkoutLimitsFile), limits)
	return f
}

func (f fixture) checkout(name string) fixture {
	f.t.Helper()
	f.work = filepath.Join(f.work, name)
	if err := os.MkdirAll(f.work, 0o755); err != nil {
		f.t.Fatal(err)
	}
	return f
}

func (f fixture) waiter(name string, queued int) (*proc, string) {
	f.t.Helper()
	ran := f.path(name + ".ran")
	p := start(f.t, f.spec("swift"), "touch", ran)
	eventually(f.t, name+" to queue", func() bool { return len(f.tickets("swift")) == queued })
	return p, ran
}

func wantStderr(t *testing.T, p *proc, text string) {
	t.Helper()
	eventually(t, "stderr with "+text, func() bool { return strings.Contains(p.stderrText(), text) })
}

func TestLimitsReplaceCapacity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, limits, reason string
		capacity             int
		limited              bool
	}{
		{name: "listed", limits: swiftLimit, capacity: 2, limited: true},
		{name: "equal capacity", limits: "[slots.swift]\ncapacity = 1\none_per_checkout = true\n", capacity: 1, limited: true},
		{name: "empty", limits: "", capacity: 1},
		{name: "broken", limits: "[slots\n", capacity: 1, reason: "checkout-limits.conf"},
		{name: "unknown key", limits: swiftLimit + "colour = 1\n", capacity: 1, reason: "unknown keys: slots.swift.colour"},
		{name: "unknown class", limits: swiftLimit + "[slots.nope]\ncapacity = 2\none_per_checkout = true\n", capacity: 1, reason: "no such class"},
		{name: "lower capacity", limits: "[slots.swift]\ncapacity = 0\none_per_checkout = true\n", capacity: 1, reason: "or more"},
		{name: "no limit", limits: "[slots.swift]\ncapacity = 2\n", capacity: 1, reason: "one_per_checkout must be true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := limitedFixture(t, swiftOne, tc.limits)
			m, found, err := LoadMachine(f.home)
			if err != nil || !found {
				t.Fatalf("LoadMachine: found %v, %v", found, err)
			}
			got := m.Classes["swift"]
			if got.Capacity != tc.capacity || got.OnePerCheckout != tc.limited {
				t.Fatalf("class %+v, want capacity %d, limited %v", got, tc.capacity, tc.limited)
			}
			if (m.LimitsErr == nil) != (tc.reason == "") || m.LimitsErr != nil && !strings.Contains(m.LimitsErr.Error(), tc.reason) {
				t.Fatalf("LimitsErr %v, want %q", m.LimitsErr, tc.reason)
			}
		})
	}
}

func TestRunBrokenLimitsWarnsAndStaysSlotted(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, "[slots\n")
	code, stderr := runHere(t, f.spec("swift"), "true")
	if code != 0 || !strings.HasPrefix(stderr, "wk run: checkout limits not applied: ") || strings.Contains(stderr, "unslotted") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if got := f.logLines(errorsLog); len(got) != 1 {
		t.Fatalf("errors.log %q, want one line", got)
	}
	if got := f.logLines(runsLog); len(got) != 1 {
		t.Fatalf("runs.log %q, want the slotted run", got)
	}
	st, err := ReadStatus(f.home)
	if err != nil || st.Classes[0].Capacity != 1 || st.LimitsError == "" || !strings.Contains(st.Text(), "checkout limits not applied") {
		t.Fatalf("status %+v, %v", st, err)
	}
}

func TestOneCheckoutHoldsOnePlaceAndDoesNotBlockOthers(t *testing.T) {
	t.Parallel()
	for _, order := range []string{orderFIFO, orderAny} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			f := limitedFixture(t, "[slots]\norder = \""+order+"\"\n"+swiftOne, swiftLimit)
			a, b := f.checkout("a"), f.checkout("b")
			h, release := a.holder("swift", "holder")
			queued := 0
			if order == orderFIFO {
				queued = 1
			}
			second, ran := a.waiter("second", queued)
			wantStderr(t, second, "this checkout already holds a place")
			other := start(t, b.spec("swift"), "true")
			other.waitCode(0)
			if exists(ran) {
				t.Fatal("one checkout held two places")
			}
			release()
			h.waitCode(0)
			second.waitCode(0)
		})
	}
}

func TestBlockedWaiterKeepsItsQueuePosition(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, swiftLimit)
	a, b, c := f.checkout("a"), f.checkout("b"), f.checkout("c")
	ha, releaseA := a.holder("swift", "holder-a")
	hb, releaseB := b.holder("swift", "holder-b")
	order := f.path("order")
	record := func(from fixture, name string, queued int) *proc {
		p := start(t, from.spec("swift"), "sh", "-c", `echo "$2" >>"$1"`, "sh", order, name)
		eventually(t, name+" to queue", func() bool { return len(f.tickets("swift")) == queued })
		return p
	}
	blocked := record(a, "blocked", 1)
	later := record(c, "later", 2)
	releaseA()
	ha.waitCode(0)
	blocked.waitCode(0)
	later.waitCode(0)
	if got := readFile(t, order); got != "blocked\nlater\n" {
		t.Fatalf("run order %q, want the blocked waiter first once its checkout is free", got)
	}
	releaseB()
	hb.waitCode(0)
}

func TestASecondWaiterFromACheckoutDoesNotBlockOthers(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, swiftLimit)
	q := testQueue(t, f, "swift")
	first := enqueueFrom(t, q, "a")
	second := enqueueFrom(t, q, "a")
	other := enqueueFrom(t, q, "b")
	p, st, err := q.tryAdmit(second, record{Checkout: "a"})
	if err != nil || p != nil || !st.ownWaiting {
		t.Fatalf("second from a checkout: place %v, %+v, %v; want a wait behind the first", p, st.standing, err)
	}
	p, st, err = q.tryAdmit(other, record{Checkout: "b"})
	if err != nil || p == nil || st.ahead != 1 {
		t.Fatalf("other checkout: place %v, %d ahead, %v; want a place with one ahead", p, st.ahead, err)
	}
	defer func() { _ = p.release() }()
	p, _, err = q.tryAdmit(first, record{Checkout: "a"})
	if err != nil || p == nil {
		t.Fatalf("first from a checkout: place %v, %v", p, err)
	}
	_ = p.release()
}

func TestAWaiterFromAnOlderWKCountsAhead(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, "[slots.swift]\ncapacity = 1\n", "[slots.swift]\ncapacity = 1\none_per_checkout = true\n")
	q := testQueue(t, f, "swift")
	enqueueFrom(t, q, "")
	mine := enqueueFrom(t, q, "a")
	p, st, err := q.tryAdmit(mine, record{Checkout: "a"})
	if err != nil || p != nil || st.ahead != 1 || st.checkoutBlocked() {
		t.Fatalf("behind an older waiter: place %v, %+v, %v; want a plain wait with one ahead", p, st.standing, err)
	}
}

func enqueueFrom(t *testing.T, q queue, checkout string) *ticket {
	t.Helper()
	tk, err := q.enqueue(record{PID: os.Getpid(), Checkout: checkout})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tk.cancel)
	return tk
}

func TestAKilledHolderFreesItsCheckout(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, swiftLimit)
	h, _ := f.holder("swift", "holder")
	second, ran := f.waiter("second", 1)
	wantStderr(t, second, "this checkout already holds a place")
	if err := syscall.Kill(h.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	second.waitCode(0)
	if !exists(ran) {
		t.Fatal("the waiter's command did not run")
	}
}

func TestWithoutALimitOneCheckoutHoldsEveryPlace(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "[slots.swift]\ncapacity = 2\n")
	_, release1 := f.holder("swift", "h1")
	_, release2 := f.holder("swift", "h2")
	release1()
	release2()
}

func TestStatusShowsTheCapacityAndTheLimit(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, swiftLimit)
	st, err := ReadStatus(f.home)
	if err != nil {
		t.Fatal(err)
	}
	if cs := st.Classes[0]; cs.Capacity != 2 || len(cs.Places) != 2 || !cs.OnePerCheckout {
		t.Fatalf("class %+v, want two places, limited", cs)
	}
	if text := st.Text(); !strings.Contains(text, "swift: 2 places, at most one per checkout\n") {
		t.Fatalf("text %q", text)
	}
	if doc := mustStatusJSON(t, st); !strings.Contains(doc, `"one_per_checkout":true`) || !strings.Contains(doc, `"capacity":2`) {
		t.Fatalf("json %s", doc)
	}
}

func mustStatusJSON(t *testing.T, st Status) string {
	t.Helper()
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCheckoutOfIsTheWorktreeRoot(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, linked, plain := filepath.Join(root, "repo"), filepath.Join(root, "linked"), filepath.Join(root, "plain")
	writeFile(t, filepath.Join(repo, "sub", "file"), "x")
	writeFile(t, filepath.Join(plain, "file"), "x")
	for _, args := range [][]string{
		{"init", "-q"},
		{"commit", "-q", "--allow-empty", "-m", "first"},
		{"worktree", "add", "-q", "--detach", linked},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(repo, "sub"), link); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{
		repo: repo, filepath.Join(repo, "sub"): repo, link: repo, linked: linked, plain: plain,
	} {
		if got := checkoutRoot(dir); got != want {
			t.Errorf("checkoutRoot(%s) = %s, want %s", dir, got, want)
		}
	}
}
