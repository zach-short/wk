package slot

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func noBroken(folders string) []string {
	return []string{"sh", "-e", "-c", "! grep -rq BROKEN " + folders}
}

func (f cacheFixture) passesThenFailsAfter(t *testing.T, gate []string, change func()) {
	t.Helper()
	if code, stderr := f.run(nil, gate...); code != 0 {
		t.Fatalf("before the change: exit %d, %q", code, stderr)
	}
	change()
	if code, stderr := f.run(nil, gate...); code != 1 {
		t.Fatalf("after the change: exit %d, %q; want a real run with exit 1", code, stderr)
	}
}

func TestCacheSeesAChangeInASparseExcludedFolder(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	tree := filepath.Join(f.repo.Root, "agent-1")
	f.repo.Git(t, "worktree", "add", "-q", "--no-checkout", "-b", "wk/1", tree)
	testrepo.Git(t, tree, "sparse-checkout", "set", "--no-cone", "/*", "!/docs/incomplete/")
	testrepo.Git(t, tree, "checkout", "-q")
	f.repo.Repo = tree
	f.passesThenFailsAfter(t, noBroken("docs web"), func() {
		f.repo.Write(t, "docs/incomplete/plan/PLAN.md", "BROKEN\n")
	})
}

func TestCacheStillSkipsInASparseWorktree(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	tree := filepath.Join(f.repo.Root, "agent-1")
	f.repo.Git(t, "worktree", "add", "-q", "--no-checkout", "-b", "wk/1", tree)
	testrepo.Git(t, tree, "sparse-checkout", "set", "--no-cone", "/*", "!/docs/incomplete/")
	testrepo.Git(t, tree, "checkout", "-q")
	f.repo.Repo = tree
	before := f.repo.Git(t, "ls-files", "-v", "--stage")
	f.run(nil, f.counted("0")...)
	if _, stderr := f.run(nil, f.counted("0")...); f.ran() != 1 || !strings.Contains(stderr, "cached pass") {
		t.Fatalf("ran %d times, %q; want one run and a cached pass", f.ran(), stderr)
	}
	if after := f.repo.Git(t, "ls-files", "-v", "--stage"); after != before {
		t.Fatalf("the real index changed:\n%s\nwant\n%s", after, before)
	}
}

func TestCacheSeesAChangeUnderAHidingMark(t *testing.T) {
	for _, mark := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(mark, func(t *testing.T) {
			f := newCacheFixture(t, cacheSlotsTOML)
			f.repo.Git(t, "update-index", mark, "web/page.ts")
			f.passesThenFailsAfter(t, noBroken("web"), func() { f.repo.Write(t, "web/page.ts", "BROKEN\n") })
		})
	}
}

func TestCacheSeesAChangeInATrackedFileThatIsAlsoIgnored(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	f.run(nil, noBroken("web")...)
	f.repo.Write(t, ".gitignore", "web/kept.ts\n")
	f.repo.Write(t, "web/kept.ts", "ok\n")
	f.repo.Git(t, "add", "-f", "web/kept.ts", ".gitignore")
	f.passesThenFailsAfter(t, noBroken("web"), func() { f.repo.Write(t, "web/kept.ts", "BROKEN\n") })
}

func TestCacheSeesAnEditOfTheSameSizeInTheSameSecond(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	f.repo.Write(t, "web/page.ts", "INTACT\n")
	f.repo.Commit(t, "six letters")
	index := strings.TrimSpace(f.repo.Git(t, "rev-parse", "--absolute-git-dir")) + "/index"
	info, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(f.repo.Repo, "web/page.ts")
	f.repo.Write(t, "web/page.ts", "BROKEN\n")
	if err := os.Chtimes(page, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if code, stderr := f.run(nil, noBroken("web")...); code != 1 {
		t.Fatalf("exit %d, %q; want exit 1", code, stderr)
	}
	if tree, err := treeHash(f.repo.Repo); err != nil || tree == strings.TrimSpace(f.repo.Git(t, "rev-parse", "HEAD^{tree}")) {
		t.Fatalf("the hash %s (%v) is the one of the commit", tree, err)
	}
}

func TestCacheIsOffWithARepositoryInsideTheCheckout(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	f.repo.Write(t, "web/lib/a.ts", "ok\n")
	lib := filepath.Join(f.repo.Repo, "web", "lib")
	testrepo.Git(t, lib, "init", "-q")
	testrepo.Git(t, lib, "add", "--all")
	testrepo.Git(t, lib, "commit", "-q", "-m", "lib")
	f.repo.Commit(t, "add web/lib as a submodule entry")
	_, stderr := f.run(nil, f.counted("0")...)
	if !strings.Contains(stderr, "gate cache not used: web/lib is a repository of its own") {
		t.Fatalf("stderr %q does not name the repository", stderr)
	}
	f.passesThenFailsAfter(t, noBroken("web"), func() { f.repo.Write(t, "web/lib/a.ts", "BROKEN\n") })
}

func TestCacheIsOnWithAnEmptySubmoduleFolder(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	head := strings.TrimSpace(f.repo.Git(t, "rev-parse", "HEAD"))
	f.repo.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+head+",web/lib")
	if err := os.MkdirAll(filepath.Join(f.repo.Repo, "web", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.run(nil, f.counted("0")...)
	if f.run(nil, f.counted("0")...); f.ran() != 1 {
		t.Fatalf("ran %d times, want 1", f.ran())
	}
}

func TestCacheDoesNotStoreARunThatASignalStopped(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	ready := filepath.Join(f.repo.Root, "ready")
	script := `trap 'exit 0' TERM; touch "$1"; for i in 1 2 3 4 5 6 7 8 9 10; do sleep 0.1; done; exit 1`
	gate := []string{"sh", "-e", "-c", script, "sh", ready}
	p := start(t, spec{Class: "check", Dir: f.repo.Repo, Home: f.repo.Home}, gate...)
	eventually(t, "the trap", func() bool { return exists(ready) })
	if err := syscall.Kill(p.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	p.waitCode(0)
	if stored := f.entries(); len(stored) != 0 {
		t.Fatalf("stored %v, want nothing", stored)
	}
	if code, stderr := f.run(nil, gate...); code != 1 {
		t.Fatalf("next run: exit %d, %q; want a real run with exit 1", code, stderr)
	}
}
