package landing

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestSyncRefusesAVersionThatOnlyTheIndexHas(t *testing.T) {
	for _, test := range []struct {
		name, file string
		undo       func(t *testing.T, ws, file string)
	}{
		{"edit undone on disk", "web/page.ts", func(t *testing.T, ws, file string) {
			testrepo.Git(t, ws, "restore", "--source=HEAD", "--worktree", "--", file)
		}},
		{"new file removed from disk", "web/new.ts", func(t *testing.T, ws, file string) {
			if err := os.Remove(filepath.Join(ws, file)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRepo(t)
			tip := r.tipWith(t, "README.md", "first\n")
			ws := r.worktree(t, "wk/staged")
			forceStage(t, ws, test.file, "staged only\n")
			test.undo(t, ws, test.file)
			syncRefused(t, ws, r.c0, tip, test.file)
			if got := testrepo.Git(t, ws, "show", ":"+test.file); got != "staged only" {
				t.Fatalf("the index holds %q", got)
			}
		})
	}
}

func TestSyncKeepsTheFileOnDiskWhenItIsLaterThanTheStagedOne(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/staged")
	forceStage(t, ws, "web/page.ts", "staged\n")
	write(t, ws, "web/page.ts", "later\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, "web/page.ts", "later\n")
}

func TestSyncTakesAnIntentToAddWithoutItsFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/intent")
	write(t, ws, "web/new.ts", "draft\n")
	testrepo.Git(t, ws, "add", "--intent-to-add", "web/new.ts")
	if err := os.Remove(filepath.Join(ws, "web/new.ts")); err != nil {
		t.Fatal(err)
	}
	syncClean(t, ws, r.c0, tip)
}
