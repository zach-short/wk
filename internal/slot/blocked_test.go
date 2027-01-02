package slot

import (
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWaitsForNamesTheRuleThatRefused(t *testing.T) {
	t.Parallel()
	own := record{PID: 1}
	cases := map[blocker]waitState{
		blockedByCheckout: {standing: standing{ownHolder: &own}, blocked: blockedByPlace},
		blockedByPlace:    {blocked: blockedByPlace},
		blockedByCPU:      {blocked: blockedByCPU},
		blockedByDisk:     {blocked: blockedByDisk},
	}
	for want, st := range cases {
		if got := st.waitsFor(); got != want {
			t.Errorf("%+v gives %s, want %s", st, got, want)
		}
	}
}

func TestWaitClockDividesAWaitByReason(t *testing.T) {
	t.Parallel()
	var c waitClock
	c.stop(t0)
	c.blocked(t0, blockedByPlace)
	c.blocked(t0.Add(3*time.Second), blockedByDisk)
	c.blocked(t0.Add(4*time.Second), blockedByDisk)
	c.stop(t0.Add(10 * time.Second))
	c.stop(t0.Add(time.Hour))
	if got := c.logField(); got != "\tblocked=disk:7.0s,place:3.0s" {
		t.Fatalf("log field %q", got)
	}
	want := map[blocker]float64{blockedByDisk: 7, blockedByPlace: 3}
	if got := parseBlocked("disk:7.0s,place:3.0s"); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(c.seconds(), want) {
		t.Fatalf("read back %v, kept %v; want %v", got, c.seconds(), want)
	}
	var short waitClock
	short.blocked(t0, blockedByPlace)
	short.stop(t0.Add(10 * time.Millisecond))
	if got := short.logField(); got != "" {
		t.Fatalf("log field %q for a wait that runs.log shows as 0.0s", got)
	}
}

func wantBlockedOnlyBy(t *testing.T, rc receipt, want blocker) {
	t.Helper()
	if len(rc.Blocked) != 1 || math.Abs(rc.Blocked[want]-rc.WaitSeconds) > 0.05 {
		t.Fatalf("blocked %v of a wait of %.3f s, want all of it on %s", rc.Blocked, rc.WaitSeconds, want)
	}
}

func TestReceiptTellsADiskWaitFromBusyPlaces(t *testing.T) {
	t.Parallel()
	t.Run("disk", func(t *testing.T) {
		t.Parallel()
		f, set := diskFixture(t, "12000")
		s := f.diskSpec("heavy")
		s.Receipt = f.path("receipt.json")
		p := start(t, s, "true")
		eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "waiting for a heavy place") })
		time.Sleep(logPrecision)
		set("40000")
		p.waitCode(0)
		wantBlockedOnlyBy(t, readReceipt(t, s.Receipt), blockedByDisk)
		if lines := f.logLines(runsLog); len(lines) != 1 || !strings.Contains(lines[0], "\tblocked=disk:") {
			t.Fatalf("runs.log %q, want the disk as the reason", lines)
		}
	})
	t.Run("places", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, capacityOne)
		_, release := f.holder("heavy", "holder")
		s := f.spec("heavy")
		s.Receipt = f.path("receipt.json")
		p := start(t, s, "true")
		eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "waiting for a heavy place") })
		time.Sleep(logPrecision)
		release()
		p.waitCode(0)
		wantBlockedOnlyBy(t, readReceipt(t, s.Receipt), blockedByPlace)
		if log := strings.Join(f.logLines(runsLog), "\n"); strings.Count(log, "\tblocked=place:") != 1 {
			t.Fatalf("runs.log %q, want busy places as the reason of one line", log)
		}
	})
	t.Run("cpu", func(t *testing.T) {
		t.Parallel()
		f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 20\n", "99")
		holder, release := f.hold("check", "holder")
		s := f.spec("check")
		s.Receipt = f.path("receipt.json")
		p := start(t, s, "true")
		eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "waiting for a check place") })
		time.Sleep(logPrecision)
		f.setBusy("2")
		p.waitCode(0)
		release()
		holder.waitCode(0)
		wantBlockedOnlyBy(t, readReceipt(t, s.Receipt), blockedByCPU)
	})
	t.Run("no class", func(t *testing.T) {
		t.Parallel()
		f, set := diskFixture(t, "10500")
		s := f.diskSpec("")
		s.Receipt = f.path("receipt.json")
		p := start(t, s, "true")
		eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "waiting for a disk place") })
		time.Sleep(logPrecision)
		set("40000")
		p.waitCode(0)
		wantBlockedOnlyBy(t, readReceipt(t, s.Receipt), blockedByDisk)
	})
}

func TestStatsTotalTheWaitsByReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	line := func(wait time.Duration, blocked string) string {
		return strings.Replace(runLine(t0, "heavy", "0", wait, time.Second, "/w", "true"), "\tdir=", blocked+"\tdir=", 1)
	}
	writeFile(t, filepath.Join(f.slots, runsLog), strings.Join([]string{
		line(9*time.Second, "\tblocked=disk:7.0s,place:2.0s"),
		line(4*time.Second, "\tblocked=disk:4.0s"),
		line(30*time.Second, ""),
		line(0, ""),
	}, "\n")+"\n")
	s, err := ReadStats(f.home, Range{})
	if err != nil || len(s.Classes) != 1 {
		t.Fatalf("%d classes, %v", len(s.Classes), err)
	}
	want := []BlockedStats{{"disk", 2, 11}, {"place", 1, 2}}
	if got := s.Classes[0]; !reflect.DeepEqual(got.Blocked, want) || got.UnrecordedWait != 30 {
		t.Fatalf("blocked %+v and %v s with no reason, want %+v and 30", got.Blocked, got.UnrecordedWait, want)
	}
	if text := s.Text(); !strings.Contains(text, "waited for: disk 11.0s in 2 runs; place 2.0s in 1 run; no reason recorded 30.0s") {
		t.Fatalf("text %q does not name the reasons", text)
	}
}
