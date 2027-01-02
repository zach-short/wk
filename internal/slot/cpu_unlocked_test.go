package slot

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

func TestCPUAnotherClassesLockHoldsNothingUp(t *testing.T) {
	t.Parallel()
	machine := "[slots]\nmax_wait_seconds = 2\n" + checkAndHeavy
	f := newCPUFixture(t, machine, "max_busy_cores = 2\n", "99")
	if err := testQueue(t, f.fixture, "heavy").prepare(); err != nil {
		t.Fatal(err)
	}
	lock, err := flock.Take(filepath.Join(f.slots, "heavy", "admit.lock"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	holder, release := f.hold("check", "h")
	start(t, f.spec("check"), "true").waitCode(exitTempFail)

	stopped := start(t, f.spec("check"), "true")
	wantStderr(t, stopped, "waiting for a check place")
	if err := syscall.Kill(stopped.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code, sig := stopped.wait(); sig != syscall.SIGTERM {
		t.Fatalf("exit %d, signal %v; want death by SIGTERM", code, sig)
	}
	release()
	holder.waitCode(0)
}

func TestCPUCountsOnlyRecordsWhoseWriterLives(t *testing.T) {
	t.Parallel()
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		rec  record
		want int
	}{
		{name: "live writer", rec: record{PID: os.Getpid(), Start: time.Now()}, want: 1},
		{name: "dead writer", rec: record{PID: dead.Process.Pid, Start: time.Now()}},
		{name: "pid given again", rec: record{PID: os.Getpid(), Start: time.Unix(1, 0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, capacityOne)
			q := testQueue(t, f, "heavy")
			data, err := json.Marshal(tc.rec)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, q.placePath(0), string(data))
			got, err := q.recordedHolders()
			if err != nil || len(got) != tc.want {
				t.Fatalf("holders %v, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestCPUAReleasedPlaceKeepsNoRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	start(t, f.spec("heavy"), "true").waitCode(0)
	if got := readFile(t, filepath.Join(f.slots, "heavy", "place-0.lock")); got != "" {
		t.Fatalf("the released place keeps %q", got)
	}
}
