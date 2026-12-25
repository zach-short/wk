package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
)

func outdatedSlot(t *testing.T) (testrepo.Fixture, *Env, *bytes.Buffer, string) {
	t.Helper()
	f := testrepo.New(t)
	f.Write(t, ".gitignore", "node_modules/\n.env\n.next/\n.claude/worktrees/\nscratch/\n")
	f.Commit(t, "ignore scratch")
	log := &bytes.Buffer{}
	e := openPool(t, f, log, 1, 0)
	mustFill(t, e)
	return f, e, log, slotsOf(t, e)[0].path
}

func outdate(t *testing.T, e *Env) {
	t.Helper()
	s := slotsOf(t, e)[0]
	s.slot.Shape = "another shape"
	if err := writeSlot(s.marker, s.slot); err != nil {
		t.Fatal(err)
	}
}

func assertKeptAndReplaced(t *testing.T, f testrepo.Fixture, e *Env, log *bytes.Buffer, slot, reason string) {
	t.Helper()
	outdate(t, e)
	log.Reset()
	mustFill(t, e)
	assertStays(t, slot)
	if !strings.Contains(log.String(), "pool: keeping") || !strings.Contains(log.String(), reason) {
		t.Fatalf("log lacks %q:\n%s", reason, log.String())
	}
	if got := len(slotsOf(t, e)); got != 2 {
		t.Fatalf("%d slots, want the kept one and its replacement", got)
	}
	log.Reset()
	mustNew(t, openPool(t, f, log, 1, 0), "31", false)
	assertStays(t, slot)
}

func TestFillKeepsASlotWithAnIgnoredFileThatRemovalWouldLose(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, "scratch/only.md", "only here\n")
	assertKeptAndReplaced(t, f, e, log, slot, "would lose ignored files: scratch/only.md")
}

func TestFillKeepsASlotWithACopiedFileThatWasEdited(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, ".env", "edited\n")
	assertKeptAndReplaced(t, f, e, log, slot, ".env")
}

func TestFillKeepsASlotWithSubmoduleData(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	gd, err := privateGitDir(slot)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "modules/sub/HEAD", "x\n")
	assertKeptAndReplaced(t, f, e, log, slot, "submodule")
}

func TestFillKeepsASlotWhoseIgnoredFilesCannotBeChecked(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, "scratch/locked/only.md", "only here\n")
	locked := filepath.Join(slot, "scratch/locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	assertKeptAndReplaced(t, f, e, log, slot, "could not be checked")
}

func TestFillSetsAsideAFolderOfASlotItRemoves(t *testing.T) {
	t.Parallel()
	_, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, "scratch/build/plan.md", "only here\n")
	original := filepath.Join(physical(slot), "scratch/build")
	outdate(t, e)
	log.Reset()
	mustFill(t, e)
	if _, err := os.Stat(slot); !os.IsNotExist(err) {
		t.Fatalf("the slot stayed:\n%s", log.String())
	}
	assertSetAside(t, e, original, "plan.md", "only here\n", log.String())
}

func TestFillPutsFoldersBackWhenTheRemovalFails(t *testing.T) {
	t.Parallel()
	f, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, "scratch/build/plan.md", "only here\n")
	f.Git(t, "worktree", "lock", slot)
	outdate(t, e)
	log.Reset()
	mustFill(t, e)
	if got := read(t, filepath.Join(slot, "scratch/build/plan.md")); got != "only here\n" {
		t.Fatalf("content = %q", got)
	}
	if left := setAsideEntries(t, e); len(left) != 0 {
		t.Fatalf("left in set-aside: %+v", left)
	}
}

func TestFillKeepsASlotWhileAnotherRemovalHoldsTheLock(t *testing.T) {
	_, e, log, slot := outdatedSlot(t)
	held, err := takeRemovalLock(e.Repo.Primary)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	wait := removalLockWait
	removalLockWait = time.Millisecond
	defer func() { removalLockWait = wait }()
	outdate(t, e)
	log.Reset()
	mustFill(t, e)
	assertStays(t, slot)
}

