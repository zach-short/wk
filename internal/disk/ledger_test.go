package disk

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/testrepo"
)

// appEnv makes the test binary act as an app that starts, says so and waits.
const appEnv = "WK_TEST_APP"

func TestMain(m *testing.M) {
	if os.Getenv(appEnv) != "" {
		_, _ = os.Stdout.WriteString("r")
		time.Sleep(time.Minute)
		return
	}
	testrepo.Isolate()
	os.Exit(m.Run())
}

const testConfig = `floor_mb = 10000
resume_mb = 16000
outside_mb = 2000
default_mb = 1000

[classes.heavy]
reserve_mb = 4000

[classes.phone]
reserve_mb = 8000
set_aside = true
`

type volume struct{ mb atomic.Int64 }

func (v *volume) free() (int, error) { return int(v.mb.Load()), nil }

func testLedger(t *testing.T, config string, freeMB int) (*Ledger, *volume) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, configFile), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, found, err := Load(home)
	if err != nil || !found {
		t.Fatalf("Load: found %v, %v", found, err)
	}
	v := &volume{}
	v.mb.Store(int64(freeMB))
	return NewLedger(cfg, v.free), v
}

func mustReserve(t *testing.T, l *Ledger, class string, need int) *Reservation {
	t.Helper()
	r, st, err := l.Reserve(Job{Class: class, NeedMB: need, Workspace: "/work", Command: "job"})
	if err != nil {
		t.Fatal(err)
	}
	if r == nil {
		t.Fatalf("refused: %s", st.Why(need))
	}
	t.Cleanup(func() { _ = r.Release() })
	return r
}

func mustRefuse(t *testing.T, l *Ledger, class string, need int) State {
	t.Helper()
	r, st, err := l.Reserve(Job{Class: class, NeedMB: need, Workspace: "/work", Command: "job"})
	if err != nil {
		t.Fatal(err)
	}
	if r != nil {
		_ = r.Release()
		t.Fatalf("admitted %d MB of %s with %+v", need, class, st)
	}
	return st
}

// TestConcurrentStartsNeverOverclaim starts 24 jobs at the same moment where the space fits two.
// Each reads the same free space, so a check without the shared ledger would admit all 24.
func TestConcurrentStartsNeverOverclaim(t *testing.T) {
	t.Parallel()
	// 10000 floor + 2000 outside + 8000 set aside + 2 x 4000 = 28000.
	l, _ := testLedger(t, testConfig, 28000)
	var admitted atomic.Int64
	var wg sync.WaitGroup
	begin := make(chan struct{})
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-begin
			r, _, err := l.Reserve(Job{Class: "heavy", NeedMB: 4000, Workspace: "/work", Command: "job"})
			if err != nil {
				t.Error(err)
			}
			if r != nil {
				admitted.Add(1)
				t.Cleanup(func() { _ = r.Release() })
			}
		}()
	}
	close(begin)
	wg.Wait()
	if n := admitted.Load(); n != 2 {
		t.Fatalf("%d jobs admitted, want exactly 2", n)
	}
}

func TestPhoneBuildStartsWhenOrdinaryJobsCannot(t *testing.T) {
	t.Parallel()
	l, v := testLedger(t, testConfig, 24000)
	mustReserve(t, l, "heavy", 4000)
	if st := mustRefuse(t, l, "heavy", 4000); st.SetAsideMB != 8000 || !st.Held {
		t.Fatalf("state %+v, want 8000 MB set aside and the gate shut", st)
	}
	phone := mustReserve(t, l, "phone", 8000)
	mustRefuse(t, l, "phone", 8000)
	if err := phone.Release(); err != nil {
		t.Fatal(err)
	}
	v.mb.Store(21000)
	mustRefuse(t, l, "phone", 8000)
}

// TestGateDoesNotFlap moves free space up and down inside the band between the floor and
// resume_mb. A gate with one threshold would start and stop jobs on every swing.
func TestGateDoesNotFlap(t *testing.T) {
	t.Parallel()
	l, v := testLedger(t, "floor_mb = 10000\nresume_mb = 16000\ndefault_mb = 1000\n", 20000)
	open, changes := true, 0
	for _, mb := range []int{20000, 12000, 10900, 11200, 10800, 12500, 10900, 15900, 11000, 15999, 16000, 12000, 11500, 11000, 14000} {
		v.mb.Store(int64(mb))
		r, _, err := l.Reserve(Job{NeedMB: 1000, Workspace: "/work", Command: "job"})
		if err != nil {
			t.Fatal(err)
		}
		if ok := r != nil; ok != open {
			open = ok
			changes++
		}
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
	}
	if changes != 2 || !open {
		t.Fatalf("the gate changed %d times and ended open=%v, want one shut and one open", changes, open)
	}
}

