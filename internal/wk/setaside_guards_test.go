package wk

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

// commitOnlyInHeadLog makes a commit that the HEAD log of dir names and no branch log does.
func commitOnlyInHeadLog(t *testing.T, dir string) string {
	t.Helper()
	branch := testrepo.Git(t, dir, "branch", "--show-current")
	testrepo.Git(t, dir, "switch", "--quiet", "--detach")
	writeIn(t, dir, "detached.txt", "detached\n")
	commitIn(t, dir, "detached")
	commit := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "switch", "--quiet", branch)
	return commit
}

func TestADetachedCommitOutlivesTheLogThatNamesIt(t *testing.T) {
	t.Parallel()
	f, e, dir := ignoring(t)
	commit := commitOnlyInHeadLog(t, dir)
	apply(t, e)
	entry := onlyEntry(t, e)
	assertCommitSurvivesCollection(t, f, commit)

	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	if got := f.Git(t, "for-each-ref", "--format=%(objectname)", entry.pins()); got != commit {
		t.Fatalf("pins after the restore = %q, want %s, which no log names any more", got, commit)
	}
	assertCommitSurvivesCollection(t, f, commit)
}

func TestAPathThatIsTakenDuringTheRemovalIsNotOverwritten(t *testing.T) {
	t.Parallel()
	f, e, dir := ignoring(t)
	w, found := worktreeAt(f.Repo, dir)
	if !found {
		t.Fatalf("git does not list %s", dir)
	}
	_, err := e.setAsideWorktree(w, func(string) error {
		writeIn(t, dir, "new.txt", "of another program\n")
		return errors.New("a late change")
	})
	if err == nil {
		t.Fatal("the removal passed")
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 || names[0].Name() != "new.txt" {
		t.Fatalf("the new folder has %v, %v; want only new.txt", names, err)
	}
	if moved := onlyEntry(t, e).moved(); testrepo.Git(t, moved, "rev-parse", "HEAD") != w.Head {
		t.Fatalf("%s is not the worktree", moved)
	}

	if err := os.Rename(dir, filepath.Join(t.TempDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	e.recoverStopped()
	assertUntouched(t, e, dir)
}

func innerWorktree(t *testing.T, f testrepo.Fixture, dir string) string {
	t.Helper()
	inner := filepath.Join(dir, "node_modules", "inner")
	f.Git(t, "worktree", "add", "--quiet", "-b", "inner", inner)
	return inner
}

func TestAWorktreeWithAnotherWorktreeInItIsKept(t *testing.T) {
	t.Parallel()
	removals := map[string]func(*Env, testrepo.Fixture, string) error{
		"hook": func(_ *Env, f testrepo.Fixture, dir string) error {
			_, err := WorktreeRemove(f.Home, removeInput(t, dir))
			return err
		},
		"one": func(e *Env, _ testrepo.Fixture, dir string) error {
			w, _ := worktreeAt(e.Repo.Primary, dir)
			_, err := e.setAsideWorktree(w, func(string) error { return nil })
			return err
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, e, dir := ignoring(t, "node_modules/")
			inner := innerWorktree(t, f, dir)
			writeIn(t, dir, "README.md", "a visible change\n")
			if err := remove(e, f, dir); err == nil || !strings.Contains(err.Error(), "another worktree is in it") {
				t.Fatalf("the removal gave %v", err)
			}
			assertStays(t, dir)
			assertClean(t, inner)
			if entries := setAsideEntries(t, e); len(entries) != 0 {
				t.Fatalf("set aside %+v", entries)
			}
		})
	}
}

func TestAWorktreeThatIsAddedInsideDuringTheMoveComesBack(t *testing.T) {
	f, e, dir := ignoring(t, "node_modules/")
	inner := filepath.Join(dir, "node_modules", "inner")
	fired := filepath.Join(t.TempDir(), "fired")
	gitShim(t, fmt.Sprintf("case \"$all\" in *' worktree move '*) if [ ! -e '%s' ]; then : > '%s'; \"$REAL\" -C '%s' worktree add --quiet -b inner '%s'; fi;; esac", fired, fired, f.Repo, inner))
	w, _ := worktreeAt(f.Repo, dir)
	if _, err := e.setAsideWorktree(w, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "another worktree is in it") {
		t.Fatalf("the removal gave %v", err)
	}
	assertStays(t, dir)
	assertClean(t, inner)
}

func TestARecoveryThatCannotReadTheTipKeepsTheEntry(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	orphan(t, f, "worktree-loose", false)
	tip := f.Git(t, "rev-parse", "worktree-loose")
	apply(t, e)
	stopped := onlyEntry(t, e)
	stopped.record.RemovalFinished = false
	if err := writeSetAsideRecord(stopped); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(broken, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitShim(t, "case \"$all\" in *' for-each-ref '*/tip' '*) [ ! -e '"+broken+"' ] || exit 1;; esac")
	e.recoverStopped()
	entry := onlyEntry(t, e)
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if err := e.RestoreSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
	if got := f.Git(t, "rev-parse", "worktree-loose"); got != tip {
		t.Fatalf("the branch is at %s, want %s", got, tip)
	}
}

// returnsToStart are the ways to leave a detached commit so that only the HEAD log names it.
var returnsToStart = map[string][]string{
	"checkout": {"checkout", "--quiet"},
	"switch":   {"switch", "--quiet", "--detach"},
	"reset":    {"reset", "--quiet", "--hard"},
}

func commitAndReturn(t *testing.T, dir string, back []string) string {
	t.Helper()
	start := testrepo.Git(t, dir, "rev-parse", "HEAD")
	writeIn(t, dir, "work.md", "only here\n")
	commitIn(t, dir, "work")
	commit := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, append(back, start)...)
	return commit
}

func TestASlotThatIsRemovedKeepsTheCommitsOfItsLog(t *testing.T) {
	t.Parallel()
	for name, back := range returnsToStart {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, e, log, slot := outdatedSlot(t)
			commit := commitAndReturn(t, slot, back)
			outdate(t, e)
			mustFill(t, e)
			if exists(slot) {
				t.Fatalf("the slot stayed:\n%s", log)
			}
			if onlyEntry(t, e); !strings.Contains(log.String(), "only its log names commit "+shortHash(commit)) {
				t.Fatalf("log:\n%s", log)
			}
			assertCommitSurvivesCollection(t, f, commit)
		})
	}
}

