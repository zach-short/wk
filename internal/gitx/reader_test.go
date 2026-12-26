package gitx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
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

// fakeGit puts a shell script first on PATH as git and returns its directory.
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return bin
}

func TestAWriteSucceedsWhenAHookLeavesAProcessHoldingItsOutput(t *testing.T) {
	f := testrepo.New(t)
	hook := filepath.Join(f.Repo, ".git", "hooks", "post-checkout")
	done := filepath.Join(f.Root, "done")
	script := fmt.Sprintf("#!/bin/sh\n(sleep 3; echo >%q) &\n", done)
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(f.Repo, "worktree", "add", "--quiet", "--detach", filepath.Join(f.Root, "wt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("the write did not wait for the hook's process: %v", err)
	}
}

func TestAReadSucceedsWhenAChildOfGitHoldsItsOutput(t *testing.T) {
	bin := fakeGit(t, "/bin/sleep 5 &\necho answer\n")
	out, err := NewReader(time.Minute).Run(bin, "status")
	if err != nil || out != "answer" {
		t.Fatalf("Run = %q, %v", out, err)
	}
}

func TestAReadPastItsLimitEndsEveryProcessItStarted(t *testing.T) {
	pids := filepath.Join(t.TempDir(), "pid")
	bin := fakeGit(t, fmt.Sprintf("/bin/sh -c '/bin/sleep 300 & echo $! >%q; wait' &\nwait\n", pids))
	if _, err := NewReader(2*time.Second).Run(bin, "status"); !errors.Is(err, errReadLimit) {
		t.Fatalf("err = %v", err)
	}
	data, err := os.ReadFile(pids)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) != syscall.ESRCH; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the grandchild %d is still there", pid)
		}
	}
}
