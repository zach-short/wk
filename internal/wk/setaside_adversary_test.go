package wk

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

// gitShim puts a git before the real one. It runs script each time, with the arguments in "$all" and
// the real git in $REAL.
func gitShim(t *testing.T, script string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	body := "#!/bin/sh\nREAL='" + real + "'\nall=\" $* \"\n" + script + "\nexec \"$REAL\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// commitOnlyInLog makes a commit in dir that only the HEAD log names afterwards.
func commitOnlyInLog(t *testing.T, dir, name string) string {
	t.Helper()
	before := testrepo.Git(t, dir, "rev-parse", "HEAD")
	writeIn(t, dir, name, name+"\n")
	commitIn(t, dir, name)
	commit := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "reset", "--quiet", "--hard", before)
	return commit
}

func assertCommitSurvivesCollection(t *testing.T, f testrepo.Fixture, commit string) {
	t.Helper()
	f.Git(t, "worktree", "prune", "--expire=now")
	f.Git(t, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	f.Git(t, "gc", "--quiet", "--prune=now")
	if _, err := gitx.Run(f.Repo, "cat-file", "-e", commit+"^{commit}"); err != nil {
		t.Fatalf("commit %s is lost: %v", commit, err)
	}
}

func onlyEntry(t *testing.T, e *Env) setAsideFolder {
	t.Helper()
	entries := setAsideEntries(t, e)
	if len(entries) != 1 {
		t.Fatalf("set aside %+v; want one entry", entries)
	}
	return entries[0]
}

func TestRestoreGivesBackTheWholeWorktreeAndItsBranch(t *testing.T) {
	f, e, dir := ignoring(t, "node_modules/")
	branch := testrepo.Git(t, dir, "branch", "--show-current")
	writeIn(t, dir, "node_modules/app/.git/HEAD", "ref: refs/heads/main\n")
	lost := commitOnlyInLog(t, dir, "amended.txt")
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "agent-notes.md", "private\n")
	writeIn(t, gd, "COMMIT_EDITMSG", "a draft\n")
	f.Git(t, "config", "branch."+branch+".description", "two\nlines")
	f.Git(t, "config", "branch."+branch+".remote", ".")
	testrepo.Git(t, dir, "update-index", "--assume-unchanged", "README.md")
	tip := testrepo.Git(t, dir, "rev-parse", "HEAD")
	log := f.Git(t, "reflog", "show", "--format=%H %gs", branch)

	apply(t, e)
	assertGone(t, f, dir)
	if gitx.BranchExists(f.Repo, branch) || f.Git(t, "config", "--default", "", "branch."+branch+".remote") != "" {
		t.Fatal("the branch or its settings stay")
	}
	assertCommitSurvivesCollection(t, f, lost)

	entry := onlyEntry(t, e)
	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	assertUntouched(t, e, dir)
	for path, want := range map[string]string{
		filepath.Join(dir, "node_modules/app/.git/HEAD"): "ref: refs/heads/main\n",
		filepath.Join(gd, "agent-notes.md"):              "private\n",
		filepath.Join(gd, "COMMIT_EDITMSG"):              "a draft\n",
	} {
		if got := read(t, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	if got := testrepo.Git(t, dir, "branch", "--show-current"); got != branch {
		t.Errorf("on branch %q, want %q", got, branch)
	}
	if got := f.Git(t, "rev-parse", branch); got != tip {
		t.Errorf("tip = %s, want %s", got, tip)
	}
	if got := f.Git(t, "reflog", "show", "--format=%H %gs", branch); !strings.HasSuffix(got, log) {
		t.Errorf("log =\n%s\nwant it to end with\n%s", got, log)
	}
	if got := f.Git(t, "config", "branch."+branch+".description"); got != "two\nlines" {
		t.Errorf("description = %q", got)
	}
	if got := testrepo.Git(t, dir, "ls-files", "-v", "README.md"); !strings.HasPrefix(got, "h ") {
		t.Errorf("index flag lost: %q", got)
	}
	assertCommitHeld(t, dir, lost)
}

func assertCommitHeld(t *testing.T, dir, commit string) {
	t.Helper()
	if held := testrepo.Git(t, dir, "rev-list", "--all", "--reflog"); !strings.Contains(held, commit) {
		t.Fatalf("neither a log nor a reference holds %s", commit)
	}
}

// Each script runs once, between the last judgment and the move.
func TestALateWriteMovesWithTheWorktreeOrPutsItBack(t *testing.T) {
	cases := map[string]struct {
		script string
		proof  string
		back   bool
	}{
		"ignored file":      {"echo late > \"$WT/late.local\"", "late.local", true},
		"file in a cache":   {"echo late > \"$WT/node_modules/f\"", "node_modules/f", false},
		"nested repository": {"\"$REAL\" init -q \"$WT/node_modules/n\"", "node_modules/n/.git/HEAD", false},
		"edit":              {"echo late > \"$WT/README.md\"", "README.md", true},
		"hidden edit":       {"\"$REAL\" -C \"$WT\" update-index --assume-unchanged README.md; echo late > \"$WT/README.md\"", "README.md", true},
		"private reference": {"\"$REAL\" -C \"$WT\" update-ref refs/worktree/only HEAD", "README.md", true},
		"switch and back":   {"\"$REAL\" -C \"$WT\" checkout -q --detach; \"$REAL\" -C \"$WT\" checkout -q -", "README.md", true},
		"commit":            {"\"$REAL\" -C \"$WT\" -c user.name=a -c user.email=a@b.invalid commit -q --no-verify --allow-empty -m late", "README.md", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, e, dir := ignoring(t, "node_modules/", "*.local")
			writeIn(t, dir, "node_modules/m.js", "dependency\n")
			fired := filepath.Join(t.TempDir(), "fired")
			gitShim(t, fmt.Sprintf("WT='%s'\ncase \"$all\" in *' worktree move '*) if [ ! -e '%s' ]; then : > '%s'; %s; fi;; esac", dir, fired, fired, c.script))
			output := apply(t, e)
			if !exists(fired) {
				t.Fatal("the late write never ran")
			}
			if c.back {
				assertUntouched(t, e, dir)
				read(t, filepath.Join(dir, c.proof))
				if !gitx.BranchExists(f.Repo, testrepo.Git(t, dir, "branch", "--show-current")) {
					t.Fatalf("the branch is gone:\n%s", output)
				}
				return
			}
			read(t, filepath.Join(onlyEntry(t, e).moved(), c.proof))
		})
	}
}

func TestAProcessThatStartsLatePutsTheWorktreeBack(t *testing.T) {
	_, e, dir := ignoring(t)
	j := expect(t, e, dir, Removable, "clean and idle")
	_, err := e.setAsideWorktree(j.Worktree, func(moved string) error {
		cmd := exec.Command("/bin/sleep", "30")
		cmd.Dir = moved
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return e.refuseChangeSince(j, moved)
	})
	if !isRefusal(err) || !strings.Contains(err.Error(), "a process is working in it") {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, e, dir)
}

func TestAnOpenFileKeepsTheWorktree(t *testing.T) {
	_, e, dir := ignoring(t)
	file, err := os.Open(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	expect(t, e, dir, Kept, "a process is working in it")
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	expect(t, e, dir, Removable, "clean and idle")
}

// The shim kills the process group of the test's child, as a lost power supply or a kill -9 would.
func TestAKilledRemovalIsRepairedFromEveryStep(t *testing.T) {
	for _, step := range []string{"worktree lock", "worktree move", "update-ref --create-reflog", "update-ref --no-deref", "config --local --remove-section"} {
		for _, when := range []string{"before", "after"} {
			t.Run(when+" "+step, func(t *testing.T) {
				f, e, dir := ignoring(t, "node_modules/")
				branch := testrepo.Git(t, dir, "branch", "--show-current")
				f.Git(t, "config", "branch."+branch+".remote", ".")
				writeIn(t, dir, "node_modules/keep", "only here\n")
				lost := commitOnlyInLog(t, dir, "lost.txt")
				tip := f.Git(t, "rev-parse", branch)
				killChildAt(t, f, "apply", step, when)

				e.recoverStopped()
				entries := setAsideEntries(t, e)
				for _, entry := range entries {
					if !entry.record.RemovalFinished {
						t.Fatalf("unfinished after the repair: %+v", entry)
					}
					if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
						t.Fatal(err)
					}
				}
				assertUntouched(t, e, dir)
				read(t, filepath.Join(dir, "node_modules/keep"))
				if got := testrepo.Git(t, dir, "rev-parse", "HEAD", branch); got != tip+"\n"+tip {
					t.Fatalf("HEAD and branch = %s, want %s", got, tip)
				}
				if got := testrepo.Git(t, dir, "branch", "--show-current"); got != branch {
					t.Fatalf("on %q, want %q", got, branch)
				}
				if got := testrepo.Git(t, dir, "status", "--porcelain"); got != "" {
					t.Fatalf("not clean: %s", got)
				}
				if got := f.Git(t, "config", "branch."+branch+".remote"); got != "." {
					t.Fatalf("remote = %q", got)
				}
				assertCommitHeld(t, dir, lost)
			})
		}
	}
}

// TestKilledChild is the program that the kill tests start and kill.
func TestKilledChild(t *testing.T) {
	command := strings.Fields(os.Getenv("WK_KILLED_CHILD"))
	if len(command) == 0 {
		t.Skip("only the kill tests run it")
	}
	e := idle(t, testrepo.Fixture{Home: os.Getenv("WK_CHILD_HOME"), Repo: os.Getenv("WK_CHILD_REPO")})
	switch command[0] {
	case "apply":
		_ = e.GCApply(io.Discard)
	case "restore":
		_ = e.RestoreSetAside(io.Discard, command[1])
	case "discard":
		_ = e.DiscardSetAside(io.Discard, command[1])
	}
}

func TestAKilledRestoreIsCompletedFromEveryStep(t *testing.T) {
	for _, step := range []string{"worktree move", "config --local --add", "update-ref --create-reflog", "symbolic-ref", "worktree unlock"} {
		for _, when := range []string{"before", "after"} {
			t.Run(when+" "+step, func(t *testing.T) {
				f, e, dir := ignoring(t)
				branch := testrepo.Git(t, dir, "branch", "--show-current")
				f.Git(t, "config", "branch."+branch+".remote", ".")
				f.Git(t, "config", "branch."+branch+".merge", "refs/heads/main")
				lost := commitOnlyInLog(t, dir, "lost.txt")
				log := f.Git(t, "reflog", "show", "--format=%H %gs", branch)
				apply(t, e)
				killChildAt(t, f, "restore "+onlyEntry(t, e).id(), step, when)

				e.recoverStopped()
				assertUntouched(t, e, dir)
				if got := testrepo.Git(t, dir, "branch", "--show-current"); got != branch {
					t.Fatalf("on %q, want %q", got, branch)
				}
				if got := f.Git(t, "config", "--get-regexp", "^branch\\."+branch+"\\."); strings.Count(got, "\n") != 1 {
					t.Fatalf("settings:\n%s", got)
				}
				if got := f.Git(t, "reflog", "show", "--format=%H %gs", branch); !strings.HasSuffix(got, log) {
					t.Fatalf("log =\n%s\nwant it to end with\n%s", got, log)
				}
				assertCommitHeld(t, dir, lost)
				assertClean(t, dir)
			})
		}
	}
}

func TestAKilledDiscardContinuesFromEveryStep(t *testing.T) {
	for _, step := range []string{"worktree unlock", "worktree remove", "update-ref --create-reflog"} {
		for _, when := range []string{"before", "after"} {
			t.Run(when+" "+step, func(t *testing.T) {
				f, e, _ := ignoring(t)
				apply(t, e)
				entry := onlyEntry(t, e)
				killChildAt(t, f, "discard "+entry.id(), step, when)
				e.recoverStopped()
				if got := setAsideEntries(t, e); len(got) != 0 {
					t.Fatalf("entries stay: %+v", got)
				}
				if left := f.Git(t, "worktree", "list", "--porcelain") + f.Git(t, "for-each-ref", gitx.RetiredRefs); strings.Contains(left, "set-aside") || strings.Contains(left, gitx.RetiredRefs) {
					t.Fatalf("git still has it:\n%s", left)
				}
			})
		}
	}
}

// Passes, a session that takes the worktrees back and a writer run at the same time.
func TestConcurrentPassesAndSessionsLoseNothing(t *testing.T) {
	f := testrepo.New(t)
	names := []string{"one", "two", "three", "four"}
	for _, name := range names {
		addWorktree(t, f, name)
	}
	var running sync.WaitGroup
	start := func(work func()) {
		running.Add(1)
		go func() {
			defer running.Done()
			work()
		}()
	}
	for range 2 {
		start(func() {
			if err := idle(t, f).GCApply(io.Discard); err != nil {
				t.Errorf("gc: %v", err)
			}
		})
	}
	for _, name := range names {
		start(func() {
			input := fmt.Sprintf(`{"name": %q, "cwd": %q}`, name, f.Repo)
			dir, err := WorktreeCreate(f.Home, strings.NewReader(input), io.Discard, nil)
			if err != nil {
				t.Errorf("hook for %s: %v", name, err)
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work of "+name+"\n"), 0o644); err != nil {
				t.Logf("%s was taken from its session before the write: %v", name, err)
			}
		})
	}
	running.Wait()
	e := idle(t, f)
	e.recoverStopped()
	for _, entry := range setAsideEntries(t, e) {
		if !entry.record.RemovalFinished {
			t.Errorf("unfinished: %+v", entry)
		}
	}
	for _, w := range strings.Split(f.Git(t, "worktree", "list", "--porcelain"), "\n\n") {
		if strings.Contains(w, "prunable") || strings.Contains(w, "HEAD 0000") {
			t.Errorf("broken worktree:\n%s", w)
		}
	}
}

func killChildAt(t *testing.T, f testrepo.Fixture, command, step, when string) {
	t.Helper()
	fired := filepath.Join(t.TempDir(), "fired")
	run := ": > '" + fired + "'; kill -9 $PPID; exit 1"
	if when == "after" {
		run = ": > '" + fired + "'; \"$REAL\" \"$@\"; kill -9 $PPID; exit 1"
	}
	before := os.Getenv("PATH")
	gitShim(t, "case \"$all\" in *' "+step+" '*) "+run+";; esac")
	child := exec.Command(os.Args[0], "-test.run=^TestKilledChild$")
	child.Env = append(os.Environ(), "WK_KILLED_CHILD="+command, "WK_CHILD_HOME="+f.Home, "WK_CHILD_REPO="+f.Repo)
	if out, err := child.CombinedOutput(); err == nil {
		t.Fatalf("the child was not killed at %s:\n%s", step, out)
	}
	t.Setenv("PATH", before)
	if !exists(fired) {
		t.Fatalf("the child never reached %s", step)
	}
}

// git renames the folder first and writes its new path after that.
func TestAMoveThatStoppedInsideGitIsRepaired(t *testing.T) {
	_, e, dir := ignoring(t)
	w, _ := worktreeAt(e.Repo.Primary, dir)
	f, err := e.newEntry(setAsideRecord{Worktree: w.Path, Head: w.Head, Branch: w.Branch})
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Git(t, e.Repo.Primary, "worktree", "lock", "--reason", f.lockReason(), dir)
	mkdir(t, filepath.Dir(f.moved()))
	if err := os.Rename(dir, f.moved()); err != nil {
		t.Fatal(err)
	}
	e.recoverStopped()
	assertUntouched(t, e, dir)
	assertClean(t, dir)
}

func TestRestoreOverwritesNeitherAPathNorABranch(t *testing.T) {
	f, e, dir := ignoring(t)
	branch := testrepo.Git(t, dir, "branch", "--show-current")
	apply(t, e)
	entry := onlyEntry(t, e)
	writeIn(t, dir, "new-work.txt", "mine\n")
	if err := e.RestoreSetAside(io.Discard, entry.id()); err == nil || !strings.Contains(err.Error(), "original path") {
		t.Fatalf("err = %v", err)
	}
	if !onlyEntry(t, e).record.RemovalFinished {
		t.Fatal("a refused restore changed the entry")
	}
	if got := read(t, filepath.Join(dir, "new-work.txt")); got != "mine\n" {
		t.Fatalf("content = %q", got)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	f.Write(t, "next.txt", "next\n")
	f.Commit(t, "next")
	f.Git(t, "branch", branch, "main")
	other := f.Git(t, "rev-parse", "main")
	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	if got := f.Git(t, "rev-parse", branch); got != other {
		t.Fatalf("the new branch moved to %s", got)
	}
	if got := testrepo.Git(t, dir, "branch", "--show-current"); got != "" {
		t.Fatalf("on %q, want a detached HEAD", got)
	}
	assertClean(t, dir)
}

func TestALateCheckoutKeepsTheBranch(t *testing.T) {
	for name, late := range map[string]string{
		"before the transaction": "\"$REAL\" -C \"$OTHER\" checkout -q \"$B\"",
		"inside a rebase":        "D=$(\"$REAL\" -C \"$OTHER\" rev-parse --absolute-git-dir); mkdir \"$D/rebase-merge\"; echo \"refs/heads/$B\" > \"$D/rebase-merge/head-name\"",
		"while it still runs":    "D=$(\"$REAL\" -C \"$OTHER\" rev-parse --absolute-git-dir); : > \"$D/index.lock\"",
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			f.Git(t, "branch", "worktree-loose", "main")
			other := addWorktree(t, f, "other")
			f.Git(t, "worktree", "lock", other)
			tip := f.Git(t, "rev-parse", "worktree-loose")
			fired := filepath.Join(t.TempDir(), "fired")
			gitShim(t, fmt.Sprintf("OTHER='%s' B=worktree-loose\ncase \"$all\" in *' update-ref --create-reflog '*) if [ ! -e '%s' ]; then : > '%s'; %s; fi;; esac", other, fired, fired, late))
			apply(t, e)
			if !exists(fired) {
				t.Fatal("the checkout never ran")
			}
			if got := f.Git(t, "rev-parse", "worktree-loose"); got != tip {
				t.Fatalf("the branch is at %s, want %s", got, tip)
			}
			if got := setAsideEntries(t, e); len(got) != 0 {
				t.Fatalf("entries stay: %+v", got)
			}
			if got := f.Git(t, "for-each-ref", gitx.RetiredRefs); got != "" {
				t.Fatalf("pins stay: %s", got)
			}
		})
	}
}

