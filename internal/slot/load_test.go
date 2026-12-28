package slot

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func readingAgo(now time.Time, age time.Duration, load float64) loadReading {
	return loadReading{At: now.Add(-age), Load: load}
}

// kernelLoad is the average dt after it read from, with a steady n threads runnable.
func kernelLoad(from, n float64, dt time.Duration) float64 {
	decay := math.Exp(-dt.Seconds() / 60)
	return from*decay + n*(1-decay)
}

func TestEstimateLoad(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	raw := loadReading{At: now, Load: kernelLoad(10, 40, 20*time.Second)}
	for _, tc := range []struct {
		name    string
		earlier []loadReading
		want    float64
	}{
		{name: "missing", want: raw.Load},
		{name: "usable", earlier: []loadReading{readingAgo(now, 20*time.Second, 10)}, want: 40},
		{name: "too young", earlier: []loadReading{readingAgo(now, 14*time.Second, 10)}, want: raw.Load},
		{name: "stale", earlier: []loadReading{readingAgo(now, 61*time.Second, 10)}, want: raw.Load},
		{name: "future", earlier: []loadReading{readingAgo(now, -10*time.Second, 10)}, want: raw.Load},
		{name: "older one while the newest ages",
			earlier: []loadReading{readingAgo(now, 20*time.Second, 10), readingAgo(now, time.Second, 90)}, want: 40},
		{name: "never under 0", earlier: []loadReading{readingAgo(now, 20*time.Second, 90)}, want: 0},
	} {
		if got := estimateLoad(tc.earlier, raw); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestKeptReadings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	raw := loadReading{At: now, Load: 7}
	for _, tc := range []struct {
		name    string
		earlier []loadReading
		ages    []time.Duration
		changed bool
	}{
		{name: "first", ages: []time.Duration{0}, changed: true},
		{name: "newest still young", earlier: []loadReading{readingAgo(now, 9*time.Second, 1)}, ages: []time.Duration{9 * time.Second}},
		{name: "rotates", earlier: []loadReading{readingAgo(now, 36*time.Second, 1), readingAgo(now, 18*time.Second, 2)},
			ages: []time.Duration{18 * time.Second, 0}, changed: true},
		{name: "drops stale and future", earlier: []loadReading{readingAgo(now, 2*time.Minute, 1), readingAgo(now, -time.Minute, 2)},
			ages: []time.Duration{0}, changed: true},
	} {
		kept, changed := keptReadings(tc.earlier, raw)
		if changed != tc.changed || len(kept) != len(tc.ages) {
			t.Fatalf("%s: kept %v, changed %v", tc.name, kept, changed)
		}
		for i, r := range kept {
			if now.Sub(r.At) != tc.ages[i] {
				t.Errorf("%s: reading %d is %s old, want %s", tc.name, i, now.Sub(r.At), tc.ages[i])
			}
		}
	}
}

func TestLoadNowRecordsForTheNextPassOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now, load := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC), 10.0
	g := &cpuGate{machine: Machine{Dir: dir}, load: func() (float64, error) { return load, nil }, now: func() time.Time { return now }}
	read := func(want float64) {
		t.Helper()
		if got, err := g.loadNow(); err != nil || math.Abs(got-want) > 1e-9 {
			t.Fatalf("load now %v, %v; want %v", got, err, want)
		}
	}
	read(10)
	if exists(filepath.Join(dir, loadFile)) {
		t.Fatal("a query kept a reading")
	}
	g.record = true
	read(10)
	now, load = now.Add(20*time.Second), kernelLoad(10, 40, 20*time.Second)
	read(40)
	writeFile(t, filepath.Join(dir, loadFile), "not json")
	read(load)
}

func TestLoadAverageReadsTheKernel(t *testing.T) {
	t.Parallel()
	if got, err := loadAverage(); err != nil || got <= 0 || got > 10000 {
		t.Fatalf("load average %v, %v", got, err)
	}
}
