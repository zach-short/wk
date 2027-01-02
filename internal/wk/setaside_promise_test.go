package wk

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

func objectStays(t *testing.T, f testrepo.Fixture, commit string) {
	t.Helper()
	f.Git(t, "gc", "--quiet", "--prune=now")
	if _, err := gitx.Run(f.Repo, "cat-file", "-e", commit+"^{commit}"); err != nil {
		t.Errorf("LOST commit %s: %v", commit, err)
	}
}

// commitBeforeTheLog makes a commit that only the old side of the first line of the HEAD log names.
// Git drops the older lines after 90 days by itself. It still resolves HEAD@{1} to the commit, and
// git gc keeps it.
func commitBeforeTheLog(t *testing.T, f testrepo.Fixture, dir string) string {
	t.Helper()
	start := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "checkout", "--quiet", "--detach")
	writeIn(t, dir, "work.md", "only here\n")
	commitIn(t, dir, "work")
	commit := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "reflog", "expire", "--expire=now", "HEAD")
	testrepo.Git(t, dir, "checkout", "--quiet", "--detach", start)
	f.Git(t, "gc", "--quiet", "--prune=now")
	if got := testrepo.Git(t, dir, "rev-parse", "HEAD@{1}^{commit}"); got != commit {
		t.Fatalf("HEAD@{1} = %s, want %s", got, commit)
	}
	return commit
}

