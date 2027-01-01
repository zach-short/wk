package wk

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/landing"
	"github.com/zach-short/wk/internal/testrepo"
)

const landRef = "refs/heads/wk/landing"

func removeIn(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func TestLandApplyKeepsAnIgnoredFile(t *testing.T) {
	t.Parallel()
	f, e, a, _ := landingFixture(t, io.Discard, "")
	f.Write(t, ".gitignore", "local.env\n")
	f.Commit(t, "ignore local.env")
	f.Write(t, "local.env", "only copy\n")
	testrepo.Git(t, a, "merge", "--quiet", "main")
	writeIn(t, a, ".gitignore", "\n")
	writeIn(t, a, "local.env", "landed\n")
	submit(t, e, a, "add local.env", "")
	loop(t, e)
	err := e.LandApply(gitOut(t, f.Repo, "rev-parse", landRef), io.Discard)
	if got := read(t, filepath.Join(f.Repo, "local.env")); got != "only copy\n" {
		t.Fatalf("local.env = %q after apply (%v)", got, err)
	}
}

func TestLandLoopRefusesAnUndoItWouldDrop(t *testing.T) {
	t.Parallel()
	_, e, a, _ := landingFixture(t, io.Discard, "")
	writeIn(t, a, "debug.ts", "debug\n")
	submit(t, e, a, "add debug", "")
	loop(t, e)
	removeIn(t, a, "debug.ts")
	id := submit(t, e, a, "remove debug", "")
	loop(t, e)
	r := record(t, e, id)
	if r.State != changeset.Refused || !slices.Contains(r.Paths, "debug.ts") {
		t.Fatalf("state %s, paths %v; want a refusal that names debug.ts", r.State, r.Paths)
	}
}

func TestLandLoopKeepsARevertAfterAnInterruptedRecord(t *testing.T) {
	t.Parallel()
	f, e, a, _ := landingFixture(t, io.Discard, "")
	writeIn(t, a, "web/page.ts", "export const page = 'a';\n")
	id := submit(t, e, a, "change the page", "")
	loop(t, e)
	r := record(t, e, id)
	commit := r.Commit
	r.State = changeset.Landing
	if err := e.queue().Append(r); err != nil {
		t.Fatal(err)
	}
	if err := e.LandApply(commit, io.Discard); err != nil {
		t.Logf("apply: %v", err)
	}
	f.Git(t, "revert", "--no-edit", "HEAD")
	loop(t, e)
	if got := gitOut(t, f.Repo, "show", landRef+":web/page.ts"); strings.Contains(got, "'a'") {
		t.Fatalf("the reverted change is back: %q", got)
	}
}

func TestPredictNamesAConflictWithoutAFile(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	for _, n := range []string{"d/f1", "d/f2", "d/f3", "d/f4"} {
		f.Write(t, n, strings.Repeat(n+" line\n", 10))
	}
	f.Commit(t, "base")
	base := gitOut(t, f.Repo, "rev-parse", "HEAD")
	f.Write(t, "d/new", "new\n")
	f.Commit(t, "add new")
	side := gitOut(t, f.Repo, "rev-parse", "HEAD^{tree}")
	f.Git(t, "reset", "--quiet", "--hard", base)
	for _, m := range [][2]string{{"d/f1", "x/f1"}, {"d/f2", "x/f2"}, {"d/f3", "y/f3"}, {"d/f4", "y/f4"}} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(f.Repo, m[1])), 0o755); err != nil {
			t.Fatal(err)
		}
		f.Git(t, "mv", m[0], m[1])
	}
	f.Commit(t, "split d")
	tip := gitOut(t, f.Repo, "rev-parse", "HEAD")
	_, conflicts, err := landing.Predict(f.Repo, base, tip, side)
	if err == nil && len(conflicts) == 0 {
		t.Fatal("git reports a conflict, and Predict reports a clean merge")
	}
}

