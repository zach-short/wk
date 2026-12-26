package wk

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

// Long enough that no healthy git read on a loaded machine passes it.
const testReadLimit = 5 * time.Second

// hangGit puts a git first on PATH that never answers a call whose arguments match the shell
// pattern, and passes every other call to the real git. It returns a check that every git it
// hung has ended. It changes PATH, so its caller must not be parallel.
func hangGit(t *testing.T, pattern string) (assertEnded func()) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	pids := filepath.Join(bin, "pids")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n%s) echo $$ >>%q; exec /bin/sleep 300 ;;\nesac\nexec %q \"$@\"\n", pattern, pids, real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() {
		t.Helper()
		hung := strings.Fields(read(t, pids))
		if len(hung) == 0 {
			t.Fatal("no git call hung")
		}
		for _, field := range hung {
			pid, err := strconv.Atoi(field)
			if err != nil {
				t.Fatal(err)
			}
			if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
				t.Fatalf("git process %d is still there: %v", pid, err)
			}
		}
	}
}

func applyWithHungRead(t *testing.T, e *Env) string {
	t.Helper()
	var out bytes.Buffer
	err := e.GCApply(&out)
	if err == nil || !strings.Contains(err.Error(), "passed its time limit") {
		t.Fatalf("apply did not fail on the hung read: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestGCKeepsAWorktreeWhoseReadHangsAndGoesOn(t *testing.T) {
	// Each pattern hangs one read of the worktree "hung" whose failure gc otherwise ignores or
	// turns into an answer.
	reads := map[string]string{
		"git directory":   `*"/hung rev-parse --absolute-git-dir"`,
		"changes":         `*"/hung diff --name-only"*`,
		"reflog":          `*"/hung reflog -1"*`,
		"ignored files":   `*"/hung ls-files --others --ignored"*`,
		"ancestor of one": `*"merge-base --is-ancestor $HUNG_HEAD "*`,
	}
	for name, pattern := range reads {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			e.gitReadLimit = testReadLimit
			hung, landed := addWorktree(t, f, "hung"), addWorktree(t, f, "landed")
			writeIn(t, hung, "unique.txt", "only on this branch\n")
			commitIn(t, hung, "work")
			t.Setenv("HUNG_HEAD", testrepo.Git(t, hung, "rev-parse", "HEAD"))
			assertEnded := hangGit(t, pattern)

			out := applyWithHungRead(t, e)

			assertEnded()
			assertStays(t, hung)
			assertGone(t, f, landed)
			if !gitx.BranchExists(f.Repo, "worktree-hung") {
				t.Fatalf("the branch of the unknown worktree was deleted\n%s", out)
			}
			if !strings.Contains(out, "so its state is unknown") {
				t.Fatalf("apply did not report the hung read:\n%s", out)
			}
		})
	}
}

func TestGCKeepsABranchWhoseReadHangsAndGoesOn(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	e.gitReadLimit = testReadLimit
	orphan(t, f, "worktree-hung", false)
	orphan(t, f, "worktree-landed", false)
	assertEnded := hangGit(t, `*"reflog -1"*"refs/heads/worktree-hung"`)

	out := applyWithHungRead(t, e)

	assertEnded()
	if !gitx.BranchExists(f.Repo, "worktree-hung") || gitx.BranchExists(f.Repo, "worktree-landed") {
		t.Fatalf("want worktree-hung kept and worktree-landed deleted:\n%s", out)
	}
}

func TestGCRemovesNothingWhenTheListOfWorktreesHangs(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	e.gitReadLimit = testReadLimit
	dir := addWorktree(t, f, "landed")
	assertEnded := hangGit(t, `*"worktree list"*`)

	applyWithHungRead(t, e)

	assertEnded()
	assertStays(t, dir)
}
