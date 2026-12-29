package wk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduledPassBoundsTheDefaultGoCache(t *testing.T) {
	home, cache := t.TempDir(), t.TempDir()
	t.Setenv("GOCACHE", cache)
	entry := func(letter string, age time.Duration) string {
		path := filepath.Join(cache, "00", strings.Repeat(letter, 64)+"-d")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, 1<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old, recent := entry("a", 9*time.Hour), entry("b", time.Minute)
	readme := "This directory holds cached build artifacts from the Go build system.\n"
	config := "path = \"" + home + "\"\nresume_mb = 1\n[go_cache]\nmax_mb = 9\ndefault_max_mb = 1\n"
	for path, content := range map[string]string{filepath.Join(cache, "README"): readme, filepath.Join(home, "disk.toml"): config} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := GCScheduled(home, time.Now(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("the old entry is still there: %v", err)
	}
	if _, err := os.Lstat(recent); err != nil {
		t.Fatalf("an entry in use is gone: %v", err)
	}
}