// A checkout that read the branch before the transaction can write its HEAD after the last check.
func TestTheNextCommandHealsACheckoutOfARetiredBranch(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	f.Git(t, "branch", "worktree-loose", "main")
	other, fresh := addWorktree(t, f, "other"), addWorktree(t, f, "fresh")
	f.Git(t, "worktree", "lock", other)
	f.Git(t, "worktree", "lock", fresh)
	tip := f.Git(t, "rev-parse", "worktree-loose")
	apply(t, e)
	if gitx.BranchExists(f.Repo, "worktree-loose") {
		t.Fatal("the branch stays")
	}
	testrepo.Git(t, fresh, "switch", "--quiet", "--orphan", "worktree-loose")
	e.recoverStopped()
	if gitx.BranchExists(f.Repo, "worktree-loose") {
		t.Fatal("a new branch of the same name got the old commit")
	}
	testrepo.Git(t, fresh, "switch", "--quiet", "worktree-fresh")
	testrepo.Git(t, other, "symbolic-ref", "HEAD", "refs/heads/worktree-loose")
	e.recoverStopped()
	if got := f.Git(t, "rev-parse", "worktree-loose"); got != tip {
		t.Fatalf("tip = %s, want %s", got, tip)
	}
	assertClean(t, other)
}

func TestALooseBranchKeepsTheCommitsOfItsLog(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	tree := f.Git(t, "rev-parse", "main^{tree}")
	lost := f.Git(t, "commit-tree", tree, "-p", "main", "-m", "only in the log")
	f.Git(t, "branch", "worktree-loose", lost)
	f.Git(t, "branch", "-f", "worktree-loose", "main")
	apply(t, e)
	if gitx.BranchExists(f.Repo, "worktree-loose") {
		t.Fatal("the branch stays")
	}
	assertCommitSurvivesCollection(t, f, lost)
	entry := onlyEntry(t, e)
	e.clock = func() time.Time { return time.Now().Add(40 * 24 * time.Hour) }
	var out bytes.Buffer
	if err := e.DiscardExpired(&out); err != nil || !strings.Contains(out.String(), "1 commit that main does not hold") {
		t.Fatalf("err = %v, output:\n%s", err, out.String())
	}
	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	if got := f.Git(t, "reflog", "show", "--format=%H", "worktree-loose"); !strings.Contains(got, lost) {
		t.Fatalf("log:\n%s", got)
	}
}