func TestAnUnfinishedTrialThatIsRemovedKeepsTheCommitsOfItsLog(t *testing.T) {
	t.Parallel()
	f, e, _, _ := gateFixture(t, "1")
	dir := e.TrialDir()
	f.Git(t, "worktree", "add", "--quiet", "--detach", dir, "main")
	writeIn(t, e.State, "trial.making", dir+"\n")
	commit := commitAndReturn(t, dir, returnsToStart["checkout"])
	if err := e.withTrial(gitOut(t, f.Repo, "rev-parse", "main^{tree}"), func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := checkTrialMarker(dir); err != nil {
		t.Fatal(err)
	}
	onlyEntry(t, e)
	assertCommitSurvivesCollection(t, f, commit)
}

func TestAnOutdatedSlotLeavesNoEntryAlsoAfterAFetch(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	remote := filepath.Join(t.TempDir(), "remote")
	f.Git(t, "clone", "--quiet", f.Repo, remote)
	writeIn(t, remote, "upstream.md", "upstream\n")
	commitIn(t, remote, "upstream")
	f.Git(t, "remote", "add", "upstream", remote)
	testrepo.Git(t, slot, "fetch", "--quiet", "upstream")
	outdate(t, e)
	mustFill(t, e)
	if exists(slot) {
		t.Fatalf("the slot stayed:\n%s", log)
	}
	if entries := setAsideEntries(t, e); len(entries) != 0 {
		t.Fatalf("entries pile up: %+v\n%s", entries, log)
	}
	if left := f.Git(t, "for-each-ref", gitx.RetiredRefs); left != "" {
		t.Fatalf("references stay:\n%s", left)
	}
}

func TestASlotFileThatComesBeforeItsEntryIsSettledIsKept(t *testing.T) {
	_, e, log, slot := outdatedSlot(t)
	outdate(t, e)
	fired := filepath.Join(t.TempDir(), "fired")
	moved := filepath.Join(e.setAsideDir(), "*", setAsideWorktreeName, filepath.Base(slot))
	gitShim(t, fmt.Sprintf("case \"$all\" in *' rev-list --ignore-missing '*) for d in %s; do if [ -d \"$d\" ] && [ ! -e '%s' ]; then : > '%s'; echo late > \"$d/late.md\"; fi; done;; esac", moved, fired, fired))
	mustFill(t, e)
	if !exists(fired) {
		t.Fatal("the late write never ran")
	}
	if got := read(t, filepath.Join(onlyEntry(t, e).moved(), "late.md")); got != "late\n" {
		t.Fatalf("late.md = %q\n%s", got, log)
	}
}

func TestAMoveOntoATakenPathLeavesTheWorktreeAndThePath(t *testing.T) {
	t.Parallel()
	for name, take := range map[string]func(target string) error{
		"folder": func(target string) error { return os.Mkdir(target, 0o755) },
		"folder with a file": func(target string) error {
			return errors.Join(os.Mkdir(target, 0o755), os.WriteFile(filepath.Join(target, "mine"), nil, 0o644))
		},
		"file":             func(target string) error { return os.WriteFile(target, nil, 0o644) },
		"link to a folder": func(target string) error { return os.Symlink(filepath.Dir(target), target) },
		"link to nothing":  func(target string) error { return os.Symlink(target+"-absent", target) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, e, dir := ignoring(t)
			writeIn(t, dir, "late.txt", "only copy\n")
			target := filepath.Join(t.TempDir(), "target")
			if err := take(target); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(target)
			if err != nil {
				t.Fatal(err)
			}

			if err := e.moveWorktree(dir, target); !errors.Is(err, errExists) {
				t.Fatalf("the move gave %v; want %v", err, errExists)
			}

			if got := read(t, filepath.Join(dir, "late.txt")); got != "only copy\n" {
				t.Fatalf("late.txt = %q", got)
			}
			if _, found := worktreeAt(f.Repo, dir); !found {
				t.Fatalf("git does not list %s", dir)
			}
			if after, err := os.Lstat(target); err != nil || !os.SameFile(before, after) {
				t.Fatalf("the thing at the target changed: %v", err)
			}
		})
	}
}