func discardExpired(t *testing.T, f testrepo.Fixture) string {
	t.Helper()
	e := idle(t, f)
	e.clock = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
	var out bytes.Buffer
	if err := e.DiscardExpired(&out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

func restoreOnly(t *testing.T, e *Env) error {
	t.Helper()
	var out bytes.Buffer
	err := e.RestoreSetAside(&out, onlyEntry(t, e).id())
	t.Logf("restore: %s err=%v", out.String(), err)
	return err
}

func removeByHook(t *testing.T, f testrepo.Fixture, dir string) {
	t.Helper()
	said, err := WorktreeRemove(f.Home, strings.NewReader(`{"worktree_path":"`+dir+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(said)
}

func refs(t *testing.T, f testrepo.Fixture) string {
	t.Helper()
	return f.Git(t, "for-each-ref", "--format=%(refname)", "refs/heads/")
}

func TestGCKeepsTheTargetOfABranchAlias(t *testing.T) {
	for _, target := range []string{"release", "main"} {
		t.Run(target, func(t *testing.T) {
			f := testrepo.New(t)
			f.Git(t, "branch", "release")
			f.Git(t, "checkout", "--quiet", "-b", "dev")
			f.Git(t, "symbolic-ref", "-m", "alias", "refs/heads/worktree-alias", "refs/heads/"+target)
			output := apply(t, idle(t, f))
			if got := refs(t, f); !strings.Contains(got, "refs/heads/"+target+"\n") {
				t.Fatalf("LOST branch %s, which is not wk's; left:\n%s\n%s", target, got, output)
			}
		})
	}
}

func TestGCKeepsACommitThatTheBranchLogNamesAsAnOldValue(t *testing.T) {
	f := testrepo.New(t)
	f.Git(t, "checkout", "--quiet", "-b", "worktree-old")
	f.Write(t, "work.md", "only here\n")
	f.Commit(t, "work")
	commit := f.Git(t, "rev-parse", "HEAD")
	f.Git(t, "reflog", "expire", "--expire=now", "worktree-old")
	f.Git(t, "checkout", "--quiet", "main")
	f.Git(t, "branch", "--quiet", "--force", "worktree-old", "main")
	f.Git(t, "reflog", "expire", "--expire=now", "HEAD")
	f.Git(t, "gc", "--quiet", "--prune=now")
	if got := f.Git(t, "rev-parse", "worktree-old@{1}^{commit}"); got != commit {
		t.Fatalf("worktree-old@{1} = %s, want %s", got, commit)
	}
	t.Log(apply(t, idle(t, f)))
	objectStays(t, f, commit)
}

func TestFillKeepsACommitThatTheSlotLogNamesAsAnOldValue(t *testing.T) {
	f, e, log, slot := outdatedSlot(t)
	commit := commitBeforeTheLog(t, f, slot)
	outdate(t, e)
	mustFill(t, e)
	t.Logf("slot there: %v, entries: %d\n%s", exists(slot), len(setAsideEntries(t, e)), log)
	objectStays(t, f, commit)
}

func TestFillKeepsPrivateFilesOfASlot(t *testing.T) {
	_, e, log, slot := outdatedSlot(t)
	gd, err := privateGitDir(slot)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "COMMIT_EDITMSG", "a draft\n")
	writeIn(t, gd, "agent-notes.md", "private\n")
	outdate(t, e)
	mustFill(t, e)
	if !exists(filepath.Join(gd, "agent-notes.md")) {
		t.Fatalf("LOST agent-notes.md and COMMIT_EDITMSG\n%s", log)
	}
}

func TestFillKeepsTheLastCopyOfACopiedFile(t *testing.T) {
	f, e, log, slot := outdatedSlot(t)
	if err := os.Remove(filepath.Join(f.Repo, ".env")); err != nil {
		t.Fatal(err)
	}
	outdate(t, e)
	mustFill(t, e)
	if !exists(filepath.Join(slot, ".env")) && len(setAsideEntries(t, e)) == 0 {
		t.Fatalf("LOST .env: the main checkout has none, and the slot is deleted\n%s", log)
	}
}

func TestFillKeepsTheOldContentOfACopiedFile(t *testing.T) {
	f, e, log, slot := outdatedSlot(t)
	old := read(t, filepath.Join(slot, ".env"))
	f.Write(t, ".env", "")
	outdate(t, e)
	mustFill(t, e)
	if got := read(t, filepath.Join(onlyEntry(t, e).moved(), ".env")); got != old {
		t.Fatalf(".env = %q, want %q\n%s", got, old, log)
	}
}

// A setup command rewrote the copy, and main still has the file that wk copied.
func TestFillDeletesACopyThatItsSetupRewrote(t *testing.T) {
	_, e, log, slot := outdatedSlot(t)
	writeIn(t, slot, ".env", "REWRITTEN=1\n")
	if err := recordCopiesAgain(slot); err != nil {
		t.Fatal(err)
	}
	outdate(t, e)
	mustFill(t, e)
	if entries := setAsideEntries(t, e); exists(slot) || len(entries) != 0 {
		t.Fatalf("slot %v, entries %+v\n%s", exists(slot), entries, log)
	}
}

func TestFillKeepsAPrivateFileNamedLikeAFileOfWk(t *testing.T) {
	_, e, log, slot := outdatedSlot(t)
	gd, err := privateGitDir(slot)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "wk-10310-notes.md", "private\n")
	outdate(t, e)
	mustFill(t, e)
	if !exists(filepath.Join(gd, "wk-10310-notes.md")) {
		t.Fatalf("the private file is gone\n%s", log)
	}
}

func TestClearingAnEntryKeepsACommitThatItsLogNamesAsAnOldValue(t *testing.T) {
	f := testrepo.New(t)
	dir := addDetached(t, f, "gone")
	commit := commitBeforeTheLog(t, f, dir)
	if err := os.Rename(dir, filepath.Join(f.Root, "unmounted")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := idle(t, f).RemoveDead(&out, dir)
	t.Logf("%s err=%v", out.String(), err)
	objectStays(t, f, commit)
}

func TestDiscardExpiredKeepsEachOnlyCopy(t *testing.T) {
	cases := map[string]func(t *testing.T, f testrepo.Fixture, e *Env, dir string) (lost func() bool){
		"commit of the HEAD log": func(t *testing.T, f testrepo.Fixture, e *Env, dir string) func() bool {
			commit := commitBeforeTheLog(t, f, dir)
			apply(t, e)
			return func() bool {
				f.Git(t, "gc", "--quiet", "--prune=now")
				_, err := gitx.Run(f.Repo, "cat-file", "-e", commit)
				return err != nil
			}
		},
		"tip of a branch whose merge was undone": func(t *testing.T, f testrepo.Fixture, e *Env, _ string) func() bool {
			f.Git(t, "checkout", "--quiet", "-b", "worktree-merged")
			f.Write(t, "work.md", "work\n")
			f.Commit(t, "work")
			commit := f.Git(t, "rev-parse", "HEAD")
			f.Git(t, "checkout", "--quiet", "main")
			f.Git(t, "merge", "--quiet", "--ff-only", "worktree-merged")
			apply(t, e)
			f.Git(t, "reset", "--quiet", "--hard", "HEAD~1")
			return func() bool {
				return f.Git(t, "for-each-ref", "--contains", commit) == ""
			}
		},
		"data in an ignored build folder": func(t *testing.T, f testrepo.Fixture, e *Env, dir string) func() bool {
			writeIn(t, f.Repo, ".git/info/exclude", "build/\n")
			writeIn(t, dir, "build/results.csv", "only here\n")
			apply(t, e)
			file := filepath.Join(onlyEntry(t, e).moved(), "build/results.csv")
			return func() bool { return !exists(file) }
		},
		"copied file that the main checkout lost": func(t *testing.T, f testrepo.Fixture, e *Env, dir string) func() bool {
			writeIn(t, dir, ".env", "SECRET=main-checkout\n")
			hash, err := hashFile(filepath.Join(dir, ".env"))
			if err != nil {
				t.Fatal(err)
			}
			if err := writeCopied(dir, copiedFiles{".env": hash}); err != nil {
				t.Fatal(err)
			}
			apply(t, e)
			if err := os.Remove(filepath.Join(f.Repo, ".env")); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(onlyEntry(t, e).moved(), ".env")
			return func() bool { return !exists(file) }
		},
		"commit of an annotated tag in FETCH_HEAD": func(t *testing.T, f testrepo.Fixture, e *Env, dir string) func() bool {
			remote := filepath.Join(f.Root, "remote")
			f.Git(t, "clone", "--quiet", f.Repo, remote)
			writeIn(t, remote, "upstream.md", "upstream\n")
			commitIn(t, remote, "upstream")
			testrepo.Git(t, remote, "tag", "--annotate", "--message=one", "v1")
			testrepo.Git(t, dir, "fetch", "--quiet", "--no-tags", remote, "refs/tags/v1")
			apply(t, e)
			id := onlyEntry(t, e).id()
			return func() bool { return !exists(filepath.Join(e.setAsideDir(), id)) }
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			dir := addWorktree(t, f, "expired")
			if strings.Contains(name, "HEAD log") {
				testrepo.Git(t, dir, "checkout", "--quiet", "--detach")
			}
			lost := arrange(t, f, e, dir)
			if output := discardExpired(t, f); lost() {
				t.Fatalf("LOST without a word about it:\n%s", output)
			}
		})
	}
}

// A volume of its own for the target of the link: on Linux /dev/shm is one.
func otherVolume(t *testing.T, here string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "wk-attack-")
	if given := os.Getenv("WK_ATTACK_VOLUME"); given != "" {
		dir, err = os.MkdirTemp(given, "wk-attack-")
	}
	if err != nil {
		t.Skip("no second volume; WK_ATTACK_VOLUME names one")
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	a, errA := os.Stat(here)
	b, errB := os.Stat(dir)
	if errA != nil || errB != nil || a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev {
		t.Skip("the second folder is on the same volume")
	}
	return dir
}

func moveBehindALink(t *testing.T, dir, to, link string) {
	t.Helper()
	if out, err := exec.Command("cp", "-a", dir, to).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, dir); err != nil {
		t.Fatal(err)
	}
}

func TestALinkedWorktreeStays(t *testing.T) {
	cases := map[string]func(t *testing.T, f testrepo.Fixture, dir string) (to, link string){
		"absolute link, same volume": func(_ *testing.T, f testrepo.Fixture, _ string) (string, string) {
			return filepath.Join(f.Root, "big"), filepath.Join(f.Root, "big")
		},
		"relative link, same volume": func(_ *testing.T, f testrepo.Fixture, _ string) (string, string) {
			return filepath.Join(f.Root, "big"), "../../../big"
		},
		"absolute link, other volume": func(t *testing.T, f testrepo.Fixture, _ string) (string, string) {
			to := filepath.Join(otherVolume(t, f.Repo), "big")
			return to, to
		},
	}
	for name, place := range cases {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			dir := addWorktree(t, f, "linked")
			to, link := place(t, f, dir)
			moveBehindALink(t, dir, to, link)
			var out bytes.Buffer
			err := e.GCApply(&out)
			t.Logf("%s err=%v", out.String(), err)
			if len(setAsideEntries(t, e)) == 0 {
				return
			}
			err = restoreOnly(t, e)
			info, statErr := os.Lstat(dir)
			if err != nil || statErr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the worktree is not back as it was: restore err=%v, stat err=%v", err, statErr)
			}
		})
	}
}