func TestStatusNamesADivergedRemote(t *testing.T) {
	t.Parallel()
	f, e, a, _ := landingFixture(t, io.Discard, "push = true\n")
	f.Git(t, "push", "--quiet", "origin", "main")
	other := filepath.Join(f.Root, "other")
	testrepo.Git(t, f.Root, "clone", "--quiet", filepath.Join(f.Root, "origin.git"), other)
	testrepo.Git(t, other, "checkout", "--quiet", "main")
	writeIn(t, other, "other.txt", "o\n")
	testrepo.Git(t, other, "add", "other.txt")
	testrepo.Git(t, other, "-c", "user.name=o", "-c", "user.email=o@example.com", "commit", "--quiet", "-m", "other")
	testrepo.Git(t, other, "push", "--quiet", "origin", "main")
	writeIn(t, a, "web/page.ts", "export const page = 'a';\n")
	submit(t, e, a, "change the page", "")
	loop(t, e)
	if err := e.LandApply(gitOut(t, f.Repo, "rev-parse", landRef), io.Discard); err == nil {
		t.Fatal("want the push error")
	}
	f.Git(t, "fetch", "--quiet", "origin")
	if got := e.remoteBehind(gitOut(t, f.Repo, "rev-parse", "main")); got == "" {
		t.Fatal("the remote lacks the landed commit, and status is silent")
	}
}

func setGates(t *testing.T, e *Env, f testrepo.Fixture, runs ...string) *Env {
	t.Helper()
	cfg := filepath.Join(f.Home, "demo.toml")
	body := read(t, cfg)
	body = body[:strings.Index(body, "[[gates.run]]")] + strings.Join(runs, "\n")
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	log := e.Cfg.Gates.Env["WK_RUNS"]
	e = open(t, f, io.Discard)
	e.Cfg.Gates.Env["WK_RUNS"] = log
	return e
}

func TestLandLoopKeepsMainWhenABatchLandsInPart(t *testing.T) {
	t.Parallel()
	f, e, ws, _ := gateFixture(t, "2", "a", "b")
	e = setGates(t, e, f, "[[gates.run]]\nname = \"pair\"\nrun = [\"sh\", \"-c\", 'test ! -f web/a.ts || test -f web/b.ts']\n")
	writeIn(t, ws["a"], "web/a.ts", "a\n")
	writeIn(t, ws["b"], "web/b.ts", "b\n")
	submit(t, e, ws["a"], "add a", "")
	submit(t, e, ws["b"], "add b", "")
	before := gitOut(t, f.Repo, "rev-parse", "main")
	clock, started := e.clock, ""
	lock := filepath.Join(f.Repo, ".git", landRef+".lock")
	e.clock = func() time.Time {
		at, err := gitx.Commit(f.Repo, landRef)
		if err == nil {
			if started == "" {
				started = at
			} else if at != started {
				_ = os.WriteFile(lock, nil, 0o644)
			}
		}
		return clock()
	}
	err := e.LandLoop(io.Discard)
	_ = os.Remove(lock)
	t.Logf("loop: %v", err)
	after := gitOut(t, f.Repo, "rev-parse", "main")
	if after != before && !strings.Contains(gitOut(t, f.Repo, "ls-tree", "-r", "--name-only", after), "web/b.ts") {
		t.Fatal("main is at a tree that no gate checked and that fails the gate")
	}
}

func TestLandLoopRestoresTheTreeBeforeEachGate(t *testing.T) {
	t.Parallel()
	f, e, ws, _ := gateFixture(t, "1", "a")
	e = setGates(t, e, f,
		"[[gates.run]]\nname = \"write\"\ndir = \"web\"\nrun = [\"sh\", \"-c\", 'echo \"export const page = 1;\" > page.ts']\n",
		"[[gates.run]]\nname = \"types\"\ndir = \"web\"\nrun = [\"sh\", \"-c\", 'grep -q \"const page\" page.ts']\n")
	writeIn(t, ws["a"], "web/page.ts", "export const pg = 1;\n")
	id := submit(t, e, ws["a"], "rename the page", "")
	loop(t, e)
	if r := record(t, e, id); r.State == changeset.Landed {
		t.Fatal("landed content that fails the gate types")
	}
}
