package disk

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/clone"
	"github.com/zach-short/wk/internal/procs"
)

// bench is one registered run with a repository in it: tracked source, ignored build output.
type bench struct {
	t    *testing.T
	led  *Ledger
	c    *Cleaner
	root string
	repo string
	open []procs.Proc
}

func newBench(t *testing.T) *bench {
	t.Helper()
	l, _ := testLedger(t, testConfig, 50000)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, led: l, root: root, repo: filepath.Join(root, "tree")}
	b.c = NewCleaner(l)
	b.c.Open = func() ([]procs.Proc, error) { return b.open, nil }
	b.c.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	b.write("tree/.gitignore", ".next/\nnode_modules/\n")
	b.write("tree/web/page.tsx", "source")
	b.build("tree/web/.next")
	b.git("init", "-q")
	b.git("add", "-A")
	b.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "base")
	return b
}

func (b *bench) path(rel string) string { return filepath.Join(b.root, rel) }

// inCase gives rel in the letter case of typed where the volume ignores case, and rel where it does not.
func (b *bench) inCase(typed, rel string) string {
	if b.ignoresCase() {
		return typed
	}
	return rel
}

func (b *bench) ignoresCase() bool { return exists(b.path("TREE/WEB/PAGE.TSX")) }

func (b *bench) needIgnoredCase() {
	b.t.Helper()
	if !b.ignoresCase() {
		b.t.Skip("this volume is case-sensitive: TREE is another folder than tree")
	}
}

func (b *bench) write(rel, text string) {
	b.t.Helper()
	p := b.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) build(rel string) {
	b.write(rel+"/build-manifest.json", "{}")
	b.write(rel+"/BUILD_ID", "x")
	b.write(rel+"/server/app.js", strings.Repeat("s", 9000))
	b.write(rel+"/cache/turbopack/1", strings.Repeat("c", 300000))
}

