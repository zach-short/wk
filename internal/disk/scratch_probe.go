package disk

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// ErrScratchUnusable stops a job when the volume is mounted but this process cannot use it. macOS
// answers for a volume's identity and then holds or refuses open() until the app has the privacy
// permission for removable volumes.
var ErrScratchUnusable = errors.New("the scratch drive is there but this app cannot use it")

const (
	scratchProbeLimit = 5 * time.Second
	scratchProbeReap  = time.Second
	scratchProbeVerb  = "__probe-scratch"
	probeDenied       = 3
	probeFailed       = 1
	privacyAdvice     = "macOS may be showing a prompt; allow the app under System Settings > Privacy & Security > Files and Folders (Removable Volumes)"
)

// A blocked open() cannot be cancelled, so the test write runs in a second copy of this program.
// init answers the verb so that every binary that can call Check, a test binary too, can be that copy.
func init() {
	if len(os.Args) == 3 && os.Args[1] == scratchProbeVerb {
		os.Exit(probeChild(os.Args[2]))
	}
}

func probeChild(dir string) int {
	// The parent can be killed while this process is blocked, and nothing else would end it.
	time.AfterFunc(2*scratchProbeLimit, func() { os.Exit(probeFailed) })
	err := writeAndReadBack(dir)
	if err == nil {
		return 0
	}
	_, _ = fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, fs.ErrPermission) {
		return probeDenied
	}
	return probeFailed
}

func writeAndReadBack(dir string) (err error) {
	f, err := os.CreateTemp(dir, ".wk-probe-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	want := []byte(f.Name())
	_, err = f.Write(want)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	got, err := os.ReadFile(f.Name())
	if err == nil && !bytes.Equal(got, want) {
		err = fmt.Errorf("%s does not read back what was written", f.Name())
	}
	return err
}

type prober struct {
	command     func(dir string) (*exec.Cmd, error)
	limit, reap time.Duration
}

var scratchProber = prober{command: selfProbe, limit: scratchProbeLimit, reap: scratchProbeReap}

func selfProbe(dir string) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.Command(self, scratchProbeVerb, dir), nil
}

func (p prober) probe(dir string) error {
	cmd, err := p.command(dir)
	if err != nil {
		return fmt.Errorf("cannot test the scratch drive: %w", err)
	}
	var said bytes.Buffer
	cmd.Stderr = &said
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot test the scratch drive: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return probeResult(err, said.String())
	case <-time.After(p.limit):
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	// A process inside an uninterruptible call outlives the kill; it is left behind after reap.
	select {
	case <-done:
	case <-time.After(p.reap):
	}
	return fmt.Errorf("%w (a test write did not end within %s); %s", ErrScratchUnusable, p.limit, privacyAdvice)
}

func probeResult(err error, said string) error {
	if err == nil {
		return nil
	}
	reason := strings.TrimSpace(said)
	if reason == "" {
		reason = err.Error()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == probeDenied {
		return fmt.Errorf("%w (%s); %s", ErrScratchUnusable, reason, privacyAdvice)
	}
	return fmt.Errorf("%w (%s)", ErrScratchUnusable, reason)
}
