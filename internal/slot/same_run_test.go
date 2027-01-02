package slot

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

// sameRunFixture is a cache fixture whose command records each start and then waits for release.
type sameRunFixture struct {
	cacheFixture
	started, released string
}

func newSameRunFixture(t *testing.T) sameRunFixture {
	t.Helper()
	f := newCacheFixture(t, cacheSlotsTOML)
	return sameRunFixture{cacheFixture: f, started: f.counter, released: filepath.Join(f.repo.Root, "released")}
}

func (f sameRunFixture) held(code string) []string {
	return []string{"sh", "-e", "-c", "echo ran >> '" + f.started + "'; while [ ! -e '" + f.released + "' ]; do sleep 0.02; done; exit " + code}
}

func (f sameRunFixture) start(env []string, argv ...string) *proc {
	f.t.Helper()
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		f.t.Setenv(name, value)
	}
	return start(f.t, spec{Class: "check", Dir: f.repo.Repo, Home: f.repo.Home}, argv...)
}

func (f sameRunFixture) leader(code string) *proc {
	f.t.Helper()
	p := f.start(nil, f.held(code)...)
	eventually(f.t, "the first run to start", func() bool { return f.ran() == 1 })
	return p
}

func (f sameRunFixture) waiter(code string) *proc {
	f.t.Helper()
	p := f.start(nil, f.held(code)...)
	eventually(f.t, "a run to wait for the first", func() bool {
		return strings.Contains(p.stderrText(), "waiting for another run of the same command")
	})
	return p
}

func (f sameRunFixture) path(name string) string { return filepath.Join(f.repo.Root, name) }

func (f sameRunFixture) release() { writeFile(f.t, f.released, "") }

func (f sameRunFixture) log() []string {
	f.t.Helper()
	lines, err := readLines(filepath.Join(f.repo.Home, "slots", runsLog))
	if err != nil {
		f.t.Fatal(err)
	}
	return lines
}

func TestIdenticalRunsShareOnePass(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second, third := f.waiter("0"), f.waiter("0")
	f.release()
	for _, p := range []*proc{first, second, third} {
		p.waitCode(0)
	}
	if n := f.ran(); n != 1 {
		t.Fatalf("the command ran %d times, want 1", n)
	}
	hits := 0
	for _, line := range f.log() {
		if strings.Contains(line, "\tcached=1\t") && strings.Contains(line, "\tblocked=same-run:") {
			hits++
		}
	}
	if hits != 2 {
		t.Fatalf("runs.log %q, want 2 hits that name the wait for the same run", f.log())
	}
	if left, _ := filepath.Glob(filepath.Join(f.repo.Home, "demo", cacheDir, "*.lock")); len(left) != 0 {
		t.Fatalf("lock files left: %v", left)
	}
}

func TestAFailureAnswersForNobody(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("3")
	second, third := f.waiter("3"), f.waiter("3")
	f.release()
	for _, p := range []*proc{first, second, third} {
		p.waitCode(3)
	}
	if n := f.ran(); n != 3 || len(f.entries()) != 0 {
		t.Fatalf("the command ran %d times with %d entries, want 3 runs and no entry", n, len(f.entries()))
	}
}

func TestRunsThatWaitedForAFailureThenRunTogether(t *testing.T) {
	f := newSameRunFixture(t)
	both := f.path("both")
	argv := []string{"sh", "-e", "-c", "echo ran >> '" + f.started + "'; if mkdir '" + f.path("first") + "' 2>/dev/null; then " +
		"while [ ! -e '" + f.released + "' ]; do sleep 0.02; done; exit 3; fi; while [ ! -e '" + both + "' ]; do sleep 0.02; done"}
	first := f.start(nil, argv...)
	eventually(t, "the first run to start", func() bool { return f.ran() == 1 })
	var waiters []*proc
	for range 2 {
		p := f.start(nil, argv...)
		eventually(t, "a run to wait for the first", func() bool { return strings.Contains(p.stderrText(), "waiting for another run") })
		waiters = append(waiters, p)
	}
	f.release()
	first.waitCode(3)
	eventually(t, "both runs that waited to run at the same time", func() bool { return f.ran() == 3 })
	writeFile(t, both, "")
	for _, p := range waiters {
		p.waitCode(0)
	}
}