func TestAWorktreeWithARelativeGitFileStays(t *testing.T) {
	f, e, dir := ignoring(t)
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(dir, gd)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, dir, ".git", "gitdir: "+rel+"\n")
	testrepo.Git(t, dir, "status")
	var out bytes.Buffer
	err = e.GCApply(&out)
	if err != nil || !exists(dir) || len(setAsideEntries(t, e)) != 0 || !strings.Contains(out.String(), "relative path") {
		t.Fatalf("there %v, err %v\n%s%s", exists(dir), err, out.String(), f.Git(t, "worktree", "list"))
	}
}

func TestAWorktreeOfAnotherRepositoryThatComesDuringTheMoveStays(t *testing.T) {
	f, e, dir := ignoring(t, "node_modules/")
	other, inner := filepath.Join(f.Root, "other"), filepath.Join(dir, "node_modules/other")
	f.Git(t, "clone", "--quiet", f.Repo, other)
	gitShim(t, "case \"$all\" in *' worktree lock '*) [ -e '"+inner+"' ] || \"$REAL\" -C '"+other+"' worktree add --quiet --detach '"+inner+"';; esac")
	output := apply(t, e)
	if !strings.Contains(output, "belongs to a git repository at another place") || len(setAsideEntries(t, e)) != 0 {
		t.Fatalf("the worktree was taken:\n%s", output)
	}
	assertStays(t, filepath.Join(inner, ".git"))
}

