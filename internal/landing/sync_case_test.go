package landing

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func skipUnlessCaseIsIgnored(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "Name", "x")
	if _, err := os.Lstat(filepath.Join(dir, "name")); err != nil {
		t.Skip("this file system distinguishes case")
	}
}

func (r repo) tipRenaming(t *testing.T, from, to string) string {
	t.Helper()
	dir := r.worktree(t, "")
	testrepo.Git(t, dir, "mv", from, "wk-rename")
	testrepo.Git(t, dir, "mv", "wk-rename", to)
	return r.commitOn(t, testrepo.Git(t, dir, "write-tree"))
}

func (r repo) commitWith(t *testing.T, parent, rel, content string) string {
	t.Helper()
	dir := r.worktree(t, "")
	testrepo.Git(t, dir, "read-tree", "-u", "--reset", parent)
	forceStage(t, dir, rel, content)
	return r.commitOn(t, testrepo.Git(t, dir, "write-tree"))
}

func names(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		found[e.Name()] = true
	}
	return found
}

func TestSyncAcceptsATrackedFileRenamedByCase(t *testing.T) {
	r := newRepo(t)
	tip := r.commitWith(t, r.tipRenaming(t, "README.md", "Readme.md"), "Readme.md", "renamed and changed\n")
	ws := r.worktree(t, "wk/case-file")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "Readme.md", "renamed and changed\n")
	if found := names(t, ws); !found["Readme.md"] || found["README.md"] {
		t.Fatalf("names = %v, want Readme.md in place of README.md", found)
	}
}

func TestSyncAcceptsATrackedDirectoryRenamedByCase(t *testing.T) {
	r := newRepo(t)
	tip := r.commitWith(t, r.tipRenaming(t, "web", "Web"), "Web/page.ts", "export const page = 2;\n")
	ws := r.worktree(t, "wk/case-directory")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "Web/page.ts", "export const page = 2;\n")
}

func TestSyncRefusesAnIgnoredFileThatDiffersOnlyByCase(t *testing.T) {
	skipUnlessCaseIsIgnored(t)
	r := newRepo(t)
	tip := r.tipWith(t, "node_modules/case", "tip\n")
	ws := r.worktree(t, "wk/case-ignored")
	write(t, ws, "node_modules/Case", "mine\n")
	syncRefused(t, ws, r.c0, tip, "node_modules/case")
	wantContent(t, ws, "node_modules/Case", "mine\n")
}

func TestSyncRefusesAnIgnoredFileInADirectoryRenamedByCase(t *testing.T) {
	skipUnlessCaseIsIgnored(t)
	r := newRepo(t)
	tip := r.commitWith(t, r.tipRenaming(t, "web", "Web"), "Web/page.ts", "export const page = 2;\n")
	tip = r.commitWith(t, tip, "Web/.env", "SECRET=tip\n")
	ws := r.worktree(t, "wk/case-mixed")
	write(t, ws, "web/.env", "SECRET=mine\n")
	syncRefused(t, ws, r.c0, tip, "Web/.env")
	wantContent(t, ws, "web/.env", "SECRET=mine\n")
}
