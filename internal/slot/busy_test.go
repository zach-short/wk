package slot

import (
	"path/filepath"
	"testing"
	"time"
)

func TestParseIostatReadsTheLastSecond(t *testing.T) {
	t.Parallel()
	out := "      cpu    load average\n us sy id   1m   5m   15m\n 22  7 71  4.22 6.43 7.28\n 18 18 60  4.22 6.43 7.28\n"
	if cores, err := parseIostat(out, 15); err != nil || cores != 6 {
		t.Fatalf("cores %v, %v; want 6", cores, err)
	}
	for _, bad := range []string{"", "      cpu\n us sy id\n 1 1 98\n", "a\nb c d\n1 1 1\n1 1 1\n", "      cpu\n us sy id\n 1 1 98\n 1 1 101\n"} {
		if _, err := parseIostat(bad, 15); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestBusyReadingsAreSharedThenExpire(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	f.holder("heavy", "makes-the-slots-folder")
	now, next, reads := time.Unix(1_000_000, 0), 0.0, 0
	g := &cpuGate{machine: mustMachine(t, f.home), record: true,
		busy: func() (float64, error) { reads++; return next, nil },
		now:  func() time.Time { return now }}
	read := func(at time.Duration, cores, want float64, wantReads int) {
		t.Helper()
		now, next = time.Unix(1_000_000, 0).Add(at), cores
		got, err := g.busyNow()
		if err != nil || got != want || reads != wantReads {
			t.Fatalf("at %s: %v cores after %d readings, %v; want %v after %d", at, got, reads, err, want, wantReads)
		}
	}
	read(0, 12, 12, 1)
	read(time.Second, 2, 12, 1)
	read(3*time.Second, 2, 2, 2)
	read(2*time.Second, 9, 9, 3)
}

func TestAPressedMacStartsOnlyWhenWkRunsNothing(t *testing.T) {
	t.Parallel()
	f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 1000\n", "0")
	pressed := f.spec("check")
	pressed.Pressure = 4
	code, stderr := runHere(t, pressed, "true")
	if code != 0 || stderr != "" {
		t.Fatalf("a Mac with no other run: exit %d, stderr %q", code, stderr)
	}
	holder, release := f.hold("heavy", "h")
	waiter := start(t, pressed, "true")
	wantStderr(t, waiter, "the kernel reports memory pressure")
	release()
	holder.waitCode(0)
	waiter.waitCode(0)
}

func TestAStatusTakesOneReadingAndOnlyForTheRule(t *testing.T) {
	f := newFixture(t, checkAndHeavy)
	taken := 0
	p := probes{memFree: readsMB(f.path("mem")), cpu: cpuGate{
		busy:     func() (float64, error) { taken++; return 3, nil },
		pressure: pressureOf(normalPressure),
		now:      time.Now,
	}}
	status := func() (Status, int) {
		taken = 0
		s, err := readStatus(f.home, p)
		if err != nil {
			t.Fatal(err)
		}
		return s, taken
	}
	if s, n := status(); n != 0 || s.Machine.BusyCores != nil {
		t.Fatalf("without cpu.conf: %d readings, busy %v", n, s.Machine.BusyCores)
	}
	writeFile(t, filepath.Join(f.home, cpuFile), "max_busy_cores = 8\n")
	if s, n := status(); n != 1 || s.Machine.BusyCores == nil || *s.Machine.BusyCores != 3 {
		t.Fatalf("with cpu.conf: %d readings, busy %v", n, s.Machine.BusyCores)
	}
}
