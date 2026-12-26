package wk

import (
	"fmt"
	"io"
	"time"

	"github.com/zach-short/wk/internal/gitx"
)

// gcGitReadLimit bounds each git command gc runs to learn a repository's state, so that one
// hung git cannot stop the run. Removals and other writes have no limit.
const gcGitReadLimit = time.Minute

// OpenForGC is Open with the reads that find the repository bounded too.
func OpenForGC(home, dir string, log io.Writer) (*Env, error) {
	return openWith(gitx.NewReader(gcGitReadLimit), home, dir, log)
}

// limitingGitReads returns a copy of e with its own bounded reader. gc takes one for each
// worktree and branch, so that a read that passes its limit makes only that one unknown.
func (e *Env) limitingGitReads() *Env {
	limited := *e
	limited.git = gitx.NewReader(e.gitReadLimit)
	return &limited
}

func unknownState(err error) string {
	return fmt.Sprintf("%s, so its state is unknown", err)
}
