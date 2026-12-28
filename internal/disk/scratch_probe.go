package disk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// ErrScratchUnusable stops a job when the volume is mounted but a test write does not succeed.
var ErrScratchUnusable = errors.New("the scratch drive is there but is not usable")

const (
	scratchProbeLimit = 5 * time.Second
	scratchProbeReap  = 500 * time.Millisecond
	scratchProbeVerb  = "__probe-scratch"
	probeDenied       = 3
	probeFailed       = 1
	// macOS answers for a volume's identity and then holds or refuses open() until the app has the
	// privacy permission for removable volumes.
	privacyAdvice = "macOS may be showing a prompt; allow the app under System Settings > Privacy & Security > Files and Folders (Removable Volumes)"
)

// A blocked open() cannot be cancelled, so the test write runs in a second copy of this program.
// init answers the verb so that every binary that can call Check, a test binary too, can be that copy.
func init() {
	if len(os.Args) == 3 && os.Args[1] == scratchProbeVerb {
		os.Exit(probeChild(os.Args[2], 2*scratchProbeLimit))
	}
}

func probeChild(dir string, ownLimit time.Duration) int {
	// The parent can be killed while this process is blocked, and nothing else would end it.
	time.AfterFunc(ownLimit, func() { os.Exit(probeFailed) })
	err := writeAndReadBack(dir, os.ReadFile)
	if err == nil {
		removeStaleProbes(dir, time.Now().Add(-staleProbeAge))
		return 0
	}
	_, _ = fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, fs.ErrPermission) {
		return probeDenied
	}
	return probeFailed
}

func writeAndReadBack(dir string, read func(string) ([]byte, error)) (err error) {
	f, err := os.CreateTemp(dir, probePrefix+"*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	want := []byte(f.Name())
	_, err = f.Write(want)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	got, err := read(f.Name())
	if err == nil && !bytes.Equal(got, want) {
		err = fmt.Errorf("%s does not read back what was written", f.Name())
	}
	return err
}

// ProbeCommand builds the process that does the test write in dir.
type ProbeCommand func(dir string) (*exec.Cmd, error)

// Probe proves that this process can write in Path. A nil command runs this program. When ctx ends,
// Probe kills the test write and returns the error of ctx.
func (s Scratch) Probe(ctx context.Context, command ProbeCommand) error {
	p := scratchProber
	if command != nil {
		p.command = command
	}
	err := p.probe(ctx, s.Path)
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", s.Path, err)
	}
	return err
}

const (
	probePrefix   = ".wk-probe-"
	staleProbeAge = time.Hour
)

// os.CreateTemp puts digits in place of the star.
var probeName = regexp.MustCompile("^" + regexp.QuoteMeta(probePrefix) + "[0-9]+$")

// removeStaleProbes removes the files of test writes that were killed before they could. It reports
// nothing: a file it cannot remove is no reason to refuse a drive that takes writes.
func removeStaleProbes(dir string, before time.Time) {
	found, _ := os.ReadDir(dir)
	for _, e := range found {
		if !probeName.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(before) {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

type prober struct {
	command     ProbeCommand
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

func (p prober) probe(ctx context.Context, dir string) error {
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
	case <-ctx.Done():
	case <-time.After(p.limit):
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	// A process inside an uninterruptible call outlives the kill; it is left behind after reap.
	select {
	case <-done:
	case <-time.After(p.reap):
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return privacyFault(fmt.Sprintf("a test write did not end within %s", p.limit))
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
		return privacyFault(reason)
	}
	return fmt.Errorf("%w: a test write failed (%s)", ErrScratchUnusable, reason)
}

func privacyFault(reason string) error {
	return fmt.Errorf("%w: this app cannot use it (%s); %s", ErrScratchUnusable, reason, privacyAdvice)
}
