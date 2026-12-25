package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/testrepo"
)

func ignoreAllSubmodule(t *testing.T, f testrepo.Fixture) (stagePointer func(wt string)) {
	t.Helper()
	first := f.Git(t, "rev-parse", "HEAD")
	f.Write(t, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	f.Git(t, "add", ".gitmodules")
	f.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+first+",sub")
	f.Git(t, "commit", "--quiet", "-m", "add sub")
	second := f.Git(t, "rev-parse", "HEAD")
	return func(wt string) {
		testrepo.Git(t, wt, "update-index", "--cacheinfo", "160000,"+second+",sub")
	}
}

func TestAnInterruptedTrialWithWorkIsKept(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		work         func(t *testing.T, dir string, stagePointer func(string))
	}{
		{"untracked file", "1 changed path", func(t *testing.T, dir string, _ func(string)) { writeIn(t, dir, "notes.md", "only here\n") }},
		{"tracked edit", "1 changed path", func(t *testing.T, dir string, _ func(string)) { writeIn(t, dir, "README.md", "only here\n") }},
		{"staged submodule pointer", "1 staged path", func(_ *testing.T, dir string, stage func(string)) { stage(dir) }},
		{"file in a submodule folder", "submodule sub", func(t *testing.T, dir string, _ func(string)) { writeIn(t, dir, "sub/notes.md", "only here\n") }},
		{"commit", "commits main does not hold", func(t *testing.T, dir string, _ func(string)) {
			writeIn(t, dir, "notes.md", "only here\n")
			commitIn(t, dir, "only here")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f, e, _, _ := gateFixture(t, "1")
			stagePointer := ignoreAllSubmodule(t, f)
			dir := e.TrialDir()
			f.Git(t, "worktree", "add", "--quiet", "--detach", dir, "main")
			writeIn(t, e.State, "trial.making", dir+"\n")
			c.work(t, dir, stagePointer)
			before := gitOut(t, dir, "status", "--porcelain", "--ignore-submodules=none") + gitOut(t, dir, "rev-parse", "HEAD")

			err := e.withTrial(gitOut(t, f.Repo, "rev-parse", "main^{tree}"), func(string) error { return nil })

			if err == nil || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("withTrial = %v; want %q", err, c.reason)
			}
			if after := gitOut(t, dir, "status", "--porcelain", "--ignore-submodules=none") + gitOut(t, dir, "rev-parse", "HEAD"); after != before {
				t.Fatalf("the trial changed from %q to %q", before, after)
			}
		})
	}
}

func TestACleanInterruptedTrialIsMadeAgainAfterMainMoved(t *testing.T) {
	t.Parallel()
	f, e, _, _ := gateFixture(t, "1")
	f.Git(t, "worktree", "add", "--quiet", "--detach", e.TrialDir(), "main")
	writeIn(t, e.State, "trial.making", e.TrialDir()+"\n")
	f.Write(t, "web/later.ts", "export {};\n")
	f.Commit(t, "main moves")
	if err := e.withTrial(gitOut(t, f.Repo, "rev-parse", "main^{tree}"), func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := checkTrialMarker(e.TrialDir()); err != nil {
		t.Fatal(err)
	}
}

func fillAcrossTheLockWait(t *testing.T, e *Env, log *lockedBuffer, during func()) {
	t.Helper()
	lock, err := takeRemovalLock(e.Repo.Primary)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.FillPool() }()
	time.Sleep(700 * time.Millisecond)
	during()
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
}

func TestFillReadsHeadAndBranchAgainAfterTheLockWait(t *testing.T) {
	for name, c := range map[string]struct {
		reason string
		work   func(t *testing.T, slot string)
	}{
		"commit": {"its HEAD is not the commit", func(t *testing.T, slot string) { commitIn(t, slot, "work in the slot") }},
		"branch": {"it is on branch mine", func(t *testing.T, slot string) { testrepo.Git(t, slot, "checkout", "--quiet", "-b", "mine") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, first, _, slot := outdatedSlot(t)
			outdate(t, first)
			log := &lockedBuffer{}
			e := openPool(t, f, log, 1, 0)
			fillAcrossTheLockWait(t, e, log, func() {
				if name == "commit" {
					writeIn(t, slot, "work.md", "only here\n")
				}
				c.work(t, slot)
			})
			assertStays(t, slot)
			if !strings.Contains(log.String(), c.reason) {
				t.Fatalf("log lacks %q:\n%s", c.reason, log)
			}
		})
	}
}