func TestAWaiterReadsItsFilesAgainBeforeItTakesAPass(t *testing.T) {
	f := newSameRunFixture(t)
	f.release()
	f.run(nil, f.held("0")...)
	entry := f.entries()[0]
	pass := readFile(t, entry)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	other, ok, err := flock.TryTake(strings.TrimSuffix(entry, ".json")+".lock", true)
	if err != nil || !ok {
		t.Fatalf("the test could not stand in for the first run: %t, %v", ok, err)
	}
	second := f.waiter("0")
	writeFile(t, entry, pass)
	f.repo.Write(t, "web/page.ts", "export const page = 2;\n")
	if err := other.Release(); err != nil {
		t.Fatal(err)
	}
	second.waitCode(0)
	if n := f.ran(); n != 2 {
		t.Fatalf("the command ran %d times, want 2: the stored pass is for the files before the change", n)
	}
}

func TestAKilledRunAnswersForNobody(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	if err := syscall.Kill(first.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second run to start", func() bool { return f.ran() == 2 })
	f.release()
	second.waitCode(0)
}

func TestARunThatIsNotIdenticalNeverWaits(t *testing.T) {
	cases := []struct {
		name string
		env  []string
		edit func(f sameRunFixture)
	}{
		{name: "changed file", edit: func(f sameRunFixture) { f.repo.Write(t, "web/page.ts", "export const page = 2;\n") }},
		{name: "changed named variable", env: []string{"GATE_MODE=ci"}},
		{name: "deliberate repeat", env: []string{NoCacheEnv + "=1"}},
		{name: "landing gate", env: []string{SayStartEnv + "=1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSameRunFixture(t)
			f.t = t
			first := f.leader("0")
			if c.edit != nil {
				c.edit(f)
			}
			second := f.start(c.env, f.held("0")...)
			eventually(t, "the second run to start beside the first", func() bool { return f.ran() == 2 })
			f.release()
			first.waitCode(0)
			second.waitCode(0)
		})
	}
}

func TestAWaiterWhoseFilesChangedRunsThem(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	f.repo.Write(t, "web/page.ts", "export const page = 2;\n")
	f.release()
	first.waitCode(0)
	second.waitCode(0)
	if n := f.ran(); n != 2 {
		t.Fatalf("the command ran %d times, want 2: the files changed while the second run waited", n)
	}
}

func TestASignalEndsTheWaitForTheSameRun(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.waiter("0")
	time.Sleep(logPrecision)
	if err := syscall.Kill(second.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code, sig := second.wait(); sig != syscall.SIGTERM {
		t.Fatalf("exit %d, signal %v; want death by SIGTERM", code, sig)
	}
	if lines := f.log(); len(lines) != 1 || !strings.Contains(lines[0], "exit=SIGTERM") || !strings.Contains(lines[0], "blocked=same-run:") {
		t.Fatalf("runs.log %q, want one line for the run that a signal ended while it waited", lines)
	}
	f.release()
	first.waitCode(0)
	if n := f.ran(); n != 1 {
		t.Fatalf("the command ran %d times, want 1", n)
	}
}

func TestARunInsideAPlaceNeverWaitsForTheSameRun(t *testing.T) {
	f := newSameRunFixture(t)
	first := f.leader("0")
	second := f.start([]string{heldEnv + "=check"}, f.held("0")...)
	eventually(t, "the nested run to start", func() bool { return f.ran() == 2 })
	f.release()
	first.waitCode(0)
	second.waitCode(0)
}

func TestAStaleSameRunFileBlocksNothing(t *testing.T) {
	f := newSameRunFixture(t)
	f.release()
	f.run(nil, f.held("0")...)
	entry := f.entries()[0]
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	writeFile(t, strings.TrimSuffix(entry, ".json")+".lock", "1")
	began := time.Now()
	if code, stderr := f.run(nil, f.held("0")...); code != 0 || strings.Contains(stderr, "waiting") {
		t.Fatalf("exit %d after %s, stderr %q; want a run at once", code, time.Since(began), stderr)
	}
	if n := f.ran(); n != 2 {
		t.Fatalf("the command ran %d times, want 2", n)
	}
}
