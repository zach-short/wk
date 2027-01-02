package wk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/slot"
	"github.com/zach-short/wk/internal/testrepo"
)

func runCached(t *testing.T, f testrepo.Fixture, dir string) {
	t.Helper()
	f.Write(t, "../home/machine.toml", "[slots.check]\ncapacity = 1\n")
	f.Write(t, "../home/demo.slots.toml", "[[slots.match]]\nspelling = \"true\"\nclass = \"check\"\ncache = true\n")
	errOut, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = errOut.Close() }()
	options := slot.RunOptions{Class: "check", Dir: dir, Home: f.Home, Stdout: errOut, Stderr: errOut, Env: os.Environ()}
	if code := slot.Run(options, []string{"true"}); code != 0 {
		t.Fatalf("wk run: exit %d, %s", code, read(t, errOut.Name()))
	}
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range slot.PrivateNames {
		assertStays(t, filepath.Join(gd, name))
	}
}

func assertNoUnknownFile(t *testing.T, dir string) {
	t.Helper()
	if files, err := privateFiles(nil, dir); err != nil || len(files) != 0 {
		t.Fatalf("unknown private files %q, %v; want none", files, err)
	}
}

func TestTheFilesOfTheRunCacheAreKnown(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "ran")
	runCached(t, f, dir)
	assertNoUnknownFile(t, dir)
	apply(t, e)
	onlyEntry(t, e)
	if output := discardExpired(t, f); len(setAsideEntries(t, e)) != 0 {
		t.Fatalf("the entry stays:\n%s", output)
	}
}

func TestASlotThatUsedTheRunCacheIsDeleted(t *testing.T) {
	f, e, log, slot := outdatedSlot(t)
	assertNoUnknownFile(t, slot)
	runCached(t, f, slot)
	assertNoUnknownFile(t, slot)
	outdate(t, e)
	mustFill(t, e)
	if entries := setAsideEntries(t, e); exists(slot) || len(entries) != 0 {
		t.Fatalf("slot %v, entries %+v\n%s", exists(slot), entries, log)
	}
}
