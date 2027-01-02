package slot

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestQueryAgreesWithAdmission(t *testing.T) {
	t.Parallel()
	const machine = "[slots]\nmin_free_mb = 100\n[slots.check]\ncapacity = 3\n[slots.heavy]\ncapacity = 1\n"
	const rule = "max_busy_cores = 3\n"
	for _, tc := range []struct {
		name, class, load, mem, disk string
		hold                         []string
		waiters                      int
		want                         blocker
	}{
		{name: "idle", class: "check", load: "0", mem: "500"},
		{name: "idle under outside load", class: "check", load: "99", mem: "500"},
		{name: "place", class: "heavy", load: "0", mem: "500", hold: []string{"heavy"}, want: blockedByPlace},
		{name: "queue for places", class: "check", load: "0", mem: "500", waiters: 3, want: blockedByQueue},
		{name: "room for one behind a waiter", class: "check", load: "0", mem: "500", hold: []string{"check", "heavy"}, waiters: 1},
		{name: "cpu by load", class: "check", load: "99", mem: "500", hold: []string{"check"}, want: blockedByCPU},
		{name: "cpu by another class", class: "check", load: "0", mem: "500", hold: []string{"check", "check", "heavy"}, want: blockedByCPU},
		{name: "memory", class: "check", load: "0", mem: "50", want: blockedByMemory},
		{name: "disk", class: "check", load: "0", mem: "500", disk: "5000", want: blockedByDisk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCPUFixture(t, machine, rule, tc.load)
			writeFile(t, f.path("mem"), tc.mem)
			if tc.disk != "" {
				writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig)
			}
			var releases []func()
			var holders []*proc
			for i, class := range tc.hold {
				writeFile(t, f.path("load"), "0")
				p, release := f.hold(class, class+string(rune('a'+i)))
				eventually(t, "the place to name its command", func() bool { return f.placeNamesCommand(class, p) })
				holders, releases = append(holders, p), append(releases, release)
			}
			f.setBusy(tc.load)
			q := testQueue(t, f.fixture, tc.class)
			for range tc.waiters {
				ticket, err := q.enqueue(record{PID: 1, Checkout: ""})
				if err != nil {
					t.Fatal(err)
				}
				defer ticket.cancel()
			}
			assertQueryAgrees(t, f, tc.class, tc.disk, tc.want)
			for i, release := range releases {
				release()
				holders[i].waitCode(0)
			}
		})
	}
}

// placeNamesCommand turns true with the last write that a run makes to its place while it holds it.
func (f cpuFixture) placeNamesCommand(class string, p *proc) bool {
	paths, _ := filepath.Glob(filepath.Join(f.slots, class, "place-*"))
	return slices.ContainsFunc(paths, func(path string) bool {
		rec := readRecord(path)
		return rec.PID == p.cmd.Process.Pid && rec.Child != nil
	})
}

func assertQueryAgrees(t *testing.T, f cpuFixture, class, diskMB string, want blocker) {
	t.Helper()
	p := probes{memFree: readsMB(f.path("mem")), cpu: cpuGate{busy: readsBusy(f.path("load")), pressure: pressureOf(normalPressure), now: time.Now}}
	if diskMB != "" {
		writeFile(t, f.path("free"), diskMB)
		p.diskFree = readsMB(f.path("free"))
	}
	before := snapshot(t, f.slots)
	st, err := readStatus(f.home, p)
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, f.slots); after != before {
		t.Fatalf("the query changed the slots folder:\n%s\nto\n%s", before, after)
	}
	var got Admission
	for _, cs := range st.Classes {
		if cs.Name == class {
			got = cs.NewRun
		}
	}
	if got.BlockedBy != want || got.StartsNow != (want == "") {
		t.Fatalf("query %+v, want blocked by %q", got, want)
	}

	q := testQueue(t, f.fixture, class)
	q.minFreeMB, q.memFree = 100, p.memFree
	q.cpu = &cpuGate{home: f.home, machine: mustMachine(t, f.home), busy: p.cpu.busy, pressure: p.cpu.pressure, now: time.Now}
	if diskMB != "" {
		r := &runner{opts: RunOptions{Class: class, Home: f.home, DiskFree: p.diskFree}}
		r.openSpace()
		q.space = r.space
	}
	ticket, err := q.enqueue(record{PID: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer ticket.cancel()
	place, _, err := q.tryAdmit(ticket, record{PID: 2, Workspace: f.work})
	if err != nil {
		t.Fatal(err)
	}
	if admitted := place != nil; admitted != got.StartsNow {
		t.Fatalf("admission says %v, the query says %+v", admitted, got)
	}
	if place != nil {
		_ = place.release()
		_ = q.space.release()
	}
}

// snapshot lists the files a query must leave alone: tickets, places and the load readings.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var all string
	for _, pattern := range []string{"*/queue/*", "*/place-*", busyFile, "*/seq"} {
		paths, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			all += p + " " + readFile(t, p) + "\n"
		}
	}
	return all
}
