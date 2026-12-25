package slot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const swiftThree = "[slots.swift]\ncapacity = 3\none_per_checkout = true\n"

func (f fixture) setLimits(content string) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.home, checkoutLimitsFile), content)
}

func (f fixture) blocked(name, reason string) (*proc, string) {
	f.t.Helper()
	ran := f.path(name + ".ran")
	p := start(f.t, f.spec("swift"), "touch", ran)
	wantStderr(f.t, p, reason)
	return p, ran
}

func mustNotHaveRun(t *testing.T, ran string) {
	t.Helper()
	if exists(ran) {
		t.Fatal("one checkout held two places")
	}
}

func TestAnotherSpellingOfACheckoutIsTheSameCheckout(t *testing.T) {
	t.Parallel()
	for name, spell := range map[string]func(string) string{
		"letter case": func(dir string) string { return filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir))) },
		"data volume": func(dir string) string { return "/System/Volumes/Data" + dir },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := limitedFixture(t, swiftOne, swiftLimit)
			a := f.checkout("repo")
			other := a
			other.work = spell(a.work)
			if _, err := os.Stat(other.work); err != nil {
				t.Skipf("this volume has no such spelling: %v", err)
			}
			h, release := a.holder("swift", "holder")
			second, ran := other.blocked("second", "this checkout already holds a place")
			mustNotHaveRun(t, ran)
			release()
			h.waitCode(0)
			second.waitCode(0)
		})
	}
}

func TestAHolderAboveALoweredCapacityStillCounts(t *testing.T) {
	t.Parallel()
	for _, order := range []string{orderFIFO, orderAny} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			f := limitedFixture(t, "[slots]\norder = \""+order+"\"\n"+swiftOne, swiftThree)
			a, b, c := f.checkout("a"), f.checkout("b"), f.checkout("c")
			hb, releaseB := b.holder("swift", "b")
			hc, releaseC := c.holder("swift", "c")
			ha, releaseA := a.holder("swift", "a")
			f.setLimits(swiftLimit)
			releaseB()
			hb.waitCode(0)
			second, ran := a.blocked("second", "this checkout already holds a place")
			mustNotHaveRun(t, ran)
			st, err := ReadStatus(f.home)
			if err != nil || !strings.Contains(st.Text(), "swift place 2: pid") || st.Classes[0].Capacity != 2 {
				t.Fatalf("status %v:\n%s\nwant the holder above the capacity", err, st.Text())
			}
			releaseA()
			releaseC()
			ha.waitCode(0)
			hc.waitCode(0)
			second.waitCode(0)
		})
	}
}

func TestAHolderCountsAfterTheLimitsFileIsBrokenOrRemoved(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(fixture){
		"broken": func(f fixture) { f.setLimits("[slots\n") },
		"removed": func(f fixture) {
			if err := os.Remove(filepath.Join(f.home, checkoutLimitsFile)); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := limitedFixture(t, swiftOne, swiftLimit)
			a, b := f.checkout("a"), f.checkout("b")
			hb, releaseB := b.holder("swift", "b")
			ha, releaseA := a.holder("swift", "a")
			change(f)
			releaseB()
			hb.waitCode(0)
			second, ran := a.blocked("second", "1 of 1 held")
			mustNotHaveRun(t, ran)
			releaseA()
			ha.waitCode(0)
			second.waitCode(0)
		})
	}
}

func TestAWaiterFollowsALimitsFileAddedWhileItWaits(t *testing.T) {
	t.Parallel()
	for _, order := range []string{orderFIFO, orderAny} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "[slots]\norder = \""+order+"\"\n"+swiftOne)
			a, b := f.checkout("a"), f.checkout("b")
			hb, releaseB := b.holder("swift", "b")
			release := a.path("release")
			started := []string{a.path("first.started"), a.path("second.started")}
			first := start(t, a.spec("swift"), holdCmd(started[0], release)...)
			wantStderr(t, first, "1 of 1 held")
			f.setLimits(swiftLimit)
			runs := []*proc{first, start(t, a.spec("swift"), holdCmd(started[1], release)...)}
			eventually(t, "one run of the checkout to start", func() bool { return exists(started[0]) || exists(started[1]) })
			releaseB()
			hb.waitCode(0)
			loser := 0
			if exists(started[0]) {
				loser = 1
			}
			wantStderr(t, runs[loser], "this checkout already holds a place")
			mustNotHaveRun(t, started[loser])
			writeFile(t, release, "")
			runs[0].waitCode(0)
			runs[1].waitCode(0)
		})
	}
}

