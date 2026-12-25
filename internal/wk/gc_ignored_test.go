package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func ignoring(t *testing.T, patterns ...string) (testrepo.Fixture, *Env, string) {
	t.Helper()
	f := testrepo.New(t)
	writeIn(t, f.Repo, ".git/info/exclude", strings.Join(patterns, "\n")+"\n")
	e := idle(t, f)
	return f, e, addWorktree(t, f, "ignored")
}

func TestGCKeepsAWorktreeWithAnIgnoredFileThatExistsNowhereElse(t *testing.T) {
	for name, rel := range map[string]string{
		"env":                  ".env",
		"note":                 "handoff.local",
		"file in a directory":  "scratch/fix.patch",
		"database":             "web/dev.sqlite3",
		"file named like dist": "dist",
	} {
		t.Run(name, func(t *testing.T) {
			_, e, dir := ignoring(t, "handoff.local", "scratch/", "*.sqlite3", "dist")
			writeIn(t, dir, rel, "only here\n")
			expect(t, e, dir, Kept, "would lose ignored files: "+rel)
			apply(t, e)
			assertStays(t, dir)
		})
	}
}

func TestGCReportsAnIgnoredHoldWithoutPrintingContents(t *testing.T) {
	_, e, dir := ignoring(t)
	writeIn(t, dir, ".env", "SECRET=only-here\n")
	for name, run := range map[string]func(io.Writer) error{
		"dry run":     e.GC,
		"json":        e.GCJSON,
		"apply":       e.GCApply,
		"remove dead": func(out io.Writer) error { _ = e.RemoveDead(out, dir); return nil },
	} {
		var out bytes.Buffer
		if err := run(&out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(out.String(), "only-here") {
			t.Fatalf("%s printed the file: %s", name, out.String())
		}
		if name != "remove dead" && !strings.Contains(out.String(), "ignored files: .env") {
			t.Fatalf("%s does not name .env: %s", name, out.String())
		}
		assertStays(t, dir)
	}
}

func TestGCChecksIgnoredFilesAgainBeforeRemoval(t *testing.T) {
	_, e, dir := ignoring(t, "*.local")
	expect(t, e, dir, Removable, "clean and idle")
	w := judgments(t, e)[physical(dir)].Worktree
	writeIn(t, dir, "late.local", "late\n")
	removed, err := e.removeOne(io.Discard, w)
	if err != nil || removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	assertStays(t, dir)
}

func TestGCRemovesAWorktreeWhoseIgnoredFilesLoseNothing(t *testing.T) {
	f, e, dir := ignoring(t, "vendored/", "local/", "*.tsbuildinfo", "linked", "dist/")
	e.Cfg.Template.CloneDirs = []string{"web/vendored"}
	writeIn(t, f.Repo, "local/settings", "same\n")
	writeIn(t, dir, "local/settings", "same\n")
	writeIn(t, dir, ".env", "SECRET=main-checkout\n")
	writeIn(t, dir, "web/vendored/pkg/index.js", "dependency\n")
	writeIn(t, dir, "web/node_modules/pkg/.env", "dependency\n")
	writeIn(t, dir, "dist/app.js", "built\n")
	writeIn(t, dir, "app.tsbuildinfo", "built\n")
	for _, root := range []string{f.Repo, dir} {
		if err := os.Symlink("elsewhere", filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, e, dir, Removable, "clean and idle")
	apply(t, e)
	assertGone(t, f, dir)
}
