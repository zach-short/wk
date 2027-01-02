package wk

import (
	"bytes"
	"fmt"
	"io"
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

const hungGitLife = 300 * time.Second

// hangGit puts a git first on PATH that never answers a call whose arguments match the shell
// pattern, and passes every other call to the real git. It returns a check that every git it
// hung has ended. It changes PATH, so its caller must not be parallel.
func hangGit(t *testing.T, pattern string) (assertEnded func()) {
	t.Helper()
	return hangGitAfter(t, pattern, 0)
}

// hangGitAfter is hangGit, but the first passes calls that match are answered.
func hangGitAfter(t *testing.T, pattern string, passes int) (assertEnded func()) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	pids, calls := filepath.Join(bin, "pids"), filepath.Join(bin, "calls")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n%s) echo >>%q\n\tif [ $(/usr/bin/wc -l <%q) -gt %d ]; then echo $$ >>%q; exec /bin/sleep %d; fi ;;\nesac\nexec %q \"$@\"\n", pattern, calls, calls, passes, pids, int(hungGitLife.Seconds()), real)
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
	start := time.Now()
	err := e.GCApply(&out)
	if took := time.Since(start); took > hungGitLife/2 {
		t.Fatalf("apply took %s, so it waited for the hung git", took)
	}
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

func TestGCReportsAHungReadOfTheSecondCheckOfAHeldFile(t *testing.T) {
	f := testrepo.New(t)
	writeIn(t, f.Repo, "finding.md", "a finding\n")
	commitIn(t, f.Repo, "finding")
	e := idle(t, f)
	e.gitReadLimit = testReadLimit
	dir := addWorktree(t, f, "audit")
	testrepo.Git(t, dir, "reset", "--quiet", "HEAD~1")
	writeIn(t, dir, "finding.md", "a finding\n")
	// The judgment and the re-judgment read the blob before the second check does.
	assertEnded := hangGitAfter(t, `*"cat-file blob"*`, 2)

	out := applyWithHungRead(t, e)

	assertEnded()
	assertStays(t, filepath.Join(dir, "finding.md"))
	if !strings.Contains(out, "cat-file blob") || strings.Contains(out, "changed after it was judged") {
		t.Fatalf("apply did not name the hung read:\n%s", out)
	}
}

func TestOpenForGCFailsWhenTheReadThatRecordsTheCheckoutHangs(t *testing.T) {
	f := testrepo.New(t)
	testrepo.Git(t, f.Repo, "init", "--quiet", "--separate-git-dir", filepath.Join(f.Root, "separate.git"))
	assertEnded := hangGit(t, `*"rev-parse --show-toplevel"*`)

	_, err := openWith(gitx.NewReader(testReadLimit), f.Home, f.Repo, io.Discard)

	assertEnded()
	if err == nil || !strings.Contains(err.Error(), "--show-toplevel passed its time limit") {
		t.Fatalf("err = %v", err)
	}
}

func TestRestoreEndsAHungRead(t *testing.T) {
	for name, passes := range map[string]int{"the removal lock": 0, "the restore target": 1} {
		t.Run(name, func(t *testing.T) {
			e := open(t, testrepo.New(t), io.Discard)
			e.gitReadLimit = testReadLimit
			folder, _ := setAsideOne(t, e)
			assertEnded := hangGitAfter(t, `*"--git-common-dir"*`, passes)

			err := e.RestoreSetAside(io.Discard, filepath.Base(folder.entry))

			assertEnded()
			if err == nil || !strings.Contains(err.Error(), "passed its time limit") {
				t.Fatalf("err = %v", err)
			}
			read(t, filepath.Join(folder.moved(), "plan.md"))
		})
	}
}
