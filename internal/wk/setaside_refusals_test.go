package wk

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestAMovedHeadIsRefusedAlsoWhenTheFilesAreTheSame(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "moved")
	f.Git(t, "commit", "--quiet", "--allow-empty", "-m", "main moves")
	before, err := e.judgeAt(dir)
	if err != nil || before.Verdict != Removable {
		t.Fatalf("judged %+v, %v; want removable", before, err)
	}
	if err := e.refuseChangeSince(before, dir); err != nil {
		t.Fatalf("control: %v", err)
	}
	f.Git(t, "update-ref", "refs/heads/worktree-moved", "main")
	if err := e.refuseChangeSince(before, dir); !isRefusal(err) {
		t.Fatalf("the moved HEAD gave %v", err)
	}
}

func TestASlotWithoutRecentActivityIsAdmittedBeforeItLosesItsMarker(t *testing.T) {
	f := testrepo.New(t)
	e := openPool(t, f, io.Discard, 1, 0)
	mustFill(t, e)
	slot := slotsOf(t, e)[0]
	gd := filepath.Dir(slot.marker)
	if err := os.Remove(filepath.Join(gd, "logs", "HEAD")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{filepath.Join(gd, "HEAD"), filepath.Join(gd, "index"), slot.path} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	gitShim(t, "case \"$all\" in *' worktree move '*) exit 1;; esac")
	if err := e.moveSlot(slot, filepath.Join(f.Repo, ".claude/worktrees/wk-9")); err == nil {
		t.Fatal("the move did not fail")
	}
	expect(t, e, slot.path, Kept, "a session may still be in it")
}

func TestABranchInUseIsRefusedWithoutADeletion(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	addWorktree(t, f, "used")
	log := read(t, e.branchLogPath("worktree-used"))
	if _, err := e.setAsideBranch("worktree-used"); !isRefusal(err) {
		t.Fatalf("the branch in use gave %v", err)
	}
	if got := read(t, e.branchLogPath("worktree-used")); got != log {
		t.Fatalf("the branch was deleted and made again; its log is\n%s\nwant\n%s", got, log)
	}
}

func TestACheckoutDuringTheTransactionGetsItsBranchBack(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	f.Git(t, "branch", "worktree-loose", "main")
	other := addWorktree(t, f, "other")
	tip := f.Git(t, "rev-parse", "worktree-loose")
	fired := filepath.Join(t.TempDir(), "fired")
	gitShim(t, fmt.Sprintf("case \"$all\" in *' config --local --null --list '*) if [ ! -e '%s' ]; then : > '%s'; \"$REAL\" -C '%s' checkout -q worktree-loose; fi;; esac", fired, fired, other))
	_, err := e.setAsideBranch("worktree-loose")
	if !exists(fired) || testrepo.Git(t, other, "symbolic-ref", "HEAD") != "refs/heads/worktree-loose" {
		t.Fatal("the checkout never ran")
	}
	if !isRefusal(err) {
		t.Fatalf("the late checkout gave %v", err)
	}
	if got := f.Git(t, "for-each-ref", "--format=%(objectname)", "refs/heads/worktree-loose"); got != tip {
		t.Fatalf("the branch is at %q, want %s", got, tip)
	}
}

func TestABranchThatTheBaseDoesNotHoldIsRefused(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	orphan(t, f, "worktree-work", true)
	tip := f.Git(t, "rev-parse", "worktree-work")
	if _, err := e.setAsideBranch("worktree-work"); !isRefusal(err) {
		t.Fatalf("the unlanded branch gave %v", err)
	}
	if got := f.Git(t, "for-each-ref", "--format=%(objectname)", "refs/heads/worktree-work"); got != tip {
		t.Fatalf("the branch is at %q, want %s", got, tip)
	}
}

func TestARestoreKeepsItsEntryWhenTheNameHasANewBranch(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := idle(t, f)
	orphan(t, f, "worktree-loose", false)
	tip := f.Git(t, "rev-parse", "worktree-loose")
	entry, err := e.setAsideBranch("worktree-loose")
	if err != nil {
		t.Fatal(err)
	}
	f.Git(t, "commit", "--quiet", "--allow-empty", "-m", "main moves")
	f.Git(t, "branch", "worktree-loose", "main")
	fresh := f.Git(t, "rev-parse", "worktree-loose")
	if err := e.RestoreSetAside(io.Discard, entry.id()); err == nil {
		t.Fatal("the restore passed")
	}
	if got := f.Git(t, "rev-parse", "worktree-loose"); got != fresh {
		t.Fatalf("the new branch is at %s, want %s", got, fresh)
	}
	if got := f.Git(t, "for-each-ref", "--format=%(objectname)", onlyEntry(t, e).tipRef()); got != tip {
		t.Fatalf("the kept tip is %q, want %s", got, tip)
	}
}
