package gitx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A git that was killed can leave a child of its own holding the output pipes open.
const pipeCloseWait = time.Second

var errReadLimit = errors.New("passed its time limit")

// Reader runs the git commands that only read a repository. A nil or zero Reader has no time
// limit. Once one read passes the limit, every later read through the same Reader fails without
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
	if r == nil || r.limit == 0 {
		return context.Background(), func() {}
	}
	return context.WithTimeout(context.Background(), r.limit)
}

func (r *Reader) expire(args []string) error {
	r.expired = fmt.Errorf("git %s %w of %s", strings.Join(args, " "), errReadLimit, r.limit)
	return r.expired
}