func TestAnInnerRepositoryWithItsOwnSubmoduleMovesAlong(t *testing.T) {
	_, e, dir := ignoring(t, "node_modules/")
	inner := filepath.Join(dir, "node_modules/tool")
	mkdir(t, filepath.Join(inner, ".git/modules/part"))
	writeIn(t, inner, "part/.git", "gitdir: ../.git/modules/part\n")
	apply(t, e)
	assertStays(t, filepath.Join(onlyEntry(t, e).moved(), "node_modules/tool/part/.git"))
}

func TestAMissingFolderWithAPrivateFileKeepsItsEntry(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "gone")
	gd, err := privateGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "agent-notes.md", "private\n")
	if err := os.Rename(dir, filepath.Join(f.Root, "unmounted")); err != nil {
		t.Fatal(err)
	}
	if err := e.RemoveDead(io.Discard, dir); err == nil || !exists(filepath.Join(gd, "agent-notes.md")) {
		t.Fatalf("the private file is gone: %v", err)
	}
}

func TestAPassThatFindsAWorktreeTakenDoesNotFail(t *testing.T) {
	f, e, dir := ignoring(t)
	w, found := worktreeAt(f.Repo, dir)
	if !found {
		t.Fatal("git does not list the worktree")
	}
	f.Git(t, "worktree", "remove", dir)
	if removed, err := e.removeOne(io.Discard, w); removed || err != nil {
		t.Fatalf("removed %v, err %v; want neither", removed, err)
	}
}

