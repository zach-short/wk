package gate

import "testing"

func TestParseMeminfo(t *testing.T) {
	const sample = "MemTotal:       16384000 kB\nMemFree:         1024000 kB\nMemAvailable:    8192000 kB\n"
	if got, err := parseMeminfo(sample); err != nil || got != 8000 {
		t.Errorf("parseMeminfo = %d, %v; want 8000", got, err)
	}
	if got, err := parseMeminfo("MemFree: 1 kB\n"); err == nil {
		t.Errorf("parseMeminfo = %d without a MemAvailable line; want an error", got)
	}
}

func TestFreeMBReadsThisMachine(t *testing.T) {
	if mb, err := FreeMB(); err != nil || mb <= 0 {
		t.Fatalf("FreeMB = %d, %v", mb, err)
	}
}
