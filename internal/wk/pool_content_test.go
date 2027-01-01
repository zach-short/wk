package wk

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/testrepo"
)

func TestASecondClaimOfOneDirectoryIsRefusedAndKeepsItsSlot(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := openPool(t, f, io.Discard, 2, 0)
	mustFill(t, e)
	commit := f.Git(t, "rev-parse", "main")
	dir := filepath.Join(f.Root, "work", "one")
	if first, err := e.takeSlot(dir, commit, false); err != nil || first == nil {
		t.Fatalf("first claim: %v, %v", first, err)
	}
	if second, err := e.takeSlot(dir, commit, false); !errors.Is(err, errExists) || second != nil {
		t.Fatalf("second claim: %v, %v", second, err)
	}
	if got := countReady(t, e, false); got != 1 {
		t.Fatalf("%d ready slots, want 1", got)
	}
	if status := testrepo.Git(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("the first workspace changed: %q", status)
	}
}

func TestAClaimKeepsASlotThatHoldsWork(t *testing.T) {
	t.Parallel()
	for name, work := range map[string]func(t *testing.T, slot string){
		"untracked file": func(t *testing.T, slot string) { writeIn(t, slot, "notes.md", "only here\n") },
		"tracked edit":   func(t *testing.T, slot string) { writeIn(t, slot, "README.md", "only here\n") },
		"ignored file":   func(t *testing.T, slot string) { writeIn(t, slot, "scratch/only.md", "only here\n") },
		"deleted file": func(t *testing.T, slot string) {
			if err := os.Remove(filepath.Join(slot, "README.md")); err != nil {
				t.Fatal(err)
			}
		},
		"staged edit that was put back": func(t *testing.T, slot string) {
			writeIn(t, slot, "README.md", "only staged\n")
			testrepo.Git(t, slot, "add", "README.md")
			writeIn(t, slot, "README.md", "demo\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _, log, slot := outdatedSlot(t)
			work(t, slot)
			log.Reset()
			dir := mustNew(t, openPool(t, f, log, 1, 0), "31", false)
			assertStays(t, slot)
			if status := testrepo.Git(t, dir, "status", "--porcelain"); status != "" {
				t.Fatalf("the new workspace has changes: %q", status)
			}
			if !strings.Contains(log.String(), "was added or changed in it") {
				t.Fatalf("log has no reason:\n%s", log)
			}
		})
	}
}

func TestAClaimTakesASlotWithFilesThatItsPostCloneCommandsMade(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	f.Write(t, ".gitignore", "node_modules/\n.env\n.next/\n.claude/worktrees/\nscratch/\n")
	f.Commit(t, "ignore scratch")
	log := &bytes.Buffer{}
	e := openPool(t, f, log, 1, 0)
	e.Cfg.Template.FollowBase = false
	if err := e.RefreshTemplate(); err != nil {
		t.Fatal(err)
	}
	f.Write(t, "web/page.ts", "export const page = 2;\n")
	f.Commit(t, "move main without a new lockfile")
	e.Cfg.Template.PostClone = append(e.Cfg.Template.PostClone, config.Command{Dir: ".", Run: []string{"sh", "-c", "mkdir -p scratch && echo made > scratch/made.txt && ln -s made.txt scratch/link"}})
	mustFill(t, e)
	log.Reset()
	dir := mustNew(t, e, "31", false)
	if got := read(t, filepath.Join(dir, "scratch/made.txt")); got != "made\n" || !strings.Contains(log.String(), "claim pool slot") {
		t.Fatalf("made.txt = %q; log:\n%s", got, log)
	}
}

func TestAFullWorkspaceIsFullWhenTheMainCheckoutIsSparse(t *testing.T) {
	t.Parallel()
	makeSparse := map[string]func(t *testing.T, f testrepo.Fixture){
		"worktree setting": func(t *testing.T, f testrepo.Fixture) {
			f.Git(t, "sparse-checkout", "set", "--no-cone", "/*", "!/docs/")
		},
		"shared setting": func(t *testing.T, f testrepo.Fixture) {
			f.Git(t, "config", "core.sparseCheckout", "true")
			writeIn(t, f.Repo, ".git/info/sparse-checkout", "/*\n!/docs/\n")
			f.Git(t, "read-tree", "-m", "-u", "HEAD")
		},
	}
	for name, set := range makeSparse {
		for _, size := range []int{0, 1} {
			t.Run(name+map[int]string{0: " cold", 1: " pool"}[size], func(t *testing.T) {
				t.Parallel()
				f := testrepo.New(t)
				set(t, f)
				e := openPool(t, f, io.Discard, size, 0)
				mustFill(t, e)
				dir := mustNew(t, e, "31", false)
				if !exists(filepath.Join(dir, "docs/incomplete/plan/PLAN.md")) {
					t.Error("the workspace lacks docs")
				}
				if exists(filepath.Join(f.Repo, "docs")) {
					t.Error("the main checkout is not sparse now")
				}
			})
		}
	}
}