func TestOutsizedJobDoesNotShutTheGate(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 30000)
	if st := mustRefuse(t, l, "heavy", 15000); st.Held {
		t.Fatalf("a 15000 MB request shut the gate: %+v", st)
	}
	mustReserve(t, l, "heavy", 4000)
}

func TestReleasedAndDeadClaimsGiveTheSpaceBack(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	r := mustReserve(t, l, "heavy", 4000)
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(); err != nil {
		t.Fatalf("a second release: %v", err)
	}
	dead := mustReserve(t, l, "heavy", 4000)
	// A killed process loses its lock and leaves its file.
	if err := dead.lock.Release(); err != nil {
		t.Fatal(err)
	}
	dead.lock = nil
	mustReserve(t, l, "heavy", 4000)
	if exists(dead.path) {
		t.Fatal("the dead claim's file is still there")
	}
}

// TestClaimOutlivesAKilledHolder covers wk run killed alone: its lock is gone, but its command
// still writes, so its space must stay claimed until the command ends too.
func TestClaimOutlivesAKilledHolder(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	r := mustReserve(t, l, "heavy", 4000)
	if err := r.SetChild(child.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := r.lock.Release(); err != nil {
		t.Fatal(err)
	}
	r.lock = nil
	mustRefuse(t, l, "heavy", 4000)
	_ = child.Process.Kill()
	_ = child.Wait()
	if err := l.setHeld(false); err != nil {
		t.Fatal(err)
	}
	mustReserve(t, l, "heavy", 4000)
}

// TestReusedPIDIsNotTheOwner gives a claim this process's pid with another start time, which is
// what a reused pid looks like.
func TestReusedPIDIsNotTheOwner(t *testing.T) {
	t.Parallel()
	me, ok := OwnerOf(os.Getpid())
	if !ok || !me.Alive() {
		t.Fatalf("this process: %+v, found %v", me, ok)
	}
	reused := Owner{PID: me.PID, Start: me.Start.Add(-time.Hour)}
	if reused.Alive() {
		t.Fatal("a process with the same pid and another start time counts as the owner")
	}
	l, _ := testLedger(t, testConfig, 24000)
	id, _, err := l.Hold(reused, "heavy", 4000, "gone")
	if err != nil || id == "" {
		t.Fatalf("Hold: %q, %v", id, err)
	}
	mustReserve(t, l, "heavy", 4000)
}

func TestHoldLastsAsLongAsItsProcess(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	outside := exec.Command("sleep", "60")
	if err := outside.Start(); err != nil {
		t.Fatal(err)
	}
	o, _ := OwnerOf(outside.Process.Pid)
	id, _, err := l.Hold(o, "", 4000, "a job wk did not start")
	if err != nil || id == "" {
		t.Fatalf("Hold: %q, %v", id, err)
	}
	mustRefuse(t, l, "heavy", 4000)
	_ = outside.Process.Kill()
	_ = outside.Wait()
	if _, _, live, err := l.Status("heavy", 4000); err != nil || len(live) != 0 {
		t.Fatalf("live claims %v, %v; want none after the process ended", live, err)
	}
	run := mustReserve(t, l, "phone", 8000)
	if err := l.Drop(run.rec.ID); err == nil {
		t.Fatal("Drop took a claim away from a live wk run")
	}
}

func TestStatusChangesNothing(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 12000)
	if ok, st, _, err := l.Status("heavy", 4000); ok || err != nil || !st.Held {
		t.Fatalf("Status: %v %+v %v", ok, st, err)
	}
	if l.held() {
		t.Fatal("a status read shut the gate")
	}
}

func TestLoadRefusesABandThatFlaps(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"resume too low":     "floor_mb = 100\nresume_mb = 150\n[classes.heavy]\nreserve_mb = 51\n",
		"unknown key":        "floor_mbb = 1\n",
		"relative protect":   "protect = [\"a\"]\n",
		"scratch by halves":  "[scratch]\npath = \"/Volumes/x\"\n",
		"set aside of zero":  "[classes.phone]\nset_aside = true\n",
		"negative reserve":   "[classes.heavy]\nreserve_mb = -1\n",
		"relative disk path": "path = \"here\"\n",
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, configFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, found, err := Load(home); err == nil || !found {
			t.Errorf("%s: loaded (found %v)", name, found)
		}
	}
}