func TestDiscardDeletesOneEntryAndRefusesALateChange(t *testing.T) {
	f, e, dir := ignoring(t, "node_modules/")
	writeIn(t, dir, "node_modules/m.js", "dependency\n")
	apply(t, e)
	entry := onlyEntry(t, e)
	late := filepath.Join(entry.moved(), "node_modules/late.js")
	writeIn(t, entry.moved(), "node_modules/late.js", "late\n")
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{late, filepath.Dir(late)} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.DiscardSetAside(io.Discard, entry.id()); err == nil || !strings.Contains(err.Error(), "changed after the worktree was set aside") {
		t.Fatalf("err = %v", err)
	}
	read(t, late)
	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	apply(t, e)
	entry = onlyEntry(t, e)
	if err := e.DiscardSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	if got := setAsideEntries(t, e); len(got) != 0 || exists(entry.entry) {
		t.Fatalf("entries stay: %+v", got)
	}
	if list := f.Git(t, "worktree", "list", "--porcelain"); strings.Contains(list, "set-aside") {
		t.Fatalf("git still lists it:\n%s", list)
	}
	if refs := f.Git(t, "for-each-ref", gitx.RetiredRefs); refs != "" {
		t.Fatalf("pins stay: %s", refs)
	}
}

func TestADeletionThatStoppedContinues(t *testing.T) {
	f, e, _ := ignoring(t)
	apply(t, e)
	entry, err := e.withdrawEntry(onlyEntry(t, e))
	if err != nil {
		t.Fatal(err)
	}
	entry.record.Deleting = true
	if err := writeSetAsideRecord(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(entry.moved(), ".git")); err != nil {
		t.Fatal(err)
	}
	e.recoverStopped()
	if exists(entry.entry) || strings.Contains(f.Git(t, "worktree", "list", "--porcelain"), "set-aside") {
		t.Fatal("the deletion did not continue")
	}
}

