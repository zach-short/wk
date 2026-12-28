package disk

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestScratchAdviceIsOnlyForPrivacyFaults(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"write x: no space left on device", "open x: read-only file system"} {
		p := prober{limit: time.Minute, reap: time.Second, command: shell("echo '" + reason + "' >&2; exit 1")}
		err := p.probe(context.Background(), "unused")
		if !errors.Is(err, ErrScratchUnusable) || !strings.Contains(err.Error(), reason) {
			t.Fatalf("%v", err)
		}
		if strings.Contains(err.Error(), "Privacy & Security") || strings.Contains(err.Error(), "this app cannot use it") {
			t.Fatalf("points at a permission: %v", err)
		}
	}
}

func TestScratchProbeRefusesWhatDoesNotReadBack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	err := writeAndReadBack(dir, func(string) ([]byte, error) { return []byte("other"), nil })
	if err == nil || !strings.Contains(err.Error(), "does not read back") {
		t.Fatalf("%v", err)
	}
	if n := entries(t, dir); n != 0 {
		t.Fatalf("%d entries left behind", n)
	}
}

const blockedChildEnv = "WK_TEST_BLOCKED_PROBE_CHILD"

// TestBlockedProbeChildEndsItself covers the case of a parent that was killed: a child whose own
// limit passes must end with nobody to kill it.
func TestBlockedProbeChildEndsItself(t *testing.T) {
	t.Parallel()
	if fifo := os.Getenv(blockedChildEnv); fifo != "" {
		go probeChild(t.TempDir(), 100*time.Millisecond)
		_, _ = os.Open(fifo)
		os.Exit(0)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBlockedProbeChildEndsItself$")
	cmd.Env = append(os.Environ(), blockedChildEnv+"="+fifo)
	_ = cmd.Run()
	if ctx.Err() != nil || cmd.ProcessState.ExitCode() < 0 {
		t.Fatalf("the child did not end itself: %v", cmd.ProcessState)
	}
}

func TestScratchProbeKillsTheWholeGroup(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := prober{limit: time.Minute, reap: 5 * time.Second, command: shell("sleep 30 & echo $! > " + pidFile + "; wait")}
	done := make(chan error, 1)
	go func() { done <- p.probe(ctx, "unused") }()
	var grandchild int
	for deadline := time.Now().Add(30 * time.Second); grandchild == 0; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		if strings.HasSuffix(string(data), "\n") {
			grandchild, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("no grandchild")
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(grandchild, syscall.SIGKILL) })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(grandchild, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the grandchild outlived the probe")
		}
	}
}

func TestScratchCheckRemovesOldProbeFiles(t *testing.T) {
	t.Parallel()
	s := scratchHere(t)
	old := time.Now().Add(-2 * time.Hour)
	path := func(name string) string { return filepath.Join(s.Path, name) }
	for _, name := range []string{".wk-probe-1", ".wk-probe-2", ".wk-probe-3x", "wk-probe-4"} {
		if err := os.WriteFile(path(name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path(name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(path(".wk-probe-2"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path(".wk-probe-5"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("wk-probe-4", path(".wk-probe-6")); err != nil {
		t.Fatal(err)
	}
	stamp := unix.NsecToTimespec(old.UnixNano())
	for _, name := range []string{".wk-probe-5", ".wk-probe-6"} {
		if err := unix.UtimesNanoAt(unix.AT_FDCWD, path(name), []unix.Timespec{stamp, stamp}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path(".wk-probe-1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old probe file is still there: %v", err)
	}
	for _, name := range []string{".wk-probe-2", ".wk-probe-3x", "wk-probe-4", ".wk-probe-5", ".wk-probe-6"} {
		if _, err := os.Lstat(path(name)); err != nil {
			t.Errorf("removed %s: %v", name, err)
		}
	}
}

func TestReportSaysUnusableOrMissing(t *testing.T) {
	t.Parallel()
	s := scratchHere(t)
	if err := os.Chmod(s.Path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.Path, 0o700) })
	for want, scratch := range map[string]Scratch{
		"UNUSABLE: ": s,
		"MISSING: ":  {Path: s.Path, VolumeUUID: strings.Repeat("0", 36)},
	} {
		dir := t.TempDir()
		r, err := NewLedger(Config{Path: dir, Dir: filepath.Join(dir, "disk"), Scratch: scratch}, nil).Report(time.Now())
		if err != nil || !strings.HasPrefix(r.Scratch, want) {
			t.Errorf("scratch %q, %v; want %s", r.Scratch, err, want)
		}
	}
}