func halfMadeSlot(t *testing.T) (testrepo.Fixture, *Env, *bytes.Buffer, string) {
	t.Helper()
	f, e, log, _ := outdatedSlot(t)
	ignoreAllSubmodule(t, f)
	dir := filepath.Join(f.Repo, ".claude/worktrees/half")
	if _, _, err := e.startSlot(dir, false); err != nil {
		t.Fatal(err)
	}
	return f, e, log, dir
}

func TestFillKeepsAHalfMadeSlotWithAnAddedFile(t *testing.T) {
	for name, rel := range map[string]string{
		"ignored in the commit":  "scratch/only.md",
		"untracked":              "notes.md",
		"standalone submodule":   "sub/.git/HEAD",
		"file in a submodule":    "sub/notes.md",
		"tracked with new bytes": "README.md",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, e, log, dir := halfMadeSlot(t)
			writeIn(t, dir, rel, "only here\n")
			mustFill(t, e)
			if got := read(t, filepath.Join(dir, rel)); got != "only here\n" || !strings.Contains(log.String(), "pool: keeping") {
				t.Fatalf("content %q, log:\n%s", got, log)
			}
		})
	}
}

func TestFillRemovesAHalfMadeSlotWithOnlyCheckedOutFiles(t *testing.T) {
	t.Parallel()
	f, e, log, dir := halfMadeSlot(t)
	writeIn(t, dir, ".gitignore", read(t, filepath.Join(f.Repo, ".gitignore")))
	writeIn(t, dir, "node_modules/pkg/index.js", "cloned\n")
	mustFill(t, e)
	if exists(dir) {
		t.Fatalf("the slot stayed:\n%s", log)
	}
}

func TestAKeptSurplusSlotIsNeverClaimedAndGoesWhenItsDataIsGone(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	log := &bytes.Buffer{}
	mustFill(t, openPool(t, f, log, 2, 0))
	e := openPool(t, f, log, 1, 0)
	old := slotsOf(t, e)[0]
	if other := slotsOf(t, e)[1]; other.slot.MadeAt.Before(old.slot.MadeAt) {
		old = other
	}
	copied := read(t, filepath.Join(old.path, ".env"))
	writeIn(t, old.path, ".env", "SECRET=edited only here\n")
	mustFill(t, e)
	for _, row := range []string{"31", "32"} {
		mustNew(t, e, row, false)
	}
	if got := read(t, filepath.Join(old.path, ".env")); got != "SECRET=edited only here\n" {
		t.Fatalf(".env = %q", got)
	}
	writeIn(t, old.path, ".env", copied)
	mustFill(t, e)
	if exists(old.path) {
		t.Fatalf("the slot stayed after its edit was undone:\n%s", log)
	}
}

func TestAClaimNeverOverwritesAFileEditedOrAddedInAReadySlot(t *testing.T) {
	for rel, land := range map[string]bool{".env": false, "scratch/x.md": true} {
		t.Run(rel, func(t *testing.T) {
			t.Parallel()
			f, e, log, slot := outdatedSlot(t)
			writeIn(t, slot, rel, "only here\n")
			if land {
				f.Write(t, rel, "from main\n")
				f.Git(t, "add", "--force", rel)
				f.Git(t, "commit", "--quiet", "-m", "track it")
			}
			dir := mustNew(t, e, "31", false)
			if got := read(t, filepath.Join(slot, rel)); got != "only here\n" || !strings.Contains(log.String(), "would overwrite "+rel) {
				t.Fatalf("%s = %q, log:\n%s", rel, got, log)
			}
			read(t, filepath.Join(dir, "README.md"))
			mustFill(t, e)
			if n := countReady(t, e, false); n != 1 {
				t.Fatalf("%d ready slots, want the replacement", n)
			}
		})
	}
}

func TestNewNeverClaimsASlotOnABranch(t *testing.T) {
	t.Parallel()
	_, e, log, slot := outdatedSlot(t)
	testrepo.Git(t, slot, "checkout", "--quiet", "-b", "mine")
	mustNew(t, e, "31", false)
	if got := testrepo.Git(t, slot, "branch", "--show-current"); got != "mine" || !strings.Contains(log.String(), "it is on branch mine") {
		t.Fatalf("branch %q, log:\n%s", got, log)
	}
}

