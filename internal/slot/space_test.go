package slot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/zach-short/wk/internal/disk"
)

const twoClasses = "[slots.heavy]\ncapacity = 4\n[slots.phone]\ncapacity = 1\n"

const spaceConfig = `floor_mb = 10000
resume_mb = 14000
default_mb = 1000
[classes.heavy]
reserve_mb = 3000
[classes.phone]
reserve_mb = 5000
set_aside = true
`

// diskFixture is a fixture with a disk.toml and a free-space reading the test can change.
func diskFixture(t *testing.T, freeMB string) (fixture, func(string)) {
	t.Helper()
	f := newFixture(t, twoClasses)
	writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig)
	set := func(mb string) { writeFile(t, f.path("free"), mb) }
	set(freeMB)
	return f, set
}

func (f fixture) diskSpec(class string) spec {
	s := f.spec(class)
	s.DiskFile = f.path("free")
	return s
}

func (f fixture) claims() int {
	paths, _ := filepath.Glob(filepath.Join(f.home, "disk", "res", "*.json"))
	return len(paths)
}

// TestRunTwoStartsShareTheDisk starts two real wk runs where the space fits one of them and four
// slots are free, so only the disk claim can hold the second one back.
func TestRunTwoStartsShareTheDisk(t *testing.T) {
	t.Parallel()
	f, set := diskFixture(t, "18000") // 10000 floor + 5000 set aside + 3000
	script := "echo x >> started; while [ ! -e go ]; do sleep 0.02; done"
	a, b := start(t, f.diskSpec("heavy"), "sh", "-c", script), start(t, f.diskSpec("heavy"), "sh", "-c", script)
	started := func() int { return strings.Count(readFile(t, f.path("started")), "x") }
	eventually(t, "one start and one wait", func() bool {
		return exists(f.path("started")) && strings.Contains(a.stderrText()+b.stderrText(), "waiting for a heavy place: 18000 MB free")
	})
	if n := started(); n != 1 || f.claims() != 1 {
		t.Fatalf("%d started with %d claims, want 1 and 1", n, f.claims())
	}
	phone := start(t, f.diskSpec("phone"), "true")
	phone.waitCode(0)
	set("22000")
	writeFile(t, f.path("go"), "")
	a.waitCode(0)
	b.waitCode(0)
	if started() != 2 || f.claims() != 0 {
		t.Fatalf("%d started, %d claims left", started(), f.claims())
	}
	if log := strings.Join(f.logLines(runsLog), "\n"); !strings.Contains(log, "disk=3000\tfree=") {
		t.Fatalf("runs.log does not keep the disk reading:\n%s", log)
	}
}

// TestRunKilledAloneKeepsItsClaim kills wk run and leaves its command running. The slot is free at
// once, as it always was, but the space is not until the command ends.
func TestRunKilledAloneKeepsItsClaim(t *testing.T) {
	t.Parallel()
	f, set := diskFixture(t, "18000")
	first := start(t, f.diskSpec("heavy"), "sh", "-c", "echo $$ > pid; while [ ! -e go ]; do sleep 0.02; done")
	eventually(t, "a claim tied to the command", func() bool {
		paths, _ := filepath.Glob(filepath.Join(f.home, "disk", "res", "*.json"))
		return len(paths) == 1 && exists(f.path("pid")) && strings.Contains(readFile(t, paths[0]), `"child"`)
	})
	if err := syscall.Kill(first.pid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-first.done
	second := start(t, f.diskSpec("heavy"), "true")
	eventually(t, "the second run to wait", func() bool { return strings.Contains(second.stderrText(), "reserved by 1 jobs") })
	set("19000")
	writeFile(t, f.path("go"), "")
	second.waitCode(0)
	if f.claims() != 0 {
		t.Fatalf("%d claims left", f.claims())
	}
}

func TestRunWaitingForSpaceStopsOnASignal(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"heavy", ""} {
		f, _ := diskFixture(t, "9000")
		p := start(t, f.diskSpec(class), "touch", "ran")
		eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "9000 MB free") })
		if err := syscall.Kill(p.pid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if _, sig := p.wait(); sig != syscall.SIGTERM || exists(f.path("ran")) || f.claims() != 0 {
			t.Fatalf("class %q: signal %v, ran %v, %d claims", class, sig, exists(f.path("ran")), f.claims())
		}
	}
}

// TestRunWithoutItsClassStillClaims covers a class the machine file does not have, which ran 3
// times on 2026-12-22 with nothing holding it back.
func TestRunWithoutItsClassStillClaims(t *testing.T) {
	t.Parallel()
	f, set := diskFixture(t, "15500")
	s := f.diskSpec("light")
	s.DiskMB = 2000
	p := start(t, s, "true")
	eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "waiting for a disk place") })
	set("30000")
	p.waitCode(0)
}

func TestRunWithoutDiskConfigIsUnchanged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoClasses)
	p := start(t, f.spec("heavy"), "true")
	p.waitCode(0)
	if p.stderrText() != "" || exists(filepath.Join(f.home, "disk")) || strings.Contains(strings.Join(f.logLines(runsLog), ""), "disk=") {
		t.Fatalf("stderr %q", p.stderrText())
	}
}