func TestAWorktreeOfAnotherRepositoryKeepsItsGitData(t *testing.T) {
	f, e, dir := ignoring(t, "node_modules/")
	other := filepath.Join(f.Root, "other")
	f.Git(t, "clone", "--quiet", f.Repo, other)
	inner := filepath.Join(dir, "node_modules/other")
	mkdir(t, filepath.Dir(inner))
	testrepo.Git(t, other, "worktree", "add", "--quiet", "--detach", inner)
	writeIn(t, inner, "work.md", "only here\n")
	commitIn(t, inner, "work")
	commit := testrepo.Git(t, inner, "rev-parse", "HEAD")
	apply(t, e)
	// git gc does the same by itself for a worktree that is away for 3 months.
	testrepo.Git(t, other, "worktree", "prune")
	testrepo.Git(t, other, "gc", "--quiet", "--prune=now")
	if len(setAsideEntries(t, e)) > 0 {
		if err := restoreOnly(t, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gitx.Run(inner, "cat-file", "-e", commit); err != nil {
		t.Fatalf("LOST the commit, index and log of the inner worktree: %v", err)
	}
}

// Git empties the gitdir file and then writes it. A kill or an I/O error between the two leaves it
// empty, and git no longer lists the worktree.
func TestAMoveThatStopsInsideTheWriteOfGitdirIsRepaired(t *testing.T) {
	for _, when := range []string{"removal", "restore"} {
		t.Run(when, func(t *testing.T) {
			f, e, dir := ignoring(t)
			branch := testrepo.Git(t, dir, "branch", "--show-current")
			f.Git(t, "config", "branch."+branch+".description", "how to go on")
			gd, err := privateGitDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if when == "restore" {
				apply(t, e)
			}
			fired := filepath.Join(t.TempDir(), "fired")
			gitShim(t, "case \"$all\" in *' worktree move '*) if [ ! -e '"+fired+"' ]; then : > '"+fired+"'; \"$REAL\" \"$@\"; : > '"+gd+"/gitdir'; exit 128; fi;; esac")
			if when == "restore" {
				err = restoreOnly(t, e)
			} else {
				err = e.GCApply(io.Discard)
			}
			t.Logf("stopped: %v", err)
			idle(t, f).recoverStopped()
			if len(setAsideEntries(t, e)) > 0 {
				err = restoreOnly(t, e)
			}
			if !exists(dir) || !listed(t, f, dir) {
				t.Errorf("the worktree is not back: there=%v listed=%v err=%v", exists(dir), listed(t, f, dir), err)
			}
			if !gitx.BranchExists(f.Repo, branch) {
				t.Errorf("LOST branch %s; entries %d, references:\n%s", branch, len(setAsideEntries(t, e)), f.Git(t, "for-each-ref", "--format=%(refname)"))
			}
			if got := f.Git(t, "config", "--default", "", "branch."+branch+".description"); got == "" {
				t.Error("LOST the description of the branch")
			}
		})
	}
}

func TestARestoreGivesTheBranchSettingsBack(t *testing.T) {
	cases := map[string]struct {
		config, key, want string
		before            func(t *testing.T, f testrepo.Fixture)
	}{
		"branch made again at the same commit": {"description = keep me", "description", "keep me", func(t *testing.T, f testrepo.Fixture) { f.Git(t, "branch", "worktree-set", "main") }},
		"setting without a value":              {"rebase", "--type=bool rebase", "true", nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			e := idle(t, f)
			f.Git(t, "branch", "worktree-set", "main")
			config := filepath.Join(f.Repo, ".git/config")
			writeIn(t, f.Repo, ".git/config", read(t, config)+"[branch \"worktree-set\"]\n\t"+c.config+"\n")
			apply(t, e)
			if c.before != nil {
				c.before(t, f)
			}
			if err := restoreOnly(t, e); err != nil {
				t.Fatal(err)
			}
			args := strings.Fields(c.key)
			args[len(args)-1] = "branch.worktree-set." + args[len(args)-1]
			if got := f.Git(t, append([]string{"config", "--default", ""}, args...)...); got != c.want {
				t.Fatalf("%s = %q, want %q, and the entry is gone", c.key, got, c.want)
			}
		})
	}
}

func TestARestoreGivesTheSameHead(t *testing.T) {
	t.Run("bisect", func(t *testing.T) {
		f, e, dir := ignoring(t)
		branch := testrepo.Git(t, dir, "branch", "--show-current")
		testrepo.Git(t, dir, "bisect", "start")
		removeByHook(t, f, dir)
		if err := restoreOnly(t, e); err != nil {
			t.Fatal(err)
		}
		if got := testrepo.Git(t, dir, "branch", "--show-current"); got != branch {
			t.Fatalf("on branch %q, want %q", got, branch)
		}
	})
	t.Run("switch to a new branch during the hook", func(t *testing.T) {
		f, e, dir := ignoring(t)
		fired := filepath.Join(t.TempDir(), "fired")
		gitShim(t, "case \"$all\" in *' worktree lock '*) if [ ! -e '"+fired+"' ]; then : > '"+fired+"'; \"$REAL\" -C '"+dir+"' switch --quiet -c feature; fi;; esac")
		if _, err := WorktreeRemove(f.Home, strings.NewReader(`{"worktree_path":"`+dir+`"}`)); err == nil || len(setAsideEntries(t, e)) != 0 {
			t.Fatalf("the hook took a worktree that moved to another branch: %v", err)
		}
		if got := testrepo.Git(t, dir, "branch", "--show-current"); got != "feature" {
			t.Fatalf("on branch %q, want feature", got)
		}
	})
}

func TestARestoreRefusesAFolderThatAppears(t *testing.T) {
	_, e, dir := ignoring(t)
	apply(t, e)
	gitShim(t, "case \"$all\" in *' worktree move '*) mkdir -p '"+dir+"';; esac")
	if err := restoreOnly(t, e); err == nil && !exists(filepath.Join(dir, "README.md")) {
		t.Fatalf("restore reports success, and the worktree is at %s", filepath.Join(dir, filepath.Base(dir)))
	}
}

func TestTheOuterWorktreeIsRestoredFirst(t *testing.T) {
	f, e, outer := ignoring(t, "build/")
	inner := filepath.Join(outer, "build/inner")
	f.Git(t, "worktree", "add", "--quiet", "-b", "worktree-inner", inner, "main")
	apply(t, e)
	apply(t, e)
	entryOf := map[string]string{}
	for _, entry := range setAsideEntries(t, e) {
		entryOf[entry.record.Worktree] = entry.id()
	}
	if err := e.RestoreSetAside(io.Discard, entryOf[inner]); err == nil || !strings.Contains(err.Error(), entryOf[outer]) {
		t.Fatalf("the restore of the inner worktree gave %v; want the name of the outer entry", err)
	}
	for _, dir := range []string{outer, inner} {
		if err := e.RestoreSetAside(io.Discard, entryOf[dir]); err != nil {
			t.Fatal(err)
		}
		assertStays(t, dir)
	}
}

func TestABranchWithASettingThatIsNotUTF8Stays(t *testing.T) {
	f := testrepo.New(t)
	f.Git(t, "branch", "worktree-set", "main")
	writeIn(t, f.Repo, ".git/config", read(t, filepath.Join(f.Repo, ".git/config"))+"[branch \"worktree-set\"]\n\tdescription = caf\xe9\n")
	apply(t, idle(t, f))
	if !gitx.BranchExists(f.Repo, "worktree-set") || f.Git(t, "config", "branch.worktree-set.description") != "caf\xe9" {
		t.Fatal("the branch or its setting is gone")
	}
}

func TestARestoreKeepsTheNewSettingOfABranchMadeAgain(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	f.Git(t, "branch", "worktree-set", "main")
	f.Git(t, "config", "branch.worktree-set.description", "old")
	apply(t, e)
	f.Git(t, "branch", "worktree-set", "main")
	f.Git(t, "config", "branch.worktree-set.description", "new")
	if err := restoreOnly(t, e); err != nil {
		t.Fatal(err)
	}
	if got := f.Git(t, "config", "--get-all", "branch.worktree-set.description"); got != "new" {
		t.Fatalf("description = %q, want new", got)
	}
}

func TestAFolderOfARemovalThatNeverStartedIsCleared(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	bare, other := filepath.Join(e.setAsideDir(), "20270102-1"), filepath.Join(e.setAsideDir(), "20270102-2")
	recent := filepath.Join(e.setAsideDir(), "20270102-3")
	mkdir(t, bare)
	mkdir(t, recent)
	writeIn(t, other, "work.md", "only here\n")
	old := time.Now().Add(-2 * gitLockLife)
	for _, dir := range []string{bare, other} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.recoverStopped()
	if exists(bare) || !exists(recent) || !exists(filepath.Join(other, "work.md")) {
		t.Fatalf("bare %v, recent %v, other %v; want only the bare one gone", exists(bare), exists(recent), exists(other))
	}
}

func TestDiscardRefusesALateChangeOfTheGitData(t *testing.T) {
	_, e, dir := ignoring(t)
	apply(t, e)
	entry := onlyEntry(t, e)
	gd, err := privateGitDir(entry.moved())
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, gd, "late.txt", "late\n")
	testrepo.Git(t, entry.moved(), "update-ref", "refs/worktree/late", testrepo.Git(t, entry.moved(), "commit-tree", "-m", "late", "HEAD^{tree}"))
	if err := e.DiscardSetAside(io.Discard, entry.id()); err == nil {
		t.Fatalf("discard of %s deletes a reference and a file that came after it was set aside", dir)
	}
}

