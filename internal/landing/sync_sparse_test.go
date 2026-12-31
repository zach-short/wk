package landing

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func (r repo) sparseWorktree(t *testing.T) string {
	t.Helper()
	ws := r.worktree(t, "wk/sparse")
	testrepo.Git(t, ws, "sparse-checkout", "set", "--no-cone", "/*", "!/web/")
	if _, err := os.Lstat(filepath.Join(ws, "web/page.ts")); !os.IsNotExist(err) {
		t.Fatalf("web/page.ts is still on disk: %v", err)
	}
	return ws
}

func TestSyncRefusesAnEditOutsideTheSparseCheckout(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.sparseWorktree(t)
	write(t, ws, "web/page.ts", "my edit\n")
	syncRefused(t, ws, r.c0, tip, "web/page.ts")
	wantContent(t, ws, "web/page.ts", "my edit\n")
}

func TestSyncKeepsTheEditOnceItsPathIsInTheSparseCheckout(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.sparseWorktree(t)
	write(t, ws, "web/page.ts", "my edit\n")
	testrepo.Git(t, ws, "sparse-checkout", "add", "/web/page.ts")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "web/page.ts", "my edit\n")
}

func TestSyncInASparseCheckoutWithoutEditsOutsideIt(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	original := r.Git(t, "show", r.c0+":web/page.ts")
	ws := r.sparseWorktree(t)
	write(t, ws, "notes.txt", "kept\n")
	write(t, ws, "web/page.ts", original+"\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "notes.txt", "kept\n")
	wantContent(t, ws, "README.md", "first\n")
}

func TestSyncInASparseCheckoutLeavesExcludedFilesOffTheDisk(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.sparseWorktree(t)
	write(t, ws, "notes.txt", "kept\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "notes.txt", "kept\n")
	if _, err := os.Lstat(filepath.Join(ws, "web/page.ts")); !os.IsNotExist(err) {
		t.Fatalf("web/page.ts came back: %v", err)
	}
}
