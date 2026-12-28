package slot

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/zach-short/wk/internal/disk"
)

// blockedProbe stands in for a test write that the system holds. It says so in the file blocked.
const blockedProbe = "touch blocked; exec sleep 30"

// blockedSecondProbe answers once and holds the next test write.
const blockedSecondProbe = "if [ -e first ]; then " + blockedProbe + "; fi; touch first"

func scratchRun(t *testing.T, freeMB, probe string) (fixture, spec, func(string)) {
	t.Helper()
	f, set := diskFixture(t, freeMB)
	id, err := disk.VolumeUUID(f.work)
	if err != nil {
		t.Fatal(err)
	}
	drive := f.path("drive")
	if err := os.Mkdir(drive, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig+"[scratch]\npath = \""+drive+"\"\nvolume_uuid = \""+id+"\"\n")
	s := f.diskSpec("heavy")
	s.Scratch, s.ProbeScript, s.Receipt = true, probe, "receipt.json"
	return f, s, set
}

func diesBy(t *testing.T, f fixture, p *proc, want syscall.Signal, send func()) {
	t.Helper()
	sent := time.Now()
	send()
	code, sig := p.wait()
	if took := time.Since(sent); sig != want || took > time.Second {
		t.Fatalf("exit %d, signal %v after %v; want death by %v within 1s\n%s", code, sig, took, want, p.stderrText())
	}
	if exists(f.path("ran")) || f.claims() != 0 {
		t.Fatalf("ran %v, %d claims left", exists(f.path("ran")), f.claims())
	}
}

func TestSignalDuringTheFirstScratchProbe(t *testing.T) {
	t.Parallel()
	f, s, _ := scratchRun(t, "90000", blockedProbe)
	p := start(t, s, "touch", "ran")
	eventually(t, "the probe", func() bool { return exists(f.path("blocked")) })
	diesBy(t, f, p, syscall.SIGTERM, func() { _ = syscall.Kill(p.pid(), syscall.SIGTERM) })
	wantReceipt(t, f.path("receipt.json"), receiptFacts{class: "heavy", exit: 128 + int(syscall.SIGTERM), signal: "SIGTERM"})
}

func TestSignalDuringTheScratchProbeAfterAWait(t *testing.T) {
	t.Parallel()
	f, s, set := scratchRun(t, "9000", blockedSecondProbe)
	p := start(t, s, "touch", "ran")
	eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "9000 MB free") })
	set("90000")
	eventually(t, "the second probe", func() bool { return exists(f.path("blocked")) })
	diesBy(t, f, p, syscall.SIGTERM, func() { _ = syscall.Kill(p.pid(), syscall.SIGTERM) })
	if log := strings.Join(f.logLines(runsLog), "\n"); !strings.Contains(log, "exit=SIGTERM") {
		t.Fatalf("runs.log %q", log)
	}
}

// TestInterruptKeyDuringTheScratchProbe presses ^C on a terminal that wk run is in the foreground of.
func TestInterruptKeyDuringTheScratchProbe(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ freeMB, probe string }{
		"before the wait": {"90000", blockedProbe},
		"after the wait":  {"9000", blockedSecondProbe},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, s, set := scratchRun(t, tc.freeMB, tc.probe)
			keyboard, p := startOnTerminal(t, s, "touch", "ran")
			if tc.freeMB == "9000" {
				eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "9000 MB free") })
				set("90000")
			}
			eventually(t, "the probe", func() bool { return exists(f.path("blocked")) })
			diesBy(t, f, p, syscall.SIGINT, func() { _, _ = keyboard.Write([]byte{3}) })
		})
	}
}

func TestScratchIsTestedOnceWithoutAWait(t *testing.T) {
	t.Parallel()
	f, s, _ := scratchRun(t, "90000", "echo x >> probes")
	start(t, s, "true").waitCode(0)
	if n := strings.Count(readFile(t, f.path("probes")), "x"); n != 1 {
		t.Fatalf("%d probes, want 1", n)
	}
}

func TestScratchIsTestedAgainAfterAWait(t *testing.T) {
	t.Parallel()
	f, s, set := scratchRun(t, "9000", "echo x >> probes")
	p := start(t, s, "true")
	eventually(t, "the wait", func() bool { return strings.Contains(p.stderrText(), "9000 MB free") })
	set("90000")
	p.waitCode(0)
	if n := strings.Count(readFile(t, f.path("probes")), "x"); n != 2 {
		t.Fatalf("%d probes, want 2", n)
	}
}

// startOnTerminal is start with a new pseudo-terminal as the run's controlling terminal and input.
func startOnTerminal(t *testing.T, s spec, argv ...string) (keyboard *os.File, p *proc) {
	t.Helper()
	keyboard, screen := openTerminal(t)
	// The echo of a key must be read, or the close of the terminal waits for it and the run cannot end.
	go func() { _, _ = io.Copy(io.Discard, keyboard) }()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	p = &proc{t: t, stderr: filepath.Join(t.TempDir(), "stderr"), done: make(chan struct{})}
	p.cmd = exec.Command(os.Args[0], argv...)
	p.cmd.Env = append(os.Environ(), runAsEnv+"="+string(encoded), "PWD="+s.Dir)
	p.cmd.Dir = s.Dir
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = screen, screen, createFile(t, p.stderr)
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = p.cmd.Wait(); close(p.done) }()
	t.Cleanup(p.killGroup)
	return keyboard, p
}

func openTerminal(t *testing.T) (keyboard, screen *os.File) {
	t.Helper()
	keyboard, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keyboard.Close() })
	var name [128]byte
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK, unix.TIOCPTYGNAME} {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, keyboard.Fd(), uintptr(req), uintptr(unsafe.Pointer(&name[0])))
		if errno != 0 {
			t.Fatal(errno)
		}
	}
	screen, err = os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = screen.Close() })
	return keyboard, screen
}