func TestAClaimedOrAdmittedWorktreeIsKept(t *testing.T) {
	f := testrepo.New(t)
	e := open(t, f, io.Discard)
	dir := addWorktree(t, f, "claimed")
	e.clock = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := e.ClaimNone(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	expect(t, e, dir, Kept, "it is claimed for row none")
	if err := e.Release(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	expect(t, e, dir, Removable, "clean and idle")
	if err := os.WriteFile(leasesPath(e.State), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, e, dir, Kept, "its claim could not be read")
}

func TestAPoolSlotIsAdmittedBeforeItLosesItsMarker(t *testing.T) {
	f := testrepo.New(t)
	e := openPool(t, f, io.Discard, 1, 0)
	mustFill(t, e)
	slot := slotsOf(t, e)[0]
	gd := filepath.Dir(slot.marker)
	old := time.Now().Add(-5 * time.Hour)
	for _, p := range []string{filepath.Join(gd, "HEAD"), filepath.Join(gd, "index"), slot.path} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	gitShim(t, "case \"$all\" in *' worktree move '*) exit 1;; esac")
	if err := e.moveSlot(slot, filepath.Join(f.Repo, ".claude/worktrees/wk-9")); err == nil {
		t.Fatal("the move did not fail")
	}
	if exists(slot.marker) {
		t.Fatal("the marker stays")
	}
	expect(t, e, slot.path, Kept, "a session may still be in it")
}

func TestAReusedWorktreeCountsAsActive(t *testing.T) {
	f := testrepo.New(t)
	e := open(t, f, io.Discard)
	dir := addWorktree(t, f, "again")
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	ageActivity := func() {
		for _, p := range []string{filepath.Join(gd, "HEAD"), filepath.Join(gd, "index"), dir} {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
		for _, log := range []string{filepath.Join(gd, "logs/HEAD"), filepath.Join(f.Repo, ".git/logs/refs/heads/worktree-again")} {
			if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	ageActivity()
	expect(t, e, dir, Removable, "clean and idle")
	input := fmt.Sprintf(`{"name": "again", "cwd": %q}`, f.Repo)
	if got, err := WorktreeCreate(f.Home, strings.NewReader(input), io.Discard, nil); err != nil || physical(got) != physical(dir) {
		t.Fatalf("path = %q, err = %v", got, err)
	}
	ageActivity()
	expect(t, e, dir, Kept, "a session may still be in it")
}

func TestAMissingFolderKeepsAnEntryWithPrivateData(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, dir string){
		"staged path": func(t *testing.T, dir string) {
			writeIn(t, dir, "staged.txt", "only in the index\n")
			testrepo.Git(t, dir, "add", "staged.txt")
		},
		"reference": func(t *testing.T, dir string) { testrepo.Git(t, dir, "update-ref", "refs/worktree/only", "HEAD") },
		"commit":    func(t *testing.T, dir string) { commitOnlyInLog(t, dir, "lost.txt") },
		"git setting": func(t *testing.T, dir string) {
			testrepo.Git(t, dir, "config", "extensions.worktreeConfig", "true")
			testrepo.Git(t, dir, "config", "--worktree", "note.value", "x")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			dir := addWorktree(t, f, "gone")
			prepare(t, dir)
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			expect(t, e, dir, Kept, name)
			if err := e.RemoveDead(io.Discard, dir); err == nil || !listed(t, f, dir) {
				t.Fatalf("the entry was cleared: %v", err)
			}
		})
	}
}

func TestClearingOneEntryKeepsTheOthers(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	one, two := addWorktree(t, f, "one"), addWorktree(t, f, "two")
	for _, dir := range []string{one, two} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	clearDead(t, e, one)
	if listed(t, f, one) || !listed(t, f, two) {
		t.Fatal("want only the entry of one cleared")
	}
}

func TestAFailedTransactionLeavesEveryReference(t *testing.T) {
	f := testrepo.New(t)
	tip := f.Git(t, "rev-parse", "main")
	f.Git(t, "branch", "held", "main")
	refused := fmt.Errorf("not now")
	err := gitx.UpdateRefs(f.Repo, []string{"delete refs/heads/held " + tip, "create refs/wk/retired/x/tip " + tip}, func() error { return refused })
	if err == nil || !gitx.BranchExists(f.Repo, "held") || f.Git(t, "for-each-ref", gitx.RetiredRefs) != "" {
		t.Fatalf("err = %v", err)
	}
	if !slices.Contains(strings.Fields(f.Git(t, "for-each-ref", "--format=%(refname)")), "refs/heads/held") {
		t.Fatal("the branch is gone")
	}
}
