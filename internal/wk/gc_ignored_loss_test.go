package wk

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func TestGCKeepsAFileThatMainReachesThroughASymlinkedDirectory(t *testing.T) {
	f, e, dir := ignoring(t, "notes")
	writeIn(t, dir, "notes/only.md", "only here\n")
	link(t, filepath.Join(dir, "notes"), filepath.Join(f.Repo, "notes"))
	expect(t, e, dir, Kept, "would lose ignored files: notes/only.md")
	apply(t, e)
	assertStays(t, dir)
}

func TestGCKeepsAnAmbiguousCacheNameThatIsNotIgnoredItself(t *testing.T) {
	for name, tc := range map[string]struct {
		patterns []string
		rel      string
	}{
		"inside an ignored directory":     {[]string{"scratch/"}, "scratch/build/plan.md"},
		"inside one, both names matched":  {[]string{"scratch/", "build/"}, "scratch/build/plan.md"},
		"listed for its ignored contents": {[]string{"*.md"}, "scratch/build/plan.md"},
		"self-ignoring":                   {nil, "scratch/dist/plan.md"},
	} {
		t.Run(name, func(t *testing.T) {
			_, e, dir := ignoring(t, tc.patterns...)
			writeIn(t, dir, tc.rel, "only here\n")
			if tc.patterns == nil {
				writeIn(t, dir, "scratch/dist/.gitignore", "*\n")
			}
			expect(t, e, dir, Kept, "would lose ignored files: ")
		})
	}
}

func TestGCSkipsAnIgnoredCacheDirectory(t *testing.T) {
	_, e, dir := ignoring(t, "build/", ".open-next/", ".swc/", "test-results/", "playwright-report/")
	for _, rel := range []string{"fresh/build/out.js", "web/.open-next/w.js", ".swc/plugin", "test-results/r.json", "playwright-report/index.html"} {
		writeIn(t, dir, rel, "built\n")
	}
	expect(t, e, dir, Removable, "clean and idle")
}

func TestGCStillKeepsNamesThatCanHoldData(t *testing.T) {
	for _, name := range []string{".wrangler", ".vercel", "bin", "out", "tmp"} {
		t.Run(name, func(t *testing.T) {
			_, e, dir := ignoring(t, name+"/")
			writeIn(t, dir, name+"/data", "only here\n")
			expect(t, e, dir, Kept, "would lose ignored files: "+name+"/data")
		})
	}
}

func TestGCTreatsAnUnchangedCopyAsNothingToLose(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, f testrepo.Fixture){
		"main changed": func(t *testing.T, f testrepo.Fixture) { writeIn(t, f.Repo, ".env", "SECRET=rotated\n") },
		"main removed": func(t *testing.T, f testrepo.Fixture) {
			if err := os.Remove(filepath.Join(f.Repo, ".env")); err != nil {
				t.Fatal(err)
			}
		},
		"main is a symlink": func(*testing.T, testrepo.Fixture) {},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, dir := ignoring(t)
			if name == "main is a symlink" {
				real := filepath.Join(f.Root, "shared.env")
				writeIn(t, f.Root, "shared.env", "SECRET=shared\n")
				if err := os.Remove(filepath.Join(f.Repo, ".env")); err != nil {
					t.Fatal(err)
				}
				link(t, real, filepath.Join(f.Repo, ".env"))
			}
			if err := e.copyFiles(dir); err != nil {
				t.Fatal(err)
			}
			change(t, f)
			expect(t, e, dir, Removable, "clean and idle")
			writeIn(t, dir, ".env", "SECRET=edited-here\n")
			expect(t, e, dir, Kept, "would lose ignored files: .env")
		})
	}
}

func TestGCUsesTheMainCheckoutWhenTheCopyRecordIsUnreadable(t *testing.T) {
	f, e, dir := ignoring(t)
	if err := e.copyFiles(dir); err != nil {
		t.Fatal(err)
	}
	writeIn(t, f.Repo, ".env", "SECRET=rotated\n")
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, copiedRecordName, "{")
	expect(t, e, dir, Kept, "would lose ignored files: .env")
}