func (b *bench) git(args ...string) {
	b.t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", b.repo}, args...)...).CombinedOutput(); err != nil {
		b.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (b *bench) own(caches bool, keep ...string) {
	b.t.Helper()
	if err := b.led.Register(b.root, "lane", 0, caches, keep); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) done() {
	b.t.Helper()
	b.own(false)
	if err := b.led.Finish(b.root, "lane", nil); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) plan() Plan {
	b.t.Helper()
	p, err := b.c.Plan([]string{b.root})
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

// wantKept fails unless the build stays and some kept item gives why as a reason. Its cache must
// stay too, unless cacheGoes: some reasons are about files beside the cache, not about it.
func (b *bench) wantKept(why string, cacheGoes ...bool) {
	b.t.Helper()
	p := b.plan()
	for _, it := range p.Remove {
		if it.Kind != KindNextCache || len(cacheGoes) == 0 || !cacheGoes[0] {
			b.t.Fatalf("would remove %s: %s", it.Path, it.Reason)
		}
	}
	for _, it := range p.Kept {
		if strings.Contains(it.Reason, why) {
			return
		}
	}
	b.t.Fatalf("no kept item says %q: %+v", why, p.Kept)
}

func (b *bench) apply(p Plan) Result {
	b.t.Helper()
	res, err := b.c.Apply(p.ID, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	return res
}

func TestCleanRemovesOnlyTheBuildOfADoneRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("tree/web/page.tsx", "changed and not committed")
	b.write("tree/proof.patch", "untracked")
	b.wantKept("no registered run owns it")
	b.own(false)
	b.wantKept("has not said it is done")
	b.done()
	p := b.plan()
	if len(p.Remove) != 1 || p.Remove[0].Kind != KindNextBuild || !exists(p.Remove[0].Path) {
		t.Fatalf("plan %+v, want the one build and nothing removed yet", p.Remove)
	}
	res := b.apply(p)
	if res.Removed != 1 || res.FreedBytes < 300000 || exists(b.path("tree/web/.next")) {
		t.Fatalf("result %+v", res)
	}
	for _, f := range []string{"tree/web/page.tsx", "tree/proof.patch", "tree/.git/HEAD"} {
		if !exists(b.path(f)) {
			t.Fatalf("%s is gone", f)
		}
	}
	if again := b.apply(p); again.Removed != 0 || again.Kept != 0 {
		t.Fatalf("a second apply did something: %+v", again)
	}
}

func TestActiveRunLetsOnlyItsCachesGo(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.own(true)
	p := b.plan()
	if len(p.Remove) != 1 || p.Remove[0].Kind != KindNextCache {
		t.Fatalf("plan %+v, want the cache alone", p)
	}
	b.apply(p)
	if exists(b.path("tree/web/.next/cache")) || !exists(b.path("tree/web/.next/server/app.js")) {
		t.Fatal("want the cache gone and the build there")
	}
	b.build("tree/web/.next")
	b.own(true, "tree/web")
	b.wantKept("its owner keeps")
}

func TestCleanKeepsWork(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, why string
		cacheGoes bool
		set       func(*bench)
	}{
		{"tracked file", "git tracks files in it", true, func(b *bench) {
			b.write("tree/web/.next/fixture.json", "work")
			b.git("add", "-f", "web/.next/fixture.json")
		}},
		{"not ignored", "git does not ignore it", false, func(b *bench) { b.write("tree/.gitignore", "node_modules/\n") }},
		{"no repository", "in no git repository", true, func(b *bench) {
			if err := os.RemoveAll(b.path("tree/.git")); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"nested checkout", "a git checkout in it", true, func(b *bench) { b.write("tree/web/.next/server/clone/.git/HEAD", "ref") }},
		{"database beside the build", "it also holds dev.sqlite", true, func(b *bench) { b.write("tree/web/.next/dev.sqlite", "rows") }},
		{"database in the cache", "dev.sqlite", false, func(b *bench) { b.write("tree/web/.next/cache/dev.sqlite", "rows") }},
		{"patch deep in the build", "a patch, a database", true, func(b *bench) { b.write("tree/web/.next/server/app/fix.patch", "work") }},
		{"linked in another case", "links to it", true, func(b *bench) {
			b.needIgnoredCase()
			if err := os.Symlink(b.path("TREE/web/.next"), b.path("borrowed")); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"built app inside", "a built app", true, func(b *bench) { b.write("tree/web/.next/server/Phone.app/Info.plist", "{}") }},
		{"protected by a link", "disk.toml protects", false, func(b *bench) {
			link := filepath.Join(b.t.TempDir(), "link")
			if err := os.Symlink(b.path("tree"), link); err != nil {
				b.t.Fatal(err)
			}
			b.led.cfg.Protect = []string{link}
		}},
		{"protected in another case", "disk.toml protects", false, func(b *bench) {
			b.needIgnoredCase()
			b.led.cfg.Protect = []string{b.path("TREE")}
		}},
		{"unprintable path", "characters lsof does not print", false, func(b *bench) {
			if err := os.Rename(b.path("tree"), b.path("tr\nee")); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"broken repository", "git could not read the repository", false, func(b *bench) {
			if err := os.WriteFile(b.path("tree/.git/config"), []byte("[core\n"), 0o644); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"recent change", "it must be quiet", false, func(b *bench) { b.c.Now = time.Now }},
		{"open file", "process 7 node has", false, func(b *bench) {
			b.open = []procs.Proc{{PID: 7, Command: "node", Cwd: b.path("tree/web")}}
		}},
		{"linked from another tree", "links to it", true, func(b *bench) {
			if err := os.Symlink(b.path("tree/web/.next"), b.path("borrowed")); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"kept, then registered again", "its owner keeps", false, func(b *bench) {
			b.own(false, b.inCase("tree/WEB", "tree/web"))
			b.own(false)
			if err := b.led.Finish(b.root, "lane", nil); err != nil {
				b.t.Fatal(err)
			}
		}},
		{"claimed", "has disk reserved", false, func(b *bench) {
			r, _, err := b.led.Reserve(Job{Class: "heavy", NeedMB: 4000, Workspace: b.path("tree/web"), Command: "next build"})
			if err != nil || r == nil {
				b.t.Fatal(r, err)
			}
			b.t.Cleanup(func() { _ = r.Release() })
		}},
		{"protected", "disk.toml protects", false, func(b *bench) { b.led.cfg.Protect = []string{b.path("tree")} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.done()
			c.set(b)
			b.wantKept(c.why, c.cacheGoes)
		})
	}
}

// TestSimulatorInUse runs a real program from a derived data folder, as a simulator test does. The
// program is not inside the .app: macOS never let one start from a bundle this test made up, on a
// busy machine (2026-12-22).
func TestSimulatorInUse(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("dd/info.plist", "<key>WorkspacePath</key>")
	b.write("dd/Build/Intermediates.noindex/a.o", "object")
	b.write("dd/Build/Products/Release/App.app/Info.plist", "{}")
	app := b.path("dd/Build/Products/Release/walk")
	// Another process writes the program: a parallel test that forks while this one has it open for
	// writing makes Linux refuse to start it.
	if out, err := exec.Command("cp", os.Args[0], app).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v\n%s", err, out)
	}
	b.done()
	b.c.Open = procs.Open
	run := exec.Command(app)
	run.Env = append(os.Environ(), appEnv+"=1")
	ready, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	slow := time.AfterFunc(time.Minute, func() { _ = run.Process.Kill() })
	if _, err := ready.Read(make([]byte, 1)); err != nil {
		t.Fatalf("the program did not start: %v", err)
	}
	slow.Stop()
	defer func() { _ = run.Process.Kill(); _ = run.Wait() }()
	for _, it := range b.plan().Remove {
		if it.Kind == KindXcodeInter {
			t.Fatalf("would remove %s under a running app", it.Path)
		}
	}
	_ = run.Process.Kill()
	_ = run.Wait()
	b.c.last = nil // the list of open files from the plan above is still fresh enough to be used
	p := b.plan()
	b.apply(p)
	if exists(b.path("dd/Build/Intermediates.noindex")) || !exists(app) {
		t.Fatalf("want the intermediates gone and the built app there: %+v", p.Remove)
	}
}

func TestSymlinksAreNeverFollowed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	outside := t.TempDir()
	precious := filepath.Join(outside, "precious")
	if err := os.WriteFile(precious, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"tree/web/.next/server/out", "tree/elsewhere"} {
		if err := os.Symlink(outside, b.path(link)); err != nil {
			t.Fatal(err)
		}
	}
	b.done()
	p := b.plan()
	b.apply(p)
	if !exists(precious) {
		t.Fatal("a file outside the run was deleted through a symlink")
	}
	// The build became a link after the plan: another folder now has its name.
	b.build("tree/web/.next")
	p = b.plan()
	real := b.path("moved")
	if err := os.Rename(b.path("tree/web/.next"), real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, b.path("tree/web/.next")); err != nil {
		t.Fatal(err)
	}
	if res := b.apply(p); res.Removed != 0 || !exists(filepath.Join(real, "BUILD_ID")) {
		t.Fatalf("followed a symlink: %+v", res)
	}
}

// TestApplyAsksTheOwnerAgain changes only the registration after the plan, not one file.
func TestApplyAsksTheOwnerAgain(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	b.own(false)
	if res := b.apply(p); res.Removed != 0 || !exists(b.path("tree/web/.next/BUILD_ID")) {
		t.Fatalf("removed from a run its owner took back: %+v", res)
	}
}

// TestApplyKeepsAFolderMovedOutOfTheRun swaps the folder above the build for a link to where it
// went. The build is the same inode with the same files, and only its real path gives it away.
func TestApplyKeepsAFolderMovedOutOfTheRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	away := filepath.Join(filepath.Dir(b.root), "away-"+filepath.Base(b.root))
	if err := os.Rename(b.path("tree/web"), away); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(away, b.path("tree/web")); err != nil {
		t.Fatal(err)
	}
	if res := b.apply(p); res.Removed != 0 || !exists(filepath.Join(away, ".next/BUILD_ID")) {
		t.Fatalf("removed a build outside the run: %+v", res)
	}
}

func TestApplyKeepsWhatChangedAfterThePlan(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	b.write("tree/web/.next/server/new.js", "a build wrote this")
	if res := b.apply(p); res.Removed != 0 || res.Kept != 1 || !exists(b.path("tree/web/.next/server/new.js")) {
		t.Fatalf("result %+v", res)
	}
}

// TestApplyPutsBackWhatWasOpenedDuringTheMove has a process appear between the check and the look
// after the move.
func TestApplyPutsBackWhatWasOpenedDuringTheMove(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	b.c.last, b.c.Open = []procs.Proc{}, func() ([]procs.Proc, error) {
		return []procs.Proc{{PID: 9, Command: "node", Cwd: b.path("tree/web")}}, nil
	}
	b.c.lastAt = time.Now()
	res := b.apply(p)
	if res.Removed != 0 || !strings.Contains(strings.Join(res.Lines, ""), "opened") || !exists(b.path("tree/web/.next/BUILD_ID")) {
		t.Fatalf("result %+v", res)
	}
}

func TestInterruptedCleanupIsFinished(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"before the move", "after the move", "half deleted", "before the last line"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.done()
			p := b.plan()
			it := p.Remove[0]
			trash := filepath.Join(filepath.Dir(it.Path), fmt.Sprintf(".wk-trash-%s-1", p.ID))
			if err := os.MkdirAll(filepath.Join(b.led.cfg.Dir, "applied"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := b.c.log(p.ID, entryLine{N: 1, Step: stepMoving, Path: it.Path, Trash: trash, Ino: it.Ino, Private: 5}); err != nil {
				t.Fatal(err)
			}
			if at != "before the move" {
				if err := os.Rename(it.Path, trash); err != nil {
					t.Fatal(err)
				}
			}
			if at == "half deleted" {
				if err := os.RemoveAll(filepath.Join(trash, "server")); err != nil {
					t.Fatal(err)
				}
			}
			if at == "before the last line" {
				if err := os.RemoveAll(trash); err != nil {
					t.Fatal(err)
				}
			}
			if r, err := b.led.Report(time.Now()); err != nil || (len(r.Unfinished) > 0) != (at == "after the move" || at == "half deleted") {
				t.Fatalf("report names %v as unfinished, %v", r.Unfinished, err)
			}
			res := b.apply(p)
			if exists(it.Path) || exists(trash) || res.Kept != 0 {
				t.Fatalf("left over: item %v, trash %v, %+v", exists(it.Path), exists(trash), res)
			}
		})
	}
}

// TestFinishRefusesAnotherFolder keeps a crash journal from deleting what someone made since.
func TestFinishRefusesAnotherFolder(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	trash := b.path("tree/web/.wk-trash-x")
	b.write("tree/web/.wk-trash-x/work", "someone's")
	if err := os.MkdirAll(filepath.Join(b.led.cfg.Dir, "applied"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := b.c.log(p.ID, entryLine{N: 1, Step: stepMoving, Path: p.Remove[0].Path, Trash: trash, Ino: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.c.Apply(p.ID, nil); err == nil || !exists(filepath.Join(trash, "work")) {
		t.Fatalf("Apply: %v", err)
	}
}

const scanSize = 4 << 20

func scanFolder(t *testing.T, dir string) {
	t.Helper()
	data := make([]byte, scanSize)
	for i := range data {
		data[i] = byte(i * 7)
	}
	if err := errorsJoin(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "f"), data, 0o644)); err != nil {
		t.Fatal(err)
	}
}

// placed flushes file: APFS gives a private size only for blocks it has already placed.
func placed(t *testing.T, file string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := errorsJoin(f.Sync(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// TestScanTellsClonesFromCopies is the reason the report has its own size: du counts all three.
func TestScanTellsClonesFromCopies(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("needs clonefile(2) and the private size of APFS, which only macOS has")
	}
	root := t.TempDir()
	scanFolder(t, filepath.Join(root, "a"))
	if err := clone.Dir(filepath.Join(root, "a"), filepath.Join(root, "b")); err != nil {
		t.Fatal(err)
	}
	placed(t, filepath.Join(root, "a/f"))
	cloned, err := Scan(filepath.Join(root, "b"))
	if err != nil || cloned.Allocated < scanSize || cloned.Private >= scanSize/8 {
		t.Fatalf("clone %+v, %v; want it allocated and not private", cloned, err)
	}
	if all, err := Scan(root); err != nil || all.Allocated < 2*scanSize {
		t.Fatalf("all %+v, %v; want both allocated", all, err)
	}
}

func TestScanCountsLinksOnceAndASparseFileAsEmpty(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scanFolder(t, filepath.Join(root, "alone"))
	if err := os.Link(filepath.Join(root, "alone/f"), filepath.Join(root, "alone/g")); err != nil {
		t.Fatal(err)
	}
	sparse, err := os.Create(filepath.Join(root, "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errorsJoin(sparse.Truncate(1<<30), sparse.Sync(), sparse.Close()); err != nil {
		t.Fatal(err)
	}
	placed(t, filepath.Join(root, "alone/f"))
	alone, err := Scan(filepath.Join(root, "alone"))
	if err != nil || alone.Private < scanSize || alone.Private > scanSize+scanSize/8 || alone.Files != 2 {
		t.Fatalf("two links to one file %+v, %v; want it counted once", alone, err)
	}
	if all, err := Scan(root); err != nil || all.Logical < 1<<30 || all.Allocated > 2*scanSize {
		t.Fatalf("all %+v, %v; want the sparse file logical and not allocated", all, err)
	}
}

func errorsJoin(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// TestLookalikesStay has folders that match a build by content and are someone's work.
func TestLookalikesStay(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("tree/.gitignore", ".next/\nreleases/\n.cache/\n")
	b.write("tree/site/build-manifest.json", "{}")
	b.write("tree/site/cache/lru.go", "package cache")
	b.build("tree/releases/web-1.4.0")
	b.build("tree/on-c28-next-old")
	makeGoCache(t, b.path("tree/.cache"), 1000, 0)
	b.write("tree/.cache/fix.patch", "work")
	makeGoCache(t, b.path("gocache"), 1000, 0)
	b.write("gocache/00/notes-a", "work")
	b.write("dd/info.plist", "<key>WorkspacePath</key>")
	b.write("dd/Build/Intermediates.noindex/ArchiveIntermediates/x/App.app/App", "app")
	b.done()
	p := b.plan()
	b.apply(p)
	for _, f := range []string{"tree/site/cache/lru.go", "tree/releases/web-1.4.0/BUILD_ID", "tree/on-c28-next-old/BUILD_ID", "tree/.cache/fix.patch",
		"gocache/00/notes-a", "dd/Build/Intermediates.noindex/ArchiveIntermediates/x/App.app/App"} {
		if !exists(b.path(f)) {
			t.Errorf("%s is gone", f)
		}
	}
	if len(p.Remove) != 1 {
		t.Errorf("%d items to remove, want the one real build: %+v", len(p.Remove), p.Remove)
	}
}

// TestNewFolderAtAnOldRunsPath: worktree paths are named by row and come back.
func TestNewFolderAtAnOldRunsPath(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	old := b.root + "-old"
	if err := os.Rename(b.root, old); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(b.root, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	b.wantKept("no registered run owns it")
	if err := b.led.Register(b.root, "the next one", 0, false, nil); err != nil {
		t.Fatal(err)
	}
}

// TestOlderTimeOnAnActiveRun: rsync -a and touch -t set the run's folder to an older time, and on
// macOS its birth time follows. An outer run that is done must not take over the inner one's build.
func TestOlderTimeOnAnActiveRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	if err := b.led.Register(b.path("tree"), "inner", 0, true, nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-1000 * time.Hour)
	if err := os.Chtimes(b.path("tree"), old, old); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		b.wantKept("changed its birth time")
	} else {
		b.wantKept("belongs to inner, which has not said it is done", true)
	}
	if err := b.led.Register(b.path("tree"), "another", 0, false, nil); err == nil {
		t.Fatal("another owner took the active run")
	}
}

func TestMissingProtectedPathStopsThePlan(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	b.led.cfg.Protect = []string{b.path("tre")}
	if _, err := b.c.Plan([]string{b.root}); err == nil {
		t.Fatal("a mistyped protect path was passed over")
	}
}

// TestUseIsSeenThroughAnyPath runs real lsof against a process inside a run with an accent in its
// name, registered in the wrong letter case.
func TestUseIsSeenThroughAnyPath(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	b := newBench(t)
	if err := os.Rename(b.path("tree"), b.path("Café")); err != nil {
		t.Fatal(err)
	}
	makeGoCache(t, b.path("Cache/go"), 1000, 0)
	b.c.Open = procs.Open
	for _, d := range []string{"Café/web", "Cache/go/00"} {
		sleep := exec.Command("sleep", "60")
		sleep.Dir = b.path(d)
		if err := sleep.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sleep.Process.Kill(); _ = sleep.Wait() }()
	}
	if upper := filepath.Join(filepath.Dir(b.root), strings.ToUpper(filepath.Base(b.root))); exists(upper) {
		b.root = upper
	}
	b.done()
	p := b.plan()
	if len(p.Remove) != 0 || len(p.Kept) == 0 {
		t.Fatalf("would remove %+v from a folder in use", p.Remove)
	}
	for _, it := range p.Kept {
		if !strings.Contains(it.Reason, "open") {
			t.Errorf("%s: %s; want the process named", it.Path, it.Reason)
		}
	}
}

func TestLiveJobKeepsTheGoCachesOfItsRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	makeGoCache(t, b.path("gocache"), 1000, 0)
	b.own(true)
	// The shell gives a path as it was typed, here in another case and through /var.
	typed := strings.TrimPrefix(b.path(b.inCase("ELSEWHERE", "elsewhere")), "/private")
	if err := os.Mkdir(b.path("elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, _, err := b.led.Reserve(Job{Class: "heavy", NeedMB: 4000, Workspace: typed})
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	keepsCache := func() bool {
		for _, it := range b.plan().Kept {
			if it.Kind == KindGoCache {
				return true
			}
		}
		return false
	}
	if !keepsCache() {
		t.Fatal("the cache of a run with a live job may go")
	}
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if keepsCache() {
		t.Fatal("the cache stays after the job ended")
	}
	b.c.Now = func() time.Time { return time.Now().Add(90 * time.Minute) }
	if !keepsCache() {
		t.Fatal("a cache marked 90 minutes ago may go, although a build of 31 minutes could be using it")
	}
}

// TestInterruptedCleanupAsksAgain crashes right after the move, with a process inside the folder.
func TestInterruptedCleanupAsksAgain(t *testing.T) {
	t.Parallel()
	for _, taken := range []bool{false, true} {
		b := newBench(t)
		b.done()
		p := b.plan()
		it := p.Remove[0]
		trash := filepath.Join(filepath.Dir(it.Path), ".wk-trash-x")
		if err := os.MkdirAll(filepath.Join(b.led.cfg.Dir, "applied"), 0o755); err != nil {
			t.Fatal(err)
		}
		// A torn line from an even earlier crash comes first.
		if err := os.WriteFile(b.c.journal(p.ID), []byte(`{"n":1,"st`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := b.c.log(p.ID, entryLine{N: 1, Step: stepMoving, Path: it.Path, Kind: it.Kind, Trash: trash, Ino: it.Ino}); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(it.Path, trash); err != nil {
			t.Fatal(err)
		}
		if taken {
			b.write("tree/web/.next/BUILD_ID", "a new build")
		}
		b.open = []procs.Proc{{PID: 9, Command: "node", Cwd: filepath.Join(trash, "server")}}
		if res := b.apply(p); res.Kept != 1 || res.Finished != 0 {
			t.Fatalf("taken %v: %+v", taken, res)
		}
		if exists(trash) != taken || !exists(filepath.Join(it.Path, "BUILD_ID")) {
			t.Fatalf("taken %v: trash there %v", taken, exists(trash))
		}
		b.open, b.c.last = nil, nil
		if b.apply(p); exists(trash) {
			t.Fatalf("taken %v: the trash is left after the process ended", taken)
		}
	}
}

// TestHalfDeletedBuildIsNotPutBack: what is left of it would look like a build to the next job.
func TestHalfDeletedBuildIsNotPutBack(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.done()
	p := b.plan()
	it := p.Remove[0]
	trash := filepath.Join(filepath.Dir(it.Path), ".wk-trash-x")
	if err := os.MkdirAll(filepath.Join(b.led.cfg.Dir, "applied"), 0o755); err != nil {
		t.Fatal(err)
	}
	line := entryLine{N: 1, Step: stepErasing, Path: it.Path, Kind: it.Kind, Trash: trash, Ino: it.Ino}
	if err := errorsJoin(b.c.log(p.ID, line), os.Rename(it.Path, trash), os.Remove(filepath.Join(trash, "BUILD_ID"))); err != nil {
		t.Fatal(err)
	}
	b.open = []procs.Proc{{PID: 9, Command: "zsh", Cwd: b.path("tree")}}
	if res := b.apply(p); res.Finished != 1 || exists(it.Path) || exists(trash) {
		t.Fatalf("%+v; build there %v, trash there %v", res, exists(it.Path), exists(trash))
	}
}

func TestLooseFileKeepsNodeModules(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.write("tree/package.json", "{}")
	b.write("tree/node_modules/pkg/index.js", "x")
	b.write("tree/node_modules/.package-lock.json", "{}")
	b.done()
	kept := func() bool {
		for _, it := range b.plan().Kept {
			if it.Kind == KindNodeModules {
				return true
			}
		}
		return false
	}
	if kept() {
		t.Fatal("an ordinary node_modules stays")
	}
	b.write("tree/node_modules/dev.sqlite", "rows")
	if !kept() {
		t.Fatal("a database in node_modules may go")
	}
}

func TestLinkFromAnotherTreeOfTheRunCounts(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	if err := os.Symlink(b.path("tree/web/.next/server"), b.path("borrowed")); err != nil {
		t.Fatal(err)
	}
	b.done()
	p, err := b.c.Plan([]string{b.path("tree"), b.path("tree/web")})
	if err != nil || len(p.Roots) != 1 {
		t.Fatalf("%v, %v", p.Roots, err)
	}
	for _, it := range p.Remove {
		if it.Kind == KindNextBuild {
			t.Fatal("would remove a build that the tree beside it links to")
		}
	}
}

func TestCallersGitVariablesDoNotCount(t *testing.T) {
	b := newBench(t)
	b.write("tree/web/.next/cache/swc/fixture", "work")
	b.git("add", "-f", "web/.next/cache/swc/fixture")
	b.done()
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "none"))
	b.wantKept("git tracks files in it")
}

func TestRegisterRespectsAnotherOwner(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.own(false)
	if err := b.led.Register(b.root, "someone else", 0, false, nil); err == nil {
		t.Fatal("a second owner took an active run")
	}
	if err := b.led.Finish(b.root, "someone else", nil); err == nil {
		t.Fatal("a second owner closed the run")
	}
	if err := b.led.Register(b.root, "lane", 0, false, []string{"/etc"}); err == nil {
		t.Fatal("a keep path outside the run was taken")
	}
}

func TestApplyReadsClaimsAgainAfterTheMove(t *testing.T) {
	for _, what := range []string{"claim", "owner"} {
		b := newBench(t)
		entry := makeGoCache(t, b.path("gocache"), 1000, 9*time.Hour)
		b.done()
		p, err := b.c.Plan([]string{b.path("gocache")})
		if err != nil {
			t.Fatal(err)
		}
		b.during(1, func() {
			if what == "owner" {
				b.own(false, "gocache")
				return
			}
			r, _, err := b.led.Reserve(Job{Class: "heavy", NeedMB: 4000, Workspace: b.path("tree"), GoCache: b.path("gocache")})
			if err != nil || r == nil {
				t.Fatal(r, err)
			}
			t.Cleanup(func() { _ = r.Release() })
		})
		if res := b.apply(p); res.Removed != 0 || !exists(entry) {
			t.Errorf("%s: removed %d, cache entry there %v", what, res.Removed, exists(entry))
		}
	}
}

// during runs fn at the nth reading of the clock in the next apply: 1 comes when the size scan of
// the check has ended, 2 when the journal line before the rename is written.
func (b *bench) during(n int, fn func()) {
	now, calls := b.c.Now, 0
	b.c.Now = func() time.Time {
		if calls++; calls == n {
			fn()
		}
		return now()
	}
}

func TestApplyKeepsAFolderSwappedAfterTheCheck(t *testing.T) {
	b := newBench(t)
	b.build("tree/web/staged/.next")
	b.write("tree/web/staged/.next/server/app.js", "the new build")
	b.done()
	p, err := b.c.Plan([]string{b.path("tree/web/.next")})
	if err != nil {
		t.Fatal(err)
	}
	b.during(2, func() {
		swap := exec.Command("sh", "-c", "mv .next old && mv staged/.next .next")
		swap.Dir = b.path("tree/web")
		if err := swap.Run(); err != nil {
			t.Fatal(err)
		}
	})
	res := b.apply(p)
	if text, _ := os.ReadFile(b.path("tree/web/.next/server/app.js")); string(text) != "the new build" {
		t.Fatalf("removed %d: the new build is gone, the old one is there %v", res.Removed, exists(b.path("tree/web/old/BUILD_ID")))
	}
}

func TestInterruptedCleanupKeepsAFolderThatChanged(t *testing.T) {
	b := newBench(t)
	b.done()
	p, err := b.c.Plan([]string{b.path("tree/web/.next")})
	if err != nil {
		t.Fatal(err)
	}
	it := p.Remove[0]
	trash := filepath.Join(filepath.Dir(it.Path), ".wk-trash-test")
	if err := errorsJoin(os.MkdirAll(filepath.Join(b.led.cfg.Dir, "applied"), 0o755),
		b.c.log(p.ID, entryLine{N: 1, Step: stepMoving, Path: it.Path, Kind: it.Kind, Trash: trash, Ino: it.Ino, Files: it.Size.Files, Newest: it.Size.Newest}),
		os.Rename(it.Path, trash), os.WriteFile(filepath.Join(trash, "server", "new.js"), []byte("new"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if res := b.apply(p); res.Finished != 0 || !exists(filepath.Join(it.Path, "server", "new.js")) {
		t.Fatalf("finished %d, and the changed build is gone: %v", res.Finished, res.Lines)
	}
}

func TestUnreadableClaimKeepsTheGoCache(t *testing.T) {
	b := newBench(t)
	entry := makeGoCache(t, b.path("gocache"), 1000, 9*time.Hour)
	b.done()
	r, _, err := b.led.Reserve(Job{Class: "heavy", NeedMB: 4000, Workspace: b.path("tree"), GoCache: b.path("gocache")})
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	defer func() { _ = r.Release() }()
	if err := os.WriteFile(r.path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := b.c.Plan([]string{b.path("gocache")})
	if err != nil {
		t.Fatal(err)
	}
	if res := b.apply(p); res.Removed != 0 || !exists(entry) {
		_, _, live, _ := b.led.Status("", 1)
		t.Fatalf("removed %d, cache entry there %v, live claims %d: %q", res.Removed, exists(entry), len(live), live[0].Command)
	}
}
