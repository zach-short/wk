package disk

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestSmallJobStartsWhileALargeOneWaits(t *testing.T) {
	t.Parallel()
	// 24000 free leaves 4000 above the floor, outside_mb and the set-aside.
	l, v := testLedger(t, testConfig, 24000)
	mustRefuse(t, l, "heavy", 6000)
	small := mustReserve(t, l, "", 1000)
	mustRefuse(t, l, "heavy", 6000)
	if err := small.Release(); err != nil {
		t.Fatal(err)
	}
	v.mb.Store(26000)
	mustReserve(t, l, "heavy", 6000)
}

func TestStaleHeldFileChangesNothing(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	held := filepath.Join(l.cfg.Dir, "held")
	if err := os.MkdirAll(l.cfg.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(held, []byte("2026-12-24T00:00:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, st, _, err := l.Status("heavy", 4000)
	if err != nil || !ok || st.Held {
		t.Fatalf("Status: %v %+v %v", ok, st, err)
	}
	mustReserve(t, l, "heavy", 4000)
	if !exists(held) {
		t.Fatal("removed the file an older wk may still be using")
	}
}

func TestSetAsideClassKeepsItsRoom(t *testing.T) {
	t.Parallel()
	l, _ := testLedger(t, testConfig, 24000)
	for range 4 {
		mustReserve(t, l, "", 1000)
	}
	mustRefuse(t, l, "", 1000)
	mustReserve(t, l, "phone", 8000)
}

type writingJob struct {
	claim          *Reservation
	need, writtenM int
}

// TestClaimsNeverReachUnderTheFloor runs jobs that write up to their claim at any pace while others
// start and end. What every live job may still write must always fit above the floor.
func TestClaimsNeverReachUnderTheFloor(t *testing.T) {
	t.Parallel()
	const floor = 10000
	l, v := testLedger(t, testConfig, 40000)
	rng := rand.New(rand.NewPCG(1, 2))
	classes := []string{"", "heavy", "phone"}
	var jobs []*writingJob
	var admitted, refused, most int
	for step := range 600 {
		switch rng.IntN(4) {
		case 0:
			class := classes[rng.IntN(len(classes))]
			need := 1 + rng.IntN(9000)
			r, _, err := l.Reserve(Job{Class: class, NeedMB: need, Workspace: "/work", Command: "job"})
			if err != nil {
				t.Fatal(err)
			}
			if r == nil {
				refused++
				break
			}
			admitted++
			jobs = append(jobs, &writingJob{claim: r, need: need})
			t.Cleanup(func() { _ = r.Release() })
		case 1:
			if len(jobs) > 0 {
				j := jobs[rng.IntN(len(jobs))]
				n := rng.IntN(j.need - j.writtenM + 1)
				j.writtenM += n
				v.mb.Add(int64(-n))
			}
		case 2:
			if len(jobs) > 0 {
				i := rng.IntN(len(jobs))
				if err := jobs[i].claim.Release(); err != nil {
					t.Fatal(err)
				}
				jobs = append(jobs[:i], jobs[i+1:]...)
			}
		case 3:
			if v.mb.Load() < 30000 {
				v.mb.Add(int64(rng.IntN(8000))) // a cleanup
			}
		}
		projected := int(v.mb.Load())
		for _, j := range jobs {
			projected -= j.need - j.writtenM
		}
		if projected < floor {
			t.Fatalf("step %d: %d MB projected free with %d jobs, under the %d MB floor", step, projected, len(jobs), floor)
		}
		most = max(most, len(jobs))
	}
	if admitted < 50 || refused < 20 || most < 3 {
		t.Fatalf("admitted %d, refused %d, at most %d at once: the sequence tests too little", admitted, refused, most)
	}
}