func TestIgnoredReasonsDoNotRepeatOrBreakLines(t *testing.T) {
	_, e, dir := ignoring(t, "*.local", "build/")
	writeIn(t, dir, "fresh/build/o", "built\n")
	writeIn(t, dir, "fresh/deep/x.local", "x\n")
	writeIn(t, dir, "a\nremovable.local", "x\n")
	j := expect(t, e, dir, Kept, `"a\nremovable.local", fresh/deep/x.local`)
	reasons := strings.Join(j.Reasons, "; ")
	if strings.Count(reasons, "x.local") != 1 || strings.Contains(reasons, "\n") {
		t.Fatalf("reasons = %q", reasons)
	}
}

func TestRemoveDeadRefusalNamesTheReasons(t *testing.T) {
	_, e, dir := ignoring(t)
	writeIn(t, dir, ".env", "SECRET=only-here\n")
	err := e.RemoveDead(io.Discard, dir)
	if err == nil || !strings.Contains(err.Error(), "ignored files: .env") {
		t.Fatalf("err = %v", err)
	}
}

func TestWorktreeRemoveKeepsACleanWorktreeWithIgnoredFiles(t *testing.T) {
	f, _, dir := ignoring(t)
	writeIn(t, dir, ".env", "SECRET=only-here\n")
	_, err := WorktreeRemove(f.Home, removeInput(t, dir))
	if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), "only-here") {
		t.Fatalf("err = %v", err)
	}
	assertStays(t, dir)

	writeIn(t, dir, "web/scratch.ts", "discarded\n")
	if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err != nil {
		t.Fatal(err)
	}
	assertGone(t, f, dir)
}

func TestWorktreeRemoveKeepsACleanWorktreeWhenTheCheckFails(t *testing.T) {
	f, _, dir := ignoring(t, "locked/")
	writeIn(t, dir, "locked/file", "x\n")
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	_, err := WorktreeRemove(f.Home, removeInput(t, dir))
	if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "could not be checked") {
		t.Fatalf("err = %v", err)
	}
	assertStays(t, dir)
}

func TestFillKeepsAStaleSlotThatIsInUse(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, f testrepo.Fixture, slot string){
		"on a branch": func(t *testing.T, _ testrepo.Fixture, slot string) {
			testrepo.Git(t, slot, "switch", "--quiet", "-c", "someone")
		},
		"own commit": func(t *testing.T, _ testrepo.Fixture, slot string) {
			testrepo.Git(t, slot, "commit", "--quiet", "--allow-empty", "-m", "only here")
		},
		"changed path": func(t *testing.T, _ testrepo.Fixture, slot string) { writeIn(t, slot, "web/half.ts", "half\n") },
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			var log bytes.Buffer
			e := openPool(t, f, &log, 1, 0)
			mustFill(t, e)
			slot := slotsOf(t, e)[0].path
			use(t, f, slot)
			e.Cfg.Pool.Size = 0
			e.Cfg.Pool.SparseSize = 1
			mustFill(t, e)
			assertStays(t, slot)
			if !strings.Contains(log.String(), "pool: keeping") {
				t.Fatalf("log:\n%s", log.String())
			}
		})
	}
}

func TestAnAmbiguousCacheNameCountsOnlyWhenItsIgnoreRuleNamesIt(t *testing.T) {
	for name, tc := range map[string]struct {
		patterns []string
		tracked  string
	}{
		"contents ignored with an exception":    {patterns: []string{"scratch/*", "!scratch/.gitkeep"}},
		"ignored directory with a tracked file": {patterns: []string{"scratch/"}, tracked: "scratch/README.md"},
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			writeIn(t, f.Repo, ".git/info/exclude", strings.Join(tc.patterns, "\n")+"\n")
			if tc.tracked != "" {
				writeIn(t, f.Repo, tc.tracked, "tracked\n")
				testrepo.Git(t, f.Repo, "add", "--force", tc.tracked)
				testrepo.Git(t, f.Repo, "commit", "--quiet", "-m", "track")
			}
			e := idle(t, f)
			dir := addWorktree(t, f, "ignored")
			writeIn(t, dir, "scratch/build/plan.md", "only here\n")
			expect(t, e, dir, Kept, "would lose ignored files: scratch/build/plan.md")
			apply(t, e)
			assertStays(t, dir)
			if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil || !strings.Contains(err.Error(), "scratch/build/plan.md") {
				t.Fatalf("err = %v", err)
			}
			assertStays(t, dir)
		})
	}
}

