package gitx

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAReadPastItsLimitEndsAndStopsLaterReads(t *testing.T) {
	bin := t.TempDir()
	// The second sleep is a child that holds the output pipes after git is killed.
	script := "#!/bin/sh\n/bin/sleep 20 &\nexec /bin/sleep 20\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	r := NewReader(200 * time.Millisecond)
	start := time.Now()
	if _, err := r.Run(bin, "status"); err == nil || r.Expired() == nil {
		t.Fatalf("the read did not expire: %v", err)
	}
	if _, err := r.Run(bin, "status"); err != r.Expired() {
		t.Fatalf("a later read ran: %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the reads took %s", took)
	}
}
