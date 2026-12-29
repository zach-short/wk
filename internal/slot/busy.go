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
	// One reading covers one second, and a build moves between 30 and 100 percent from one second
	// to the next, so a pass goes by the mean of the readings of the last busyWindow.
	busyWindow = 5 * time.Second
	busyFresh  = 2 * time.Second
	iostatWait = 5 * time.Second
)

type busyReading struct {
	At    time.Time `json:"at"`
	Cores float64   `json:"cores"`
}

// busyNow is how many cores the whole Mac keeps busy. Every waiter shares the readings, so that
// one iostat runs at a time however many wait.
func (g *cpuGate) busyNow() (float64, error) {
	path := filepath.Join(g.machine.Dir, busyFile)
	if recent := g.recentReadings(path); fresh(recent, g.now()) {
		return meanCores(recent), nil
	}
	if g.record {
		lock, err := flock.Take(filepath.Join(g.machine.Dir, busyLock), true, nil)
		if err == nil {
			defer func() { _ = lock.Release() }()
		}
	}
	// Another waiter can have read while this one waited for the lock.
	recent := g.recentReadings(path)
	if fresh(recent, g.now()) {
		return meanCores(recent), nil
	}
	cores, err := g.busy()
	if err != nil {
		return 0, err
	}
	recent = append(recent, busyReading{At: g.now(), Cores: cores})
	if g.record {
		// A reading that is not kept only makes the next pass read again.
		if data, err := json.Marshal(recent); err == nil {
			_ = writeAtomic(path, data, 0o644)
		}
	}
	return meanCores(recent), nil
}

func (g *cpuGate) recentReadings(path string) []busyReading {
	var all, recent []busyReading
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &all) != nil {
		return nil
	}
	for _, r := range all {
		if age := g.now().Sub(r.At); age >= 0 && age <= busyWindow {
			recent = append(recent, r)
		}
	}
	return recent
}

func fresh(readings []busyReading, now time.Time) bool {
	return len(readings) > 0 && now.Sub(readings[len(readings)-1].At) < busyFresh
}

func meanCores(readings []busyReading) float64 {
	var sum float64
	for _, r := range readings {
		sum += r.Cores
	}
	return sum / float64(len(readings))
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
	if len(lines) < 4 || strings.Fields(lines[1])[2] != "id" {
		return 0, errors.New("iostat: not the output wk knows")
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