func TestRunWithABrokenDiskConfigStillRuns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoClasses)
	writeFile(t, filepath.Join(f.home, "disk.toml"), "flor_mb = 1\n")
	p := start(t, f.spec("heavy"), "touch", "ran")
	p.waitCode(0)
	if !exists(f.path("ran")) || !strings.Contains(p.stderrText(), "disk space not reserved") {
		t.Fatalf("stderr %q", p.stderrText())
	}
}

// TestRunRefusesAMissingScratchVolume is the one refusal: the command must not start, and nothing
// may appear where the volume should be, also for a run inside another run.
func TestRunRefusesAMissingScratchVolume(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoClasses)
	gone := f.path("Volumes/ssd")
	scratch := "[scratch]\npath = \"" + gone + "\"\nvolume_uuid = \"11111111-2222-3333-4444-555555555555\"\n"
	writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig+scratch)
	s := f.spec("heavy")
	s.Scratch = true
	command := []string{"sh", "-c", "touch ran; mkdir -p \"$WK_SCRATCH\""}
	check := func(what string, p *proc) {
		p.waitCode(exitTempFail)
		if exists(f.path("ran")) || exists(gone) || !strings.Contains(p.stderrText(), "scratch volume is not there") {
			t.Fatalf("%s: ran %v, made the folder %v\n%s", what, exists(f.path("ran")), exists(gone), p.stderrText())
		}
	}
	check("no drive", start(t, s, command...))
	if err := os.MkdirAll(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	p := start(t, s, "touch", "ran")
	p.waitCode(exitTempFail)
	if exists(f.path("ran")) {
		t.Fatal("ran in an ordinary folder on the internal disk")
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	t.Run("nested", func(t *testing.T) {
		nested := s
		outer := newRunner(nested.options(nil, nil, nil), []string{"true"})
		outer.env = append(outer.env, heldEnv+"=heavy")
		if code, ended := outer.admit(nil); !ended || code != exitTempFail {
			t.Fatalf("a nested run went on: %d, %v", code, ended)
		}
	})
}

func TestLogRotatesOnceAndIsReadWhole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, runsLog)
	line := "2026-12-22T00:00:00-05:00\tclass=heavy\tpid=1\n"
	writeFile(t, path, strings.Repeat(line, logMax/len(line)+1))
	for range 3 {
		if err := appendLog(dir, runsLog, "class=check\tpid=2"); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := readLog(path)
	if err != nil || len(lines) != logMax/len(line)+4 {
		t.Fatalf("%d lines, %v", len(lines), err)
	}
	if now, _ := readLines(path); len(now) != 3 {
		t.Fatalf("%d lines in the new half, want 3", len(now))
	}
}

// wkCommand is s as words for env(1): a wk run that another command starts.
func wkCommand(t *testing.T, s spec, argv ...string) []string {
	t.Helper()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{"PATH=/usr/bin:/bin", runAsEnv + "=" + string(encoded), os.Args[0]}, argv...)
}

// TestRunInsideARunNeverWaitsForIt is a script under wk run that calls wk run itself, twice at
// once. Each outer job waits for its inner one, so an inner one that waited for space would wait
// for ever. env -i clears the environment, as the overnight scripts do.
func TestRunInsideARunNeverWaitsForIt(t *testing.T) {
	t.Parallel()
	f, _ := diskFixture(t, "19000") // 4000 above the floor and the set-aside: one heavy job and one small one
	inner := f.diskSpec("heavy")
	outer := f.diskSpec("")
	outer.DiskMB = 1000
	command := append([]string{"/usr/bin/env", "-i"}, wkCommand(t, inner, "sh", "-c", "echo x >> inner; sleep 0.3")...)
	a, b := start(t, outer, command...), start(t, outer, command...)
	a.waitCode(0)
	b.waitCode(0)
	if n := strings.Count(readFile(t, f.path("inner")), "x"); n != 2 || f.claims() != 0 {
		t.Fatalf("%d inner runs, %d claims left", n, f.claims())
	}
}

// TestRunLosesItsScratchVolumeInTheQueue takes the volume away while the run waits.
func TestRunLosesItsScratchVolumeInTheQueue(t *testing.T) {
	t.Parallel()
	f, set := diskFixture(t, "9000")
	id, err := disk.VolumeUUID(f.work)
	if err != nil {
		t.Fatal(err)
	}
	drive := f.path("drive")
	if err := os.Mkdir(drive, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig+"[scratch]\npath = \""+drive+"\"\nvolume_uuid = \""+id+"\"\n")
	s := f.diskSpec("heavy")
	s.Scratch = true
	p := start(t, s, "touch", "ran")
	eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "9000 MB free") })
	if err := os.Remove(drive); err != nil {
		t.Fatal(err)
	}
	set("30000")
	p.waitCode(exitTempFail)
	if exists(f.path("ran")) || f.claims() != 0 {
		t.Fatalf("ran %v, %d claims", exists(f.path("ran")), f.claims())
	}
}

func TestRunRefusesWhatCanNeverFit(t *testing.T) {
	t.Parallel()
	f, _ := diskFixture(t, "90000")
	s := f.diskSpec("heavy")
	s.DiskMB = 1 << 40
	p := start(t, s, "touch", "ran")
	p.waitCode(exitTempFail)
	if exists(f.path("ran")) || !strings.Contains(p.stderrText(), "more than the whole volume") {
		t.Fatalf("stderr %q", p.stderrText())
	}
}
