package slot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

const (
	busyFile = "busy.last"
	busyLock = "busy.lock"
	// An older reading still counts the runs that have ended since, which leaves places empty.
	busyFresh  = 2 * time.Second
	iostatWait = 5 * time.Second
	// A reading takes one second, so a turn not free after this long belongs to a wk run that
	// does not run, such as a suspended one.
	busyTurnWait = 2 * time.Second
)

type busyReading struct {
	At    time.Time `json:"at"`
	Cores float64   `json:"cores"`
}

// busyNow is how many cores the whole Mac keeps busy. Every waiter shares one reading, so that
// one iostat runs at a time however many wait.
func (g *cpuGate) busyNow() (float64, error) {
	path := filepath.Join(g.machine.Dir, busyFile)
	if r, ok := g.freshReading(path); ok {
		return r.Cores, nil
	}
	if g.record {
		defer takeTurn(filepath.Join(g.machine.Dir, busyLock))()
	}
	// Another waiter can have read while this one waited for the lock.
	if r, ok := g.freshReading(path); ok {
		return r.Cores, nil
	}
	cores, err := g.busy()
	if err != nil {
		return 0, err
	}
	if g.record {
		// A reading that is not kept only makes the next pass read again.
		if data, err := json.Marshal(busyReading{At: g.now(), Cores: cores}); err == nil {
			_ = writeAtomic(path, data, 0o644)
		}
	}
	return cores, nil
}

// takeTurn waits for the turn to read, for busyTurnWait at most. It gives what ends the turn.
func takeTurn(path string) (release func()) {
	for deadline := time.Now().Add(busyTurnWait); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		lock, ok, err := flock.TryTake(path, true)
		if err != nil {
			break
		}
		if ok {
			return func() { _ = lock.Release() }
		}
	}
	return func() {}
}

// shownBusy is the reading a status gives. A new one takes a second, so without cpu.conf a
// status gives only one that a run has just recorded.
func (g *cpuGate) shownBusy() (float64, bool) {
	if !g.ruled() {
		r, ok := g.freshReading(filepath.Join(g.machine.Dir, busyFile))
		return r.Cores, ok
	}
	cores, err := g.busyNow()
	return cores, err == nil
}

func (g *cpuGate) freshReading(path string) (busyReading, bool) {
	var r busyReading
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &r) != nil {
		return r, false
	}
	age := g.now().Sub(r.At)
	return r, age >= 0 && age < busyFresh
}

// iostatBusy takes one second. The load average is no substitute: on 2026-12-28 it read 32 to
// 112 on this kind of Mac while about 10 of its 15 cores were busy, because it counts threads.
func iostatBusy() (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), iostatWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/iostat", "-n", "0", "-c", "2", "-w", "1")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("iostat: %w", err)
	}
	return parseIostat(string(out), runtime.NumCPU())
}

// parseIostat reads the idle share from the last line, the one that covers the last second; the
// line before it covers the time since the Mac started.
func parseIostat(out string, cores int) (float64, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	unknown := errors.New("iostat: not the output wk knows")
	if len(lines) < 4 {
		return 0, unknown
	}
	if header := strings.Fields(lines[1]); len(header) < 3 || header[2] != "id" {
		return 0, unknown
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 3 {
		return 0, errors.New("iostat: no idle share in its last line")
	}
	idle, err := strconv.ParseFloat(fields[2], 64)
	if err != nil || idle < 0 || idle > 100 {
		return 0, fmt.Errorf("iostat: idle share %q", fields[2])
	}
	return float64(cores) * (100 - idle) / 100, nil
}
