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

func assertSetAside(t *testing.T, e *Env, original, rel, content, output string) {
	t.Helper()
	folders := setAsideEntries(t, e)
	if len(folders) != 1 || folders[0].record.Original != original {
		t.Fatalf("set aside %+v; want %s", folders, original)
	}
	data, err := os.ReadFile(filepath.Join(folders[0].moved(), rel))
	if err != nil || string(data) != content {
		t.Fatalf("content = %q, err %v", data, err)
	}
	date := folders[0].record.SetAsideAt.Add(14 * 24 * time.Hour).Format("2006-01-02")
	if !strings.Contains(output, folders[0].entry) || !strings.Contains(output, date) {
		t.Fatalf("output lacks %s or %s:\n%s", folders[0].entry, date, output)
	}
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
			e.State = filepath.Join(f.Home, filepath.Base(f.Repo))
			if got := setAsideEntries(t, e); len(got) == 1 {
				original = got[0].record.Original
			}
			if !strings.HasSuffix(original, "scratch/build") {
				t.Fatalf("original = %s", original)
			}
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
	assertSetAside(t, e, setAsideEntries(t, e)[0].record.Original, "app.js", "built\n", output)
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
	if info, err := os.Lstat(folders[0].moved()); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v %v", info, err)
	}
	e.clock = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
	apply(t, e)
	assertStays(t, filepath.Join(f.Root, "real/keep"))
}

func TestAFailedRenameKeepsTheWorktreeAndPutsTheOthersBack(t *testing.T) {
	f, e, dir := ignoring(t, "build/", "dist/")
	writeIn(t, dir, "build/out.js", "built\n")
	writeIn(t, dir, "web/dist/app.js", "built\n")
	if err := os.Chmod(filepath.Join(dir, "web"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "web"), 0o755) })
	var out bytes.Buffer
	if err := e.GCApply(&out); err == nil {
		t.Fatalf("no error:\n%s", out.String())
	}
	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil {
		t.Fatal("the hook removed it")
	}
	assertStays(t, filepath.Join(dir, "build/out.js"))
	assertStays(t, filepath.Join(dir, "web/dist/app.js"))
	if got := setAsideEntries(t, e); len(got) != 0 {
		t.Fatalf("set aside %+v", got)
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
	script := "#!/bin/sh\ncase \" $* \" in *\" worktree remove \"*) exit 1;; esac\nexec '" + real + "' \"$@\"\n"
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

func TestPutBackNeverOverwrites(t *testing.T) {
	_, e, dir := ignoring(t)
	original := filepath.Join(dir, "gone/build")
	writeIn(t, original, "old", "old\n")
	f, err := e.setAside(original)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, original, "new", "new\n")
	if err := putBack([]setAsideFolder{f}); err == nil || !strings.Contains(err.Error(), f.moved()) {
		t.Fatalf("err = %v", err)
	}
	assertStays(t, filepath.Join(f.moved(), "old"))
	if err := os.RemoveAll(filepath.Dir(original)); err != nil {
		t.Fatal(err)
	}
	if err := putBack([]setAsideFolder{f}); err != nil {
		t.Fatal(err)
	}
	assertStays(t, filepath.Join(original, "old"))
}

func TestGCApplyDeletesOnlyExpiredEntriesItRecorded(t *testing.T) {
	_, e, dir := ignoring(t)
	writeIn(t, dir, "old/build/o", "o\n")
	writeIn(t, dir, "new/build/n", "n\n")
	start := e.clock()
	old, err := e.setAside(filepath.Join(dir, "old/build"))
	if err != nil {
		t.Fatal(err)
	}
	e.clock = func() time.Time { return start.Add(2 * 24 * time.Hour) }
	fresh, err := e.setAside(filepath.Join(dir, "new/build"))
	if err != nil {
		t.Fatal(err)
	}
	finished, err := markRemovalFinished([]setAsideFolder{old, fresh})
	if err != nil {
		t.Fatal(err)
	}
	old, fresh = finished[0], finished[1]
	stranger := filepath.Join(e.State, "set-aside", "stranger")
	broken := filepath.Join(e.State, "set-aside", "broken")
	writeIn(t, stranger, "file", "x\n")
	writeIn(t, broken, "record.json", "{")
	e.clock = func() time.Time { return start.Add(15 * 24 * time.Hour) }
	if err := e.GC(io.Discard); err != nil {
		t.Fatal(err)
	}
	assertStays(t, old.moved())
	output := apply(t, e)
	if _, err := os.Lstat(old.entry); !os.IsNotExist(err) {
		t.Fatalf("the expired entry stays: %v", err)
	}
	assertStays(t, fresh.moved())
	assertStays(t, filepath.Join(stranger, "file"))
	assertStays(t, filepath.Join(broken, "record.json"))
	if !strings.Contains(output, broken) {
		t.Fatalf("output does not report %s:\n%s", broken, output)
	}
}