func setAsideOne(t *testing.T, e *Env) (folder setAsideFolder, original string) {
	t.Helper()
	original = filepath.Join(physical(t.TempDir()), "gone", "build")
	writeIn(t, original, "plan.md", "only here\n")
	folder, err := e.setAside(original)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(original)); err != nil {
		t.Fatal(err)
	}
	return folder, original
}

func TestRestoreMovesAnEntryBackAndListShowsIt(t *testing.T) {
	t.Parallel()
	e := open(t, testrepo.New(t), io.Discard)
	folder, original := setAsideOne(t, e)
	name := filepath.Base(folder.entry)
	var out bytes.Buffer
	if err := e.ListSetAside(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{name, "unfinished", "never", original} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("list lacks %q:\n%s", want, out.String())
		}
	}
	if err := e.RestoreSetAside(io.Discard, name); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(original, "plan.md")); got != "only here\n" {
		t.Fatalf("content = %q", got)
	}
	if _, err := os.Lstat(folder.entry); !os.IsNotExist(err) {
		t.Fatalf("the entry stayed: %v", err)
	}
}

func TestRestoreRefusesToOverwriteAndKeepsTheEntry(t *testing.T) {
	blockers := map[string]func(t *testing.T, original string){
		"file":             func(t *testing.T, o string) { writeIn(t, filepath.Dir(o), "build", "mine\n") },
		"empty directory":  func(t *testing.T, o string) { mkdir(t, o) },
		"dangling symlink": func(t *testing.T, o string) { mkdir(t, filepath.Dir(o)); link(t, "nowhere", o) },
	}
	for name, block := range blockers {
		t.Run(name, func(t *testing.T) {
			e := open(t, testrepo.New(t), io.Discard)
			folder, original := setAsideOne(t, e)
			block(t, original)
			if err := e.RestoreSetAside(io.Discard, filepath.Base(folder.entry)); err == nil {
				t.Fatal("restore overwrote the path")
			}
			read(t, filepath.Join(folder.moved(), "plan.md"))
			if err := renameExclusive(folder.moved(), original); err == nil {
				t.Fatal("the rename itself overwrote the path")
			}
		})
	}
}

func TestRestoreRefusesANameThatIsNotAnEntry(t *testing.T) {
	t.Parallel()
	e := open(t, testrepo.New(t), io.Discard)
	folder, _ := setAsideOne(t, e)
	name := filepath.Base(folder.entry)
	link(t, folder.entry, filepath.Join(e.setAsideDir(), "linked"))
	for _, bad := range []string{"", ".", "..", "../" + name, name + "/", folder.entry, "linked", "absent"} {
		if err := e.RestoreSetAside(io.Discard, bad); err == nil {
			t.Fatalf("restored %q", bad)
		}
	}
	read(t, filepath.Join(folder.moved(), "plan.md"))
}

func TestRestoreRefusesATargetInAGitOrStateDirectory(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := open(t, f, io.Discard)
	for _, original := range []string{filepath.Join(f.Repo, ".git", "build"), filepath.Join(e.State, "build")} {
		folder, moved := setAsideOne(t, e)
		folder.record.Original = original
		if err := writeSetAsideRecord(folder); err != nil {
			t.Fatalf("%s: %v", moved, err)
		}
		if err := e.RestoreSetAside(io.Discard, filepath.Base(folder.entry)); err == nil {
			t.Fatalf("restored to %s", original)
		}
		read(t, filepath.Join(folder.moved(), "plan.md"))
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAnInterruptedTrialWithAnIgnoredFileIsKept(t *testing.T) {
	t.Parallel()
	_, e, _, slot := outdatedSlot(t)
	writeIn(t, slot, "scratch/only.md", "only here\n")
	err := e.removeInterruptedTrial(slot)
	if err == nil || !strings.Contains(err.Error(), "would lose ignored files: scratch/only.md") {
		t.Fatalf("err = %v", err)
	}
	assertStays(t, slot)
}
