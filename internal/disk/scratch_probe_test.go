package disk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func scratchHere(t *testing.T) Scratch {
	t.Helper()
	dir := t.TempDir()
	id, err := VolumeUUID(dir)
	if err != nil {
		t.Fatal(err)
	}
	return Scratch{Path: dir, VolumeUUID: id}
}

func entries(t *testing.T, dir string) int {
	t.Helper()
	names, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(names)
}

func shell(script string) func(string) (*exec.Cmd, error) {
	return func(string) (*exec.Cmd, error) { return exec.Command("/bin/sh", "-c", script), nil }
}

func TestScratchCheckLeavesNoFile(t *testing.T) {
	t.Parallel()
	s := scratchHere(t)
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	if n := entries(t, s.Path); n != 0 {
		t.Fatalf("%d entries left behind", n)
	}
}

func TestScratchCheckRefusesAFolderItCannotWrite(t *testing.T) {
	t.Parallel()
	s := scratchHere(t)
	if err := os.Chmod(s.Path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.Path, 0o700) })
	err := s.Check()
	if !errors.Is(err, ErrScratchUnusable) || !strings.Contains(err.Error(), "permission denied") ||
		!strings.Contains(err.Error(), "Files and Folders (Removable Volumes)") {
		t.Fatalf("%v", err)
	}
	if got := scratchFault(err); !strings.HasPrefix(got, "UNUSABLE: ") {
		t.Fatalf("report says %q", got)
	}
}

// TestScratchProbeTimesOut blocks on the open of a FIFO that has no writer, as a held open() does.
func TestScratchProbeTimesOut(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	p := prober{limit: 200 * time.Millisecond, reap: 5 * time.Second, command: func(string) (*exec.Cmd, error) {
		cmd = exec.Command("/bin/cat", fifo)
		return cmd, nil
	}}
	start := time.Now()
	err := p.probe(context.Background(), "unused")
	if !errors.Is(err, ErrScratchUnusable) || !strings.Contains(err.Error(), "may be showing a prompt") {
		t.Fatalf("%v", err)
	}
	if took := time.Since(start); took > 3*time.Second || cmd.ProcessState == nil {
		t.Fatalf("took %v, child reaped: %v", took, cmd.ProcessState != nil)
	}
}

// TestScratchProbeDoesNotWaitForASurvivor keeps a process outside the group holding the pipe, so
// the wait cannot finish, as for a child that ignores the kill.
func TestScratchProbeDoesNotWaitForASurvivor(t *testing.T) {
	t.Parallel()
	p := prober{limit: time.Second, reap: 200 * time.Millisecond,
		command: shell(`/usr/bin/perl -e 'setpgrp(0, 0); sleep 8' & wait`)}
	start := time.Now()
	if err := p.probe(context.Background(), "unused"); !errors.Is(err, ErrScratchUnusable) {
		t.Fatalf("%v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("waited %v", took)
	}
}

func TestScratchReportsTheWrongVolumeBeforeItProbes(t *testing.T) {
	t.Parallel()
	s := scratchHere(t)
	if err := os.Chmod(s.Path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.Path, 0o700) })
	s.VolumeUUID = strings.Repeat("0", 36)
	err := s.Check()
	if !errors.Is(err, ErrScratchMissing) || errors.Is(err, ErrScratchUnusable) {
		t.Fatalf("%v", err)
	}
}
