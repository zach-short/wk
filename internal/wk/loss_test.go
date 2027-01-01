package wk

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestACacheFolderGitDoesNotIgnoreIsSetAsideByEveryRemoval(t *testing.T) {
	for _, removal := range []string{"gc", "hook", "discard"} {
		t.Run(removal, func(t *testing.T) {
			f, e, dir := ignoring(t, ".env", "node_modules/")
			writeIn(t, dir, "test-results/.env", "only here\n")
			writeIn(t, dir, "web/.turbo/.env", "only here\n")
			writeIn(t, dir, ".venv/.gitignore", "*\n")
			writeIn(t, dir, "node_modules/m.js", "dependency\n")
			original := physical(dir)
			if removal == "discard" {
				writeIn(t, dir, "half.ts", "half\n")
			}
			if removal == "gc" {
				expect(t, e, dir, Removable, "clean and idle")
				apply(t, e)
			} else {
				if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err != nil {
					t.Fatal(err)
				}
				e.State = filepath.Join(f.Home, filepath.Base(f.Repo))
			}
			assertGone(t, f, dir)
			var got []string
			for _, folder := range setAsideEntries(t, e) {
				rel, err := filepath.Rel(original, folder.record.Original)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, filepath.ToSlash(rel))
			}
			slices.Sort(got)
			if want := []string{".venv", "test-results", "web/.turbo"}; !slices.Equal(got, want) {
				t.Fatalf("set aside %v; want %v", got, want)
			}
		})
	}
}

func TestASetAsideCacheFolderExpires(t *testing.T) {
	f, e, dir := ignoring(t, ".env")
	writeIn(t, dir, "test-results/.env", "only here\n")
	writeIn(t, dir, "vendored/.env", "only here\n")
	e.Cfg.Template.CloneDirs = []string{"vendored"}
	apply(t, e)
	later := openAt(t, f, 15*24*time.Hour)
	later.State, later.Cfg.Template.CloneDirs = e.State, e.Cfg.Template.CloneDirs
	if out := apply(t, later); strings.Count(out, "deleted expired set-aside") != 2 {
		t.Fatalf("not expired:\n%s", out)
	}
}

func TestACacheSymlinkGitIgnoresIsNotSetAside(t *testing.T) {
	f, e, dir := ignoring(t, "/scratch/*")
	writeIn(t, f.Repo, "elsewhere/kept", "target\n")
	if err := os.Mkdir(filepath.Join(dir, "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(f.Repo, "elsewhere"), filepath.Join(dir, "scratch", ".turbo"))
	folders, err := e.foldersToSetAside(dir)
	if err != nil || len(folders) != 0 {
		t.Fatalf("set aside %v, %v; want none", folders, err)
	}
}

func TestCacheFoldersAreSetAsideWhenGitCannotSayWhichItIgnores(t *testing.T) {
	folders := []string{"node_modules", "web/.turbo"}
	if got := notIgnoredThemselves(nil, t.TempDir(), slices.Clone(folders)); !slices.Equal(got, folders) {
		t.Fatalf("set aside %v; want %v", got, folders)
	}
}

func TestDirectoriesAnIgnoreRuleCoversStillAllowRemoval(t *testing.T) {
	_, e, dir := ignoring(t, "node_modules/", "build/*", "/.turbo", "**/__pycache__/", "scratch/")
	for _, rel := range []string{"web/node_modules/m.js", ".turbo/o", "py/__pycache__/o", "scratch/.venv/o"} {
		writeIn(t, dir, rel, "built\n")
	}
	expect(t, e, dir, Removable, "clean and idle")
	folders, err := e.foldersToSetAside(dir)
	if err != nil || len(folders) != 0 {
		t.Fatalf("set aside %v, %v; want none", folders, err)
	}
	writeIn(t, dir, "build/o", "built\n")
	expect(t, e, dir, Removable, "clean and idle")
}

func TestFillKeepsASlotWithAStagedChangeThatTheFileDoesNotShow(t *testing.T) {
	f := testrepo.New(t)
	var log bytes.Buffer
	e := openPool(t, f, &log, 1, 0)
	mustFill(t, e)
	slot := slotsOf(t, e)[0].path
	writeIn(t, slot, "staged.txt", "only in the index\n")
	testrepo.Git(t, slot, "add", "staged.txt")
	if err := os.Remove(filepath.Join(slot, "staged.txt")); err != nil {
		t.Fatal(err)
	}
	e.Cfg.Pool.Size, e.Cfg.Pool.SparseSize = 0, 1
	mustFill(t, e)
	assertStays(t, slot)
}

func TestPrivateGitDirResolvesARelativeGitdirFromTheRealPath(t *testing.T) {
	root := physical(t.TempDir())
	wt, gd := filepath.Join(root, "a", "b", "wt"), filepath.Join(root, "admin")
	writeIn(t, wt, ".git", "gitdir: ../../../admin\n")
	writeIn(t, gd, "modules/sub/HEAD", "x\n")
	short := filepath.Join(root, "short")
	link(t, wt, short)
	if got, err := privateGitDir(short); err != nil || got != gd {
		t.Fatalf("privateGitDir = %q, %v; want %q", got, err, gd)
	}
	if err := refuseInitializedSubmodule(nil, short); err == nil {
		t.Fatal("the submodule data was missed")
	}
	if err := os.RemoveAll(gd); err != nil {
		t.Fatal(err)
	}
	if err := refuseInitializedSubmodule(nil, short); err == nil {
		t.Fatal("an unresolvable git directory allowed removal")
	}
}