func TestScratchMissingOrWrongVolume(t *testing.T) {
	t.Parallel()
	here := t.TempDir()
	id, err := VolumeUUID(here)
	if err != nil || len(id) != 36 {
		t.Fatalf("VolumeUUID: %q, %v", id, err)
	}
	if err := (Scratch{Path: here, VolumeUUID: id}).Check(); err != nil {
		t.Fatal(err)
	}
	// An ordinary folder left at the mount point is on the internal volume.
	for _, s := range []Scratch{{here, strings.Repeat("0", 36)}, {filepath.Join(here, "gone"), id}} {
		if err := s.Check(); err == nil || !strings.Contains(err.Error(), "scratch volume is not there") {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

func TestWrittenCountsFallsOnly(t *testing.T) {
	t.Parallel()
	at := time.Unix(1000, 0)
	mb, span := written([]sample{{at, 100}, {at.Add(time.Minute), 60}, {at.Add(2 * time.Minute), 90}, {at.Add(3 * time.Minute), 80}})
	if mb != 50 || span != 3*time.Minute {
		t.Fatalf("written %d over %v, want 50 over 3m", mb, span)
	}
}

func TestGoCacheEvictsOnlyIdleEntries(t *testing.T) {
	t.Parallel()
	dir, now := t.TempDir(), time.Now()
	write := func(rel string, size int, age time.Duration) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, idle := write("00/"+strings.Repeat("a", 64)+"-d", 1<<20, 9*time.Hour), write("01/"+strings.Repeat("b", 64)+"-d", 1<<20, 5*time.Hour)
	used, other := write("ff/"+strings.Repeat("c", 64)+"-d", 3<<20, time.Minute), write("ff/notes.txt", 1<<20, 99*time.Hour)
	if n, err := trimGoCache(dir, 1, now); n != 0 || err != nil || !exists(old) {
		t.Fatalf("a folder with no go README was trimmed: %d, %v", n, err)
	}
	readme := "This directory holds cached build artifacts from the Go build system.\n"
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte(readme), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := trimGoCache(dir, 4, now)
	if err != nil || n != 1<<20 || exists(old) || !exists(idle) {
		t.Fatalf("freed %d, %v; oldest there %v, next there %v", n, err, exists(old), exists(idle))
	}
	if n, err = trimGoCache(dir, 1, now.Add(goTrimEvery+time.Second)); err != nil || exists(idle) || !exists(used) || !exists(other) {
		t.Fatalf("freed %d, %v; in use there %v, other file there %v", n, err, exists(used), exists(other))
	}
	if got := GoCacheOf([]string{"env", "-i", "GOCACHE=/a", "go"}, []string{"GOCACHE=/b"}); got != "/a" {
		t.Fatalf("GoCacheOf %q, want the command's own", got)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// TestDamagedClaimCountsAsTheLargest has the record of a live job cut off, as a full disk can leave
// it. Counting nothing would let the others in, and so would an error, which admits without a claim.
func TestDamagedClaimCountsAsTheLargest(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	r := mustReserve(t, l, "heavy", 1000)
	if err := os.WriteFile(r.path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := mustRefuse(t, l, "heavy", 4000); st.ReservedMB != 8000 {
		t.Fatalf("%d MB reserved, want the largest class's 8000", st.ReservedMB)
	}
	if _, ok, _ := flock.TryTake(r.path, true); ok {
		t.Fatal("the count took the live claim's lock")
	}
}

// TestSetChildNeverShortensTheRecord: a write that cuts the file first loses the claim on a full disk.
func TestSetChildNeverShortensTheRecord(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	r := mustReserve(t, l, "heavy", 4000)
	before, _ := os.Stat(r.path)
	if err := r.SetChild(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(r.path)
	rec, err := readRecord(r.path)
	if err != nil || rec.Child == nil || before.Size() != after.Size() {
		t.Fatalf("record %+v, %v; %d bytes became %d", rec, err, before.Size(), after.Size())
	}
}

// TestFullDiskRefuses takes away the right to write, with the error a full disk gives, after the
// gate had been open. Before the fix every job started without a claim then.
func TestFullDiskRefuses(t *testing.T) {
	t.Parallel()
	l, v := testLedger(t, testConfig, 0)
	v.mb.Store(0)
	if err := os.MkdirAll(l.cfg.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The gate reads as open, and writing the held file fails.
	if err := os.Symlink(filepath.Join(l.cfg.Dir, "no", "such"), l.heldPath()); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, l, "heavy", 4000)
	st := State{}
	if err := l.fullIsRefusal(&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, &st); err != nil || !st.Full {
		t.Fatalf("no space left: %v, %+v; want a refusal", err, st)
	}
	if err := l.fullIsRefusal(os.ErrPermission, &st); err == nil {
		t.Fatal("another fault was turned into an endless wait")
	}
}

func TestSpareFileMakesRoom(t *testing.T) {
	t.Parallel()
	l, v := testLedger(t, testConfig, 50000)
	mustReserve(t, l, "heavy", 4000)
	if fi, err := os.Stat(l.sparePath()); err != nil || fi.Size() != spareMB<<20 {
		t.Fatalf("spare file: %v, %v", fi, err)
	}
	v.mb.Store(3)
	l.makeRoom()
	if exists(l.sparePath()) {
		t.Fatal("the spare file is still there on a full disk")
	}
}

func TestSharedGoCacheIsNotTrimmedUnderAnotherJob(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig+"[go_cache]\nmax_mb = 1\n", 90000)
	dir := filepath.Join(t.TempDir(), "gocache")
	entry := makeGoCache(t, dir, 2<<20, 9*time.Hour)
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	r, _, err := l.Reserve(Job{Class: "heavy", NeedMB: 4000, GoCache: dir})
	if err != nil {
		t.Fatal(err)
	}
	r.rec.Holder, _ = OwnerOf(other.Process.Pid)
	if err := writePadded(r.path, r.rec, 0); err != nil {
		t.Fatal(err)
	}
	if n, err := l.BoundGoCache(dir, time.Now()); n != 0 || err != nil || !exists(entry) {
		t.Fatalf("freed %d, %v", n, err)
	}
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if n, err := l.BoundGoCache(dir, time.Now()); n != 2<<20 || err != nil {
		t.Fatalf("freed %d, %v once the other job had ended", n, err)
	}
}

func makeGoCache(t *testing.T, dir string, size int, age time.Duration) (entry string) {
	t.Helper()
	for _, d := range []string{"00", "ff"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	entry = filepath.Join(dir, "00", strings.Repeat("a", 64)+"-d")
	readme := "This directory holds cached build artifacts from the Go build system.\n"
	for path, data := range map[string][]byte{entry: make([]byte, size), filepath.Join(dir, "README"): []byte(readme)} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Now().Add(-age), time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	return entry
}

// TestInnerJobsShareTheOuterClaim stands for a script under wk run that starts many jobs at once.
// The one that lets the script go on is always admitted; the rest pass the gate like any other.
func TestInnerJobsShareTheOuterClaim(t *testing.T) {
	t.Parallel()
	l, v := testLedger(t, testConfig, 90000)
	outer := mustReserve(t, l, "heavy", 1000)
	script, _ := OwnerOf(os.Getppid()) // an ancestor of this process holds the outer claim
	outer.rec.Holder = script
	if err := writePadded(outer.path, outer.rec, 0); err != nil {
		t.Fatal(err)
	}
	v.mb.Store(11000)
	first := mustReserve(t, l, "heavy", 4000)
	if first.rec.DrawnMB != 1000 || first.rec.MB != 3000 {
		t.Fatalf("drew %d and claimed %d, want 1000 of the outer claim and 3000 more", first.rec.DrawnMB, first.rec.MB)
	}
	for range 5 {
		mustRefuse(t, l, "heavy", 4000)
	}
	v.mb.Store(90000)
	if second := mustReserve(t, l, "heavy", 4000); second.rec.DrawnMB != 0 || second.rec.MB != 4000 {
		t.Fatalf("the outer claim was given away twice: %+v", second.rec)
	}
	if err := outer.Release(); err != nil {
		t.Fatal(err)
	}
	if _, st, _, err := l.Status("heavy", 1); err != nil || st.ReservedMB != 8000 {
		t.Fatalf("%d MB reserved, %v; want both inner jobs in full once the outer claim is gone", st.ReservedMB, err)
	}
}

func TestReusedPIDIsNoOuterClaim(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	r := mustReserve(t, l, "heavy", 4000)
	parent, _ := OwnerOf(os.Getppid())
	r.rec.Holder = Owner{PID: parent.PID, Start: parent.Start.Add(-time.Hour)}
	if err := writePadded(r.path, r.rec, 0); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, l, "heavy", 4000)
}

func TestTruePathDoesNotBlockOnAPipe(t *testing.T) {
	t.Parallel()
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _, _ = truePath(pipe); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("truePath still waits for a writer")
	}
}

func TestGoCacheStaysWithAnUnreadableClaim(t *testing.T) {
	l, _ := testLedger(t, testConfig+"[go_cache]\nmax_mb = 1\n", 50000)
	dir := physical(t.TempDir())
	entry := makeGoCache(t, dir, 2<<20, 9*time.Hour)
	r, _, err := l.Reserve(Job{Class: "heavy", NeedMB: 4000, GoCache: dir})
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	defer func() { _ = r.Release() }()
	if err := os.WriteFile(r.path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := l.BoundGoCache(dir, time.Now()); n != 0 || err != nil || !exists(entry) {
		t.Fatalf("freed %d, %v", n, err)
	}
}

func TestReportNamesAHalfDoneDelete(t *testing.T) {
	l, _ := testLedger(t, testConfig, 50000)
	c := NewCleaner(l)
	trash := filepath.Join(t.TempDir(), ".wk-trash-p-1")
	if err := errorsJoin(os.MkdirAll(filepath.Join(l.cfg.Dir, "applied"), 0o755), os.Mkdir(trash, 0o755),
		c.log("p", entryLine{N: 1, Step: stepMoving, Path: "/gone", Trash: trash}),
		c.log("p", entryLine{N: 1, Step: stepErasing, Path: "/gone", Trash: trash})); err != nil {
		t.Fatal(err)
	}
	r, err := l.Report(time.Now())
	if err != nil || len(r.Unfinished) != 1 {
		t.Fatalf("trash there %v, report names %v as unfinished, %v; want [p]", exists(trash), r.Unfinished, err)
	}
}

func TestCutSampleDoesNotStopTheRate(t *testing.T) {
	for name, first := range map[string]string{"cut line": "17672", "clock a day ahead": "ahead"} {
		l, _ := testLedger(t, testConfig, 50000)
		now := time.Now()
		if err := os.MkdirAll(l.cfg.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if first == "ahead" {
			if err := l.note(90000, now.Add(20*time.Hour)); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(l.samplesPath(), []byte(first), 0o644); err != nil {
			t.Fatal(err)
		}
		for i := range 121 {
			at := now.Add(time.Duration(i-120) * time.Minute)
			if err := errorsJoin(os.Chtimes(l.samplesPath(), at.Add(-time.Minute), at.Add(-time.Minute)), l.note(90000-20*i, at)); err != nil {
				t.Fatal(err)
			}
		}
		if r, err := l.Report(now); err != nil || r.WriteMBh != 1200 {
			t.Errorf("%s: %d MB an hour over %.1f h, %v; want 1200", name, r.WriteMBh, r.SampleSpan, err)
		}
	}
}

func TestSamplesGoOnAfterAClockThatWasAhead(t *testing.T) {
	l, _ := testLedger(t, testConfig, 50000)
	now := time.Now()
	if err := errorsJoin(os.MkdirAll(l.cfg.Dir, 0o755), l.note(90000, now.Add(20*time.Hour)),
		os.Chtimes(l.samplesPath(), now.Add(20*time.Hour), now.Add(20*time.Hour)), l.note(80000, now)); err != nil {
		t.Fatal(err)
	}
	if got := l.samples(now.Add(-time.Hour), now); len(got) != 1 || got[0].mb != 80000 {
		t.Fatalf("got %v, want the one reading of 80000", got)
	}
}

func TestAReadingCutInItsNumberIsNotRead(t *testing.T) {
	l, _ := testLedger(t, testConfig, 50000)
	now := time.Now()
	cut := fmt.Sprintf("%d\t9", now.Add(-time.Minute).Unix())
	if err := errorsJoin(os.MkdirAll(l.cfg.Dir, 0o755), os.WriteFile(l.samplesPath(), []byte(cut), 0o644),
		os.Chtimes(l.samplesPath(), now.Add(-time.Minute), now.Add(-time.Minute)), l.note(80000, now)); err != nil {
		t.Fatal(err)
	}
	if got := l.samples(now.Add(-time.Hour), now); len(got) != 1 || got[0].mb != 80000 {
		t.Fatalf("got %v, want the one reading of 80000", got)
	}
}