func TestAHolderFromAnOlderWKHoldsItsCheckout(t *testing.T) {
	t.Parallel()
	f := limitedFixture(t, swiftOne, swiftLimit)
	q := testQueue(t, f, "swift")
	dir := f.checkout("a").work
	p, _, err := q.tryAdmit(nil, record{Workspace: dir})
	if err != nil || p == nil {
		t.Fatalf("older holder: place %v, %v", p, err)
	}
	defer func() { _ = p.release() }()
	second, st, err := q.tryAdmit(nil, record{Checkout: checkoutOf(dir)})
	if err != nil || second != nil || st.ownHolder == nil {
		t.Fatalf("same checkout: place %v, %+v, %v; want a wait", second, st.standing, err)
	}
}

func TestADanglingLimitsLinkWarns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, swiftOne)
	if err := os.Symlink(f.path("missing"), filepath.Join(f.home, checkoutLimitsFile)); err != nil {
		t.Fatal(err)
	}
	code, stderr := runHere(t, f.spec("swift"), "true")
	if code != 0 || !strings.Contains(stderr, "checkout limits not applied") || !strings.Contains(stderr, "a symlink to a missing file") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func (f fixture) replaceFile(name, content string) {
	f.t.Helper()
	if err := writeByRename(filepath.Join(f.home, name), []byte(content)); err != nil {
		f.t.Fatal(err)
	}
}

func TestAWaiterFollowsBothFilesChangedWhileItWaits(t *testing.T) {
	t.Parallel()
	const (
		swiftTwo = "[slots.swift]\ncapacity = 2\n"
		webOne   = "[slots.web]\ncapacity = 1\n"
	)
	for name, tc := range map[string]struct {
		machine, limits       string
		newMachine, newLimits string
		others                []string
		firstWait             string
	}{
		"a class added to both": {
			machine: swiftTwo, limits: swiftThree,
			newMachine: swiftTwo + webOne, newLimits: swiftThree + webOne + "one_per_checkout = true\n",
			others:    []string{"b", "c"},
			firstWait: "this checkout already holds a place",
		},
		"capacity lowered and the limit added": {
			machine:    "[slots.swift]\ncapacity = 3\n",
			newMachine: swiftOne, newLimits: swiftLimit,
			others:    []string{"b", "c"},
			firstWait: "3 of 3 held",
		},
		"the class removed": {
			machine: swiftOne, limits: swiftLimit,
			newMachine: webOne,
			others:     []string{"b"},
			firstWait:  "this checkout already holds a place",
		},
		"machine.toml broken": {
			machine: swiftOne, limits: swiftLimit,
			newMachine: "[slots\n", newLimits: swiftLimit,
			others:    []string{"b"},
			firstWait: "this checkout already holds a place",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.machine)
			if tc.limits != "" {
				f.setLimits(tc.limits)
			}
			var releaseOthers []func()
			for _, other := range tc.others {
				h, release := f.checkout(other).holder("swift", other)
				releaseOthers = append(releaseOthers, func() { release(); h.waitCode(0) })
			}
			a := f.checkout("a")
			ha, releaseA := a.holder("swift", "a")
			second, ran := a.blocked("second", tc.firstWait)
			f.replaceFile(machineFile, tc.newMachine)
			f.replaceFile(checkoutLimitsFile, tc.newLimits)
			for _, release := range releaseOthers {
				release()
			}
			time.Sleep(time.Second)
			mustNotHaveRun(t, ran)
			releaseA()
			ha.waitCode(0)
			second.waitCode(0)
		})
	}
}