func TestADiscardThatStoppedAfterItsRenameContinues(t *testing.T) {
	_, e, _ := ignoring(t)
	apply(t, e)
	entry := onlyEntry(t, e)
	if err := os.Rename(entry.entry, filepath.Join(e.setAsideDir(), deletingPrefix+entry.id())); err != nil {
		t.Fatal(err)
	}
	if err := e.DiscardSetAside(io.Discard, entry.id()); err != nil {
		t.Fatal(err)
	}
}

func TestARestoreThatFailsLeavesTheStateOfTheEntry(t *testing.T) {
	for _, finished := range []bool{true, false} {
		t.Run(fmt.Sprintf("finished %v", finished), func(t *testing.T) {
			_, e, _ := ignoring(t)
			apply(t, e)
			entry := onlyEntry(t, e)
			entry.record.RemovalFinished = finished
			if err := writeSetAsideRecord(entry); err != nil {
				t.Fatal(err)
			}
			gitShim(t, "case \"$all\" in *' worktree move '*) exit 128;; esac")
			if err := restoreOnly(t, e); err == nil {
				t.Fatal("the restore reports success")
			}
			if got := onlyEntry(t, e).record.RemovalFinished; got != finished {
				t.Fatalf("finished = %v, want %v", got, finished)
			}
		})
	}
}

