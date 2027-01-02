package slot

import (
	"os/exec"
	"testing"
)

// A one-byte dd spends most of its time in the kernel.
func TestUsageCountsSystemTime(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("/bin/dd", "if=/dev/zero", "of=/dev/null", "bs=1", "count=100000")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	ps := cmd.ProcessState
	if ps.SystemTime() == 0 {
		t.Fatal("no system time to count")
	}
	if got, want := usageOf(ps).cpu, ps.UserTime()+ps.SystemTime(); got != want {
		t.Fatalf("cpu %v, want user and system time, %v", got, want)
	}
}