func TestACopyThatAPostCloneCommandRewritesDoesNotHoldASlot(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	log := &bytes.Buffer{}
	e := openPool(t, f, log, 1, 0)
	mustFill(t, e)
	outdate(t, e)
	f.Write(t, "web/later.ts", "export {};\n")
	f.Commit(t, "main moves past the template")
	e.Cfg.Template.FollowBase = false
	e.Cfg.Template.PostClone = []config.Command{{Run: []string{"sh", "-c", "echo made >> .env"}}}
	mustFill(t, e)
	log.Reset()
	mustNew(t, e, "31", false)
	if !strings.Contains(log.String(), "claim pool slot") {
		t.Fatalf("the slot was not claimed:\n%s", log)
	}
}

func TestASlotWhoseCopyFailedIsRemovedByTheNextFill(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	f.Write(t, ".gitignore", "node_modules/\n.env\nsecond.env\n.next/\n.claude/worktrees/\n")
	f.Commit(t, "ignore second.env")
	e := openPool(t, f, io.Discard, 1, 0)
	if err := e.RefreshTemplate(); err != nil {
		t.Fatal(err)
	}
	e.Cfg.Template.CopyFiles = []string{".env", "second.env"}
	second := filepath.Join(f.Repo, "second.env")
	mkdir(t, second)
	if err := e.FillPool(); err == nil {
		t.Fatal("the fill copied a directory")
	}
	failed := slotsOf(t, e)[0].path
	if exists(filepath.Join(failed, "second.env")) {
		t.Fatal("the failed copy left a file")
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	writeIn(t, f.Repo, "second.env", "SECOND=1\n")
	writeIn(t, f.Repo, ".env", "SECRET=rotated\n")
	mustFill(t, e)
	if exists(failed) {
		t.Fatal("the failed slot stayed")
	}
}

func TestGCKeepsAWorktreeWithAStagedIgnoreAllPointer(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	stagePointer := ignoreAllSubmodule(t, f)
	dir := addWorktree(t, f, "pointer")
	stagePointer(dir)
	e := idle(t, f)
	expect(t, e, dir, KeptForLanding, "1 changed path")
	apply(t, e)
	assertStays(t, dir)
}

func TestRestoreRefusesTheSeparatorAsAName(t *testing.T) {
	t.Parallel()
	e := open(t, testrepo.New(t), io.Discard)
	folder, original := setAsideOne(t, e)
	folder.entry = e.setAsideDir()
	folder.record.RemovalFinished = true
	if err := writeSetAsideRecord(folder); err != nil {
		t.Fatal(err)
	}
	writeIn(t, e.setAsideDir(), "build/x.txt", "only here\n")
	err := e.RestoreSetAside(io.Discard, "/")
	if err == nil || !strings.Contains(err.Error(), "is not the name of a set-aside entry") || exists(original) {
		t.Fatalf("err = %v", err)
	}
	read(t, filepath.Join(e.setAsideDir(), "build/x.txt"))
}

func TestRestoreRefusesAPathThatReachesAGitDirectory(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	other := testrepo.New(t)
	e := open(t, f, io.Discard)
	root := physical(t.TempDir())
	link(t, filepath.Join(other.Repo, ".git"), filepath.Join(root, "linked"))
	testrepo.Git(t, root, "init", "--quiet", "--bare", "bare")
	for _, original := range []string{
		filepath.Join(root, "linked", "build"),
		filepath.Join(root, "linked", "gone", "build"),
		filepath.Join(other.Repo, ".GIT", "build"),
		filepath.Join(root, "bare", "build"),
	} {
		folder, _ := setAsideOne(t, e)
		folder.record.Original = original
		if err := writeSetAsideRecord(folder); err != nil {
			t.Fatal(err)
		}
		err := e.RestoreSetAside(io.Discard, filepath.Base(folder.entry))
		if err == nil || !strings.Contains(err.Error(), "in a git directory") || exists(original) {
			t.Fatalf("%s: err = %v", original, err)
		}
		read(t, filepath.Join(folder.moved(), "plan.md"))
	}
}

func TestTheListGivesNoDeletionDateForAMissingUnfinishedEntry(t *testing.T) {
	t.Parallel()
	e := open(t, testrepo.New(t), io.Discard)
	folder, _ := setAsideOne(t, e)
	if err := os.RemoveAll(folder.moved()); err != nil {
		t.Fatal(err)
	}
	if row := e.setAsideRow("entry", folder, nil); !strings.Contains(row, "missing") || !strings.Contains(row, "never") {
		t.Fatalf("row = %q", row)
	}
}