func TestASlotCommitThatComesAfterThePinsIsPinnedToo(t *testing.T) {
	f, e, log, slot := outdatedSlot(t)
	outdate(t, e)
	out := filepath.Join(t.TempDir(), "late-commit")
	moved := filepath.Join(e.setAsideDir(), "*", setAsideWorktreeName, filepath.Base(slot))
	gitShim(t, "case \"$all\" in *' ls-files --stage -v '*) for d in "+moved+"; do if [ -d \"$d\" ] && [ ! -e '"+out+"' ]; then : > '"+out+"'; "+
		"(\"$REAL\" -C \"$d\" commit --quiet --no-verify --allow-empty -m late; \"$REAL\" -C \"$d\" rev-parse HEAD > '"+out+"'; \"$REAL\" -C \"$d\" checkout --quiet --detach HEAD~1) >&2; fi; done;; esac")
	mustFill(t, e)
	commit := strings.TrimSpace(read(t, out))
	onlyEntry(t, e)
	if pins := f.Git(t, "for-each-ref", "--format=%(objectname)", gitx.RetiredRefs); commit == "" || !strings.Contains(pins, commit) {
		t.Fatalf("no pin for the late commit %q; pins %q\n%s", commit, pins, log)
	}
}

func TestDiscardByNameDeletesAnEntryWhoseMergeWasUndone(t *testing.T) {
	f := testrepo.New(t)
	e := idle(t, f)
	dir := addWorktree(t, f, "merged")
	writeIn(t, dir, "work.md", "work\n")
	commitIn(t, dir, "work")
	f.Git(t, "merge", "--quiet", "--ff-only", "worktree-merged")
	apply(t, e)
	f.Git(t, "reset", "--quiet", "--hard", "HEAD~1")
	var out bytes.Buffer
	if err := e.DiscardSetAside(&out, onlyEntry(t, e).id()); err != nil || !strings.Contains(out.String(), "it had 1 commit that main does not hold") {
		t.Fatalf("%q, %v; want a deletion that names the commit", out.String(), err)
	}
}