func TestAnUnusableIgnoreRuleAnswerKeepsTheWorktree(t *testing.T) {
	for name, answer := range map[string]string{
		"failure":    "exit 128",
		"empty":      "exit 0",
		"unexpected": "echo build/; exit 0",
	} {
		t.Run(name, func(t *testing.T) {
			f, e, dir := ignoring(t, "build/")
			writeIn(t, dir, "build/out.js", "built\n")
			expect(t, e, dir, Removable, "clean and idle")
			real, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			script := "#!/bin/sh\ncase \" $* \" in *\" check-ignore \"*) " + answer + ";; esac\nexec '" + real + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			apply(t, e)
			assertStays(t, dir)
			if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil || !strings.Contains(err.Error(), "could not be checked") {
				t.Fatalf("err = %v", err)
			}
			assertStays(t, dir)
		})
	}
}

func TestOnlyALiteralIgnoreRuleMakesAnAmbiguousDirectoryACache(t *testing.T) {
	for name, tc := range map[string]struct {
		file, rules, dir string
		cache            bool
		tracked          string
	}{
		"name":                       {".gitignore", "build/", "web/build", true, ""},
		"name without a slash":       {".gitignore", "build", "build", true, ""},
		"leading slash":              {".gitignore", "/dist", "dist", true, ""},
		"any depth":                  {".gitignore", "**/target/", "crates/a/target", true, ""},
		"path":                       {".gitignore", "apps/web/dist/", "apps/web/dist", true, ""},
		"nested ignore file":         {"apps/.gitignore", "/web/dist", "apps/web/dist", true, ""},
		"local exclude":              {".git/info/exclude", "apps/web/dist/", "apps/web/dist", true, ""},
		"negated directory":          {".gitignore", "*.md\n!scratch/build/", "scratch/build", false, ""},
		"negated name":               {".gitignore", "*.md\n!build", "scratch/build", false, ""},
		"trailing wildcard":          {".gitignore", "build*/", "build", false, ""},
		"single character":           {".gitignore", "buil?", "build", false, ""},
		"bracket":                    {".gitignore", "[b]uild/", "build", false, ""},
		"escape":                     {".gitignore", "\\build/", "build", false, ""},
		"wildcard before the path":   {".gitignore", "**/scratch/build/", "scratch/build", false, ""},
		"wildcard folder":            {".gitignore", "*/build", "scratch/build", false, ""},
		"parent rule":                {".gitignore", "scratch/", "scratch/build", false, ""},
		"parent with the same name":  {".gitignore", "/build", "build/a/build", false, "build/README.md"},
		"contents of the directory":  {".gitignore", "build/*", "build", false, ""},
		"only the files are ignored": {".gitignore", "*.md", "build", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			writeIn(t, f.Repo, tc.file, tc.rules+"\n")
			if !strings.HasPrefix(tc.file, ".git/") {
				testrepo.Git(t, f.Repo, "add", "--force", tc.file)
				testrepo.Git(t, f.Repo, "commit", "--quiet", "-m", "rules")
			}
			if tc.tracked != "" {
				writeIn(t, f.Repo, tc.tracked, "tracked\n")
				testrepo.Git(t, f.Repo, "add", "--force", tc.tracked)
				testrepo.Git(t, f.Repo, "commit", "--quiet", "-m", "track")
			}
			e := idle(t, f)
			dir := addWorktree(t, f, "ignored")
			writeIn(t, dir, tc.dir+"/plan.md", "only here\n")
			if tc.cache {
				expect(t, e, dir, Removable, "clean and idle")
				return
			}
			held := "would lose ignored files: " + tc.dir + "/plan.md"
			expect(t, e, dir, Kept, held)
			apply(t, e)
			assertStays(t, dir)
			if _, err := WorktreeRemove(f.Home, removeInput(t, dir)); err == nil || !strings.Contains(err.Error(), tc.dir+"/plan.md") {
				t.Fatalf("err = %v", err)
			}
			assertStays(t, dir)
		})
	}
}
