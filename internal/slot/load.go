package slot

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	loadFile = "load.last"
	// The kernel updates the 1-minute load average every 5 s as an exponential average with a
	// 60 s constant.
	loadWindow = time.Minute
	// Each update counts the threads of one instant. On 2026-12-28 estimates over one update went
	// from 10 to 51 in a minute at a steady load, and a waiter would start in each false dip.
	loadSpan = 15 * time.Second
	// Two readings, so that one is loadSpan old or more while the newer one ages.
	loadKept = 2
)

type loadReading struct {
	At   time.Time `json:"at"`
	Load float64   `json:"load"`
}

// estimateLoad undoes the average's lag with an earlier reading, and gives the plain value when
// none is old enough to tell and young enough to trust.
func estimateLoad(earlier []loadReading, raw loadReading) float64 {
	for _, last := range slices.Backward(earlier) {
		dt := raw.At.Sub(last.At)
		if dt >= loadSpan && dt <= loadWindow {
			decay := math.Exp(-dt.Seconds() / loadWindow.Seconds())
			return max(0, (raw.Load-last.Load*decay)/(1-decay))
		}
	}
	return raw.Load
}

func keptReadings(earlier []loadReading, raw loadReading) (kept []loadReading, changed bool) {
	for _, r := range earlier {
		if age := raw.At.Sub(r.At); age >= 0 && age <= loadWindow {
			kept = append(kept, r)
		}
	}
	if len(kept) > 0 && raw.At.Sub(kept[len(kept)-1].At) < loadSpan {
		return kept, len(kept) != len(earlier)
	}
	kept = append(kept, raw)
	return kept[max(0, len(kept)-loadKept):], true
}

func (g *cpuGate) loadNow() (float64, error) {
	load, err := g.load()
	if err != nil {
		return 0, err
	}
	path := filepath.Join(g.machine.Dir, loadFile)
	raw := loadReading{At: g.now(), Load: load}
	earlier := readLoadFile(path)
	if kept, changed := keptReadings(earlier, raw); changed && g.record {
		// A reading that is not kept only leaves a later pass with the plain value.
		_ = writeLoadFile(path, kept)
	}
	return estimateLoad(earlier, raw), nil
}

func readLoadFile(path string) []loadReading {
	var readings []loadReading
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &readings) != nil {
		return nil
	}
	return readings
}

// writeLoadFile cannot use writeByRename: classes write this file under different locks.
func writeLoadFile(path string, readings []loadReading) error {
	data, err := json.Marshal(readings)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), loadFile+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
