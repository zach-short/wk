package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// A git can exit, or be killed, while a child of its own still holds the output pipes open.
const pipeCloseWait = time.Second

var errReadLimit = errors.New("passed its time limit")

// Reader runs the git commands that only read a repository. A nil or zero Reader has no time
// limit and runs git as a write does. Once one read passes the limit, every later read through the same Reader fails without
// starting git, and Expired says why: a caller that ignores a read's error must still treat
// what it learned through this Reader as unknown.
type Reader struct {
	limit   time.Duration
	expired error
}

var unlimited *Reader

func NewReader(limit time.Duration) *Reader { return &Reader{limit: limit} }

func (r *Reader) Expired() error {
	if r == nil {
		return nil
	}
	return r.expired
}

func (r *Reader) context() (context.Context, context.CancelFunc) {
	if !r.bounded() {
		return context.Background(), func() {}
	}
	return context.WithTimeout(context.Background(), r.limit)
}

func (r *Reader) bounded() bool { return r != nil && r.limit != 0 }

// A bounded git leads its own process group, so that passing the limit also ends what it started.
func (r *Reader) command(ctx context.Context, args []string) *exec.Cmd {
	if !r.bounded() {
		return exec.Command("git", args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = pipeCloseWait
	return cmd
}

func killGroup(leader int) error {
	err := syscall.Kill(-leader, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func (r *Reader) expire(args []string) error {
	r.expired = fmt.Errorf("git %s %w of %s", strings.Join(args, " "), errReadLimit, r.limit)
	return r.expired
}
