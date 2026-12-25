package wk

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

func shortRemovalLockWait(t *testing.T, wait time.Duration) {
	t.Helper()
	before := removalLockWait
	removalLockWait = wait
	t.Cleanup(func() { removalLockWait = before })
}

func TestAHeldRemovalLockKeepsTheWorktreeAndDeletesNothing(t *testing.T) {
	f, e, dir := ignoring(t, "build/")
	writeIn(t, dir, "build/out.js", "built\n")
	old := finishedEntry(t, e, filepath.Join(dir, "gone/build"))
	e.clock = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
	lock, err := takeRemovalLock(e.Repo.Primary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	shortRemovalLockWait(t, 100*time.Millisecond)
	var out bytes.Buffer
	if err := e.GCApply(&out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil {
		t.Fatal("the hook removed it")
	}
	assertStays(t, filepath.Join(dir, "build/out.js"))
	assertStays(t, old.moved())
}

func TestTheHookListsIgnoredFilesAfterItGetsTheLock(t *testing.T) {
	f, e, dir := ignoring(t, ".env")
	lock, err := takeRemovalLock(e.Repo.Primary)
	if err != nil {
		t.Fatal(err)
	}
	input := removeInput(t, dir)
	done := make(chan error, 1)
	go func() {
		_, err := WorktreeRemove(f.Home, input)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	writeIn(t, dir, ".env", "only here\n")
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("the hook removed it")
	}
	assertStays(t, filepath.Join(dir, ".env"))
}

func TestTheHookKeepsAWorktreeWithAnInitializedSubmodule(t *testing.T) {
	for name, change := range map[string]bool{"clean": false, "changed": true} {
		t.Run(name, func(t *testing.T) {
			f, _, dir := ignoring(t)
			sub := commitSubmodule(t, dir)
			mustGit(t, dir, "commit", "--quiet", "-m", "add sub")
			exclude, err := gitx.Run(sub, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(exclude, []byte("untracked.env\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeIn(t, dir, "sub/untracked.env", "only here\n")
			if got, err := gitx.Run(dir, "status", "--porcelain"); err != nil || got != "" {
				t.Fatalf("not clean: %q %v", got, err)
			}
			if change {
				writeIn(t, dir, "half.ts", "half\n")
			}
			_, err = WorktreeRemove(f.Home, removeInput(t, dir))
			if err == nil || !strings.Contains(err.Error(), "submodule") {
				t.Fatalf("err = %v", err)
			}
			assertStays(t, filepath.Join(dir, "sub/untracked.env"))
		})
	}
}

func TestAStateDirectoryInsideTheWorktreeIsRefused(t *testing.T) {
	_, e, dir := ignoring(t, "build/")
	writeIn(t, dir, "build/plan.md", "only here\n")
	link(t, dir, filepath.Join(t.TempDir(), "alias"))
	states := []string{filepath.Join(dir, "state"), filepath.Join(dir, "not/yet/made")}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir)))); err == nil {
		states = append(states, filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir)), "state"))
	}
	for _, state := range states {
		e.State = state
		if _, err := e.setAsideAll(dir, []string{"build"}); err == nil {
			t.Fatalf("set aside into %s", state)
		}
		assertStays(t, filepath.Join(dir, "build/plan.md"))
	}
}

func finishedEntry(t *testing.T, e *Env, original string) setAsideFolder {
	t.Helper()
	writeIn(t, original, "o", "o\n")
	f, err := e.setAside(original)
	if err != nil {
		t.Fatal(err)
	}
	marked, err := markRemovalFinished([]setAsideFolder{f})
	if err != nil {
		t.Fatal(err)
	}
	return marked[0]
}

func TestOnlyAFinishedRemovalExpiresAndEveryEntryIsListed(t *testing.T) {
	_, e, dir := ignoring(t)
	writeIn(t, dir, "killed/build/k", "k\n")
	killed, err := e.setAside(filepath.Join(dir, "killed/build"))
	if err != nil {
		t.Fatal(err)
	}
	done := finishedEntry(t, e, filepath.Join(dir, "done/build"))
	bare := filepath.Join(e.State, "set-aside", "bare")
	writeIn(t, bare, "file", "x\n")
	var dry bytes.Buffer
	if err := e.GC(&dry); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{killed.moved(), done.entry, done.deletionDate(), bare} {
		if !strings.Contains(dry.String(), want) {
			t.Fatalf("dry run lacks %s:\n%s", want, dry.String())
		}
	}
	e.clock = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
	output := apply(t, e)
	assertStays(t, filepath.Join(killed.moved(), "k"))
	assertStays(t, filepath.Join(bare, "file"))
	if _, err := os.Lstat(done.entry); !os.IsNotExist(err) {
		t.Fatalf("the finished entry stays: %v", err)
	}
	for _, want := range []string{"deleted expired set-aside " + done.entry, killed.moved(), bare} {
		if !strings.Contains(output, want) {
			t.Fatalf("output lacks %s:\n%s", want, output)
		}
	}
}

func TestOnlyASuccessfulRemovalMarksItsEntryFinished(t *testing.T) {
	removals := map[string]func(t *testing.T, f testrepo.Fixture, e *Env, dir string){
		"gc": func(t *testing.T, _ testrepo.Fixture, e *Env, _ string) { apply(t, e) },
		"hook": func(t *testing.T, f testrepo.Fixture, _ *Env, dir string) {
			if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			f, e, dir := ignoring(t, "build/")
			writeIn(t, dir, "build/out.js", "built\n")
			remove(t, f, e, dir)
			if got := setAsideEntries(t, e); len(got) != 1 || !got[0].record.RemovalFinished {
				t.Fatalf("set aside %+v", got)
			}
		})
	}
}
