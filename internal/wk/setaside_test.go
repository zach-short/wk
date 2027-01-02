package wk

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
)

func setAsideEntries(t *testing.T, e *Env) []setAsideFolder {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(e.State, "set-aside", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var folders []setAsideFolder
	for _, entry := range found {
		f, err := e.readSetAside(entry)
		if err != nil {
			t.Fatalf("%s: %v", entry, err)
		}
		folders = append(folders, f)
	}
	return folders
}

// assertSetAside wants original, a folder of a worktree that was set aside, in the one entry.
func assertSetAside(t *testing.T, e *Env, original, rel, content, output string) {
	t.Helper()
	folders := setAsideEntries(t, e)
	if len(folders) != 1 || !isCleanAbs(folders[0].record.Worktree) {
		t.Fatalf("set aside %+v; want one worktree", folders)
	}
	below, ok := strings.CutPrefix(physicalParent(original), physicalParent(folders[0].record.Worktree)+"/")
	if !ok {
		t.Fatalf("set aside %s; want the worktree of %s", folders[0].record.Worktree, original)
	}
	if got := read(t, filepath.Join(folders[0].moved(), below, rel)); got != content {
		t.Fatalf("content = %q", got)
	}
	if !strings.Contains(output, folders[0].entry) || !strings.Contains(output, "wk gc restore "+folders[0].id()) {
		t.Fatalf("output lacks %s or its restore command:\n%s", folders[0].entry, output)
	}
}

func physicalParent(p string) string {
	for dir := p; ; dir = filepath.Dir(dir) {
		if exists(dir) {
			rel, _ := filepath.Rel(dir, p)
			return filepath.Join(physical(dir), rel)
		}
	}
}

// oldEntry is an entry as wk 0.8.0 wrote it for one folder.
func oldEntry(t *testing.T, e *Env, original string, finished bool) setAsideFolder {
	t.Helper()
	f, err := e.newEntry(setAsideRecord{Original: original, RemovalFinished: finished})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, f.moved()); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAnIgnoredAmbiguousFolderIsSetAsideByEveryRemoval(t *testing.T) {
	removals := map[string]func(t *testing.T, f testrepo.Fixture, e *Env, dir string) string{
		"gc": func(t *testing.T, _ testrepo.Fixture, e *Env, _ string) string { return apply(t, e) },
		"remove dead": func(t *testing.T, _ testrepo.Fixture, e *Env, dir string) string {
			var out bytes.Buffer
			if err := e.RemoveDead(&out, dir); err != nil {
				t.Fatal(err)
			}
			return out.String()
		},
		"hook": func(t *testing.T, f testrepo.Fixture, _ *Env, dir string) string {
			what, err := WorktreeRemove(f.Home, removeInput(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			return what
		},
		"forced hook": func(t *testing.T, f testrepo.Fixture, _ *Env, dir string) string {
			writeIn(t, dir, "half.ts", "half\n")
			what, err := WorktreeRemove(f.Home, removeInput(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			return what
		},
		"forced hook without a config": func(t *testing.T, f testrepo.Fixture, _ *Env, dir string) string {
			writeIn(t, dir, "half.ts", "half\n")
			writeIn(t, f.Home, filepath.Base(f.Repo)+".toml", "not toml [")
			what, err := WorktreeRemove(f.Home, removeInput(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			return what
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			f, e, dir := ignoring(t, "scratch/")
			writeIn(t, dir, "scratch/build/plan.md", "only here\n")
			original := filepath.Join(physical(dir), "scratch/build")
			output := remove(t, f, e, physical(dir))
			assertGone(t, f, dir)
			assertSetAside(t, e, original, "plan.md", "only here\n", output)
		})
	}
}

func TestAListedCloneDirWithAnAmbiguousNameIsSetAside(t *testing.T) {
	_, e, dir := ignoring(t, "dist/")
	e.Cfg.Template.CloneDirs = []string{"web/dist"}
	writeIn(t, dir, "web/dist/app.js", "built\n")
	writeIn(t, dir, "web/node_modules/pkg/build/x.js", "dependency\n")
	output := apply(t, e)
	assertSetAside(t, e, filepath.Join(physicalParent(dir), "web/dist"), "app.js", "built\n", output)
}

func TestADryRunSetsNothingAside(t *testing.T) {
	_, e, dir := ignoring(t, "build/")
	writeIn(t, dir, "build/out.js", "built\n")
	if err := e.GC(io.Discard); err != nil {
		t.Fatal(err)
	}
	assertStays(t, filepath.Join(dir, "build/out.js"))
	if got := setAsideEntries(t, e); len(got) != 0 {
		t.Fatalf("set aside %+v", got)
	}
}

func TestASetAsideLinkIsMovedAndItsTargetIsNotTouched(t *testing.T) {
	f, e, dir := ignoring(t, "dist")
	writeIn(t, f.Root, "real/keep", "keep\n")
	link(t, filepath.Join(f.Root, "real"), filepath.Join(dir, "dist"))
	apply(t, e)
	assertGone(t, f, dir)
	folders := setAsideEntries(t, e)
	if len(folders) != 1 {
		t.Fatalf("set aside %+v", folders)
	}
	if info, err := os.Lstat(filepath.Join(folders[0].moved(), "dist")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v %v", info, err)
	}
	e.clock = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
	if err := e.DiscardSetAside(io.Discard, folders[0].id()); err != nil {
		t.Fatal(err)
	}
	assertStays(t, filepath.Join(f.Root, "real/keep"))
}

func TestAFailedRenameKeepsTheWorktree(t *testing.T) {
	f, e, dir := ignoring(t, "build/")
	writeIn(t, dir, "build/out.js", "built\n")
	parent := filepath.Dir(dir)
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	var out bytes.Buffer
	if err := e.GCApply(&out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil {
		t.Fatal("the hook removed it")
	}
	assertStays(t, filepath.Join(dir, "build/out.js"))
	assertUntouched(t, e, dir)
}

// assertUntouched wants no entry and no lock left for the worktree.
func assertUntouched(t *testing.T, e *Env, dir string) {
	t.Helper()
	if got := setAsideEntries(t, e); len(got) != 0 {
		t.Fatalf("set aside %+v", got)
	}
	if w, found := worktreeAt(e.Repo.Primary, dir); !found || w.Locked {
		t.Fatalf("found = %v, worktree = %+v", found, w)
	}
}

func TestAFailedRemovalPutsTheFolderBack(t *testing.T) {
	f, e, dir := ignoring(t, "build/")
	writeIn(t, dir, "build/out.js", "built\n")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in *\" worktree move \"*) exit 1;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out bytes.Buffer
	if err := e.GCApply(&out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil {
		t.Fatal("the hook removed it")
	}
	assertStays(t, filepath.Join(dir, "build/out.js"))
	if got := setAsideEntries(t, e); len(got) != 0 {
		t.Fatalf("set aside %+v", got)
	}
}

func TestAnOldEntryIsPutBackAndNeverOverwrites(t *testing.T) {
	_, e, dir := ignoring(t)
	original := filepath.Join(dir, "gone/build")
	writeIn(t, original, "old", "old\n")
	f := oldEntry(t, e, original, false)
	writeIn(t, original, "new", "new\n")
	if err := f.putFolderBack(); err == nil {
		t.Fatal("it was put over another folder")
	}
	assertStays(t, filepath.Join(f.moved(), "old"))
	if err := os.RemoveAll(filepath.Dir(original)); err != nil {
		t.Fatal(err)
	}
	if err := f.putFolderBack(); err != nil {
		t.Fatal(err)
	}
	assertStays(t, filepath.Join(original, "old"))
}

func TestGCApplyDeletesNoEntryAndDiscardExpiredDeletesOnlyOldOnes(t *testing.T) {
	_, e, dir := ignoring(t)
	writeIn(t, dir, "old/build/o", "o\n")
	writeIn(t, dir, "nested/build/app/.git/HEAD", "ref: refs/heads/main\n")
	writeIn(t, dir, "new/build/n", "n\n")
	start := e.clock()
	old := oldEntry(t, e, filepath.Join(dir, "old/build"), true)
	nested := oldEntry(t, e, filepath.Join(dir, "nested/build"), true)
	e.clock = func() time.Time { return start.Add(2 * 24 * time.Hour) }
	fresh := oldEntry(t, e, filepath.Join(dir, "new/build"), true)
	stranger := filepath.Join(e.State, "set-aside", "stranger")
	broken := filepath.Join(e.State, "set-aside", "broken")
	writeIn(t, stranger, "file", "x\n")
	writeIn(t, broken, "record.json", "{")
	e.clock = func() time.Time { return start.Add(15 * 24 * time.Hour) }
	if output := apply(t, e); !strings.Contains(output, broken) || !strings.Contains(output, "wk gc discard "+old.id()) {
		t.Fatalf("output does not report %s and %s:\n%s", broken, old.entry, output)
	}
	assertStays(t, old.moved())
	var out bytes.Buffer
	if err := e.DiscardExpired(&out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old.entry); !os.IsNotExist(err) {
		t.Fatalf("the expired entry stays: %v\n%s", err, out.String())
	}
	assertStays(t, nested.moved())
	assertStays(t, fresh.moved())
	assertStays(t, filepath.Join(stranger, "file"))
	assertStays(t, filepath.Join(broken, "record.json"))
	if !strings.Contains(out.String(), "a git repository of its own") {
		t.Fatalf("no reason for the nested repository:\n%s", out.String())
	}
}
