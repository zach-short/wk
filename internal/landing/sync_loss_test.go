package landing

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

const oddName = "node_modules/a b/\"q\" 'r'\n*é日.txt"

func (r repo) tipWith(t *testing.T, rel, content string) string {
	t.Helper()
	dir := r.worktree(t, "")
	if info, err := os.Lstat(filepath.Join(dir, rel)); err == nil && info.IsDir() {
		testrepo.Git(t, dir, "rm", "-r", "--quiet", "--", rel)
	}
	write(t, dir, rel, content)
	testrepo.Git(t, dir, "--literal-pathspecs", "add", "-f", "--", rel)
	return r.commitOn(t, testrepo.Git(t, dir, "write-tree"))
}

func (r repo) commitOn(t *testing.T, tree string) string {
	t.Helper()
	return r.Git(t, "commit-tree", tree, "-p", r.c0, "-m", "tip")
}

func forceStage(t *testing.T, ws, rel, content string) {
	t.Helper()
	write(t, ws, rel, content)
	testrepo.Git(t, ws, "--literal-pathspecs", "add", "-f", "--", rel)
}

func syncLogged(t *testing.T, ws, base, tip string) (conflicts []string, err error) {
	t.Helper()
	logged(t, "Sync-loss", func() { conflicts, err = Sync(ws, base, tip) })
	return conflicts, err
}

func syncClean(t *testing.T, ws, base, tip string) {
	t.Helper()
	conflicts, err := syncLogged(t, ws, base, tip)
	if err != nil || conflicts != nil {
		t.Fatalf("Sync = %v, %v", conflicts, err)
	}
	syncedTo(t, ws, tip)
}

func syncedTo(t *testing.T, ws, tip string) {
	t.Helper()
	if got := testrepo.Git(t, ws, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("HEAD = %s, want %s", got, tip)
	}
	if got := testrepo.Git(t, ws, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("staged: %s", got)
	}
	noLeftoverIndex(t, ws)
}

func wantContent(t *testing.T, ws, rel, want string) {
	t.Helper()
	if got := read(t, ws, rel); got != want {
		t.Fatalf("%q = %q, want %q", rel, got, want)
	}
}

type checkout struct {
	head, branch, index, readme string
}

func checkoutOf(t *testing.T, ws string) checkout {
	t.Helper()
	return checkout{
		index:  read(t, testrepo.Git(t, ws, "rev-parse", "--absolute-git-dir"), "index"),
		head:   testrepo.Git(t, ws, "rev-parse", "HEAD"),
		branch: testrepo.Git(t, ws, "symbolic-ref", "HEAD"),
		readme: read(t, ws, "README.md"),
	}
}

func syncRefused(t *testing.T, ws, base, tip string, names ...string) {
	t.Helper()
	before := checkoutOf(t, ws)
	conflicts, err := syncLogged(t, ws, base, tip)
	if err == nil || conflicts != nil {
		t.Fatalf("Sync = %v, %v, want a refusal", conflicts, err)
	}
	for _, name := range names {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("err = %v, want it to name %q", err, name)
		}
	}
	if after := checkoutOf(t, ws); after != before {
		t.Fatalf("the refusal changed the checkout:\n%q\nwas\n%q", after, before)
	}
	noLeftoverIndex(t, ws)
}

func TestSyncKeepsAForceStagedIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/staged")
	forceStage(t, ws, ".env", "SECRET=mine\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env", "SECRET=mine\n")
	wantContent(t, ws, "README.md", "first\n")
}

func TestSyncKeepsTheEditAfterTheForceStage(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/edited")
	forceStage(t, ws, ".env", "SECRET=staged\n")
	write(t, ws, ".env", "SECRET=edited\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env", "SECRET=edited\n")
}

func TestSyncKeepsAnIntentToAddIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/intent")
	write(t, ws, ".env", "SECRET=mine\n")
	testrepo.Git(t, ws, "add", "-f", "-N", ".env")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env", "SECRET=mine\n")
}

func TestSyncKeepsACommittedThenSoftResetIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/folded")
	forceStage(t, ws, ".env", "SECRET=mine\n")
	testrepo.Git(t, ws, "commit", "--quiet", "--no-verify", "-m", "own")
	testrepo.Git(t, ws, "reset", "--quiet", "--soft", r.c0)
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env", "SECRET=mine\n")
}

func TestSyncKeepsAForceStagedFileWithAnOddName(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/odd")
	forceStage(t, ws, oddName, "mine\n")
	write(t, ws, "node_modules/a b/other", "other\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, oddName, "mine\n")
	wantContent(t, ws, "node_modules/a b/other", "other\n")
}

func TestSyncMarksAForceStagedConflict(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, ".env", "SECRET=tip\n")
	ws := r.worktree(t, "wk/conflict")
	forceStage(t, ws, ".env", "SECRET=mine\n")
	conflicts, err := syncLogged(t, ws, r.c0, tip)
	if err != nil || !slices.Equal(conflicts, []string{".env"}) {
		t.Fatalf("Sync = %v, %v", conflicts, err)
	}
	syncedTo(t, ws, tip)
	got := read(t, ws, ".env")
	for _, want := range []string{"<<<<<<<", "SECRET=mine\n", "SECRET=tip\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf(".env lacks %q:\n%s", want, got)
		}
	}
}

func TestSyncKeepsWhatReplacedAStagedFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/replaced")
	forceStage(t, ws, ".env", "SECRET=staged\n")
	if err := os.Remove(filepath.Join(ws, ".env")); err != nil {
		t.Fatal(err)
	}
	write(t, ws, ".env/local", "SECRET=mine\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env/local", "SECRET=mine\n")
}

func TestSyncRefusesAStagedFileGitCannotAddAgain(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "README.md", "first\n")
	ws := r.worktree(t, "wk/nested")
	forceStage(t, ws, "node_modules/nested/own.js", "mine\n")
	testrepo.Git(t, filepath.Join(ws, "node_modules/nested"), "init", "--quiet")
	syncRefused(t, ws, r.c0, tip, "node_modules/nested/own.js")
	wantContent(t, ws, "node_modules/nested/own.js", "mine\n")
}

func TestSyncRefusesToOverwriteAnIgnoredFile(t *testing.T) {
	for name, rel := range map[string]string{"plain": ".env", "nested": "node_modules/pkg/a b.js"} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			tip := r.tipWith(t, rel, "tip\n")
			ws := r.worktree(t, "wk/overwrite")
			write(t, ws, rel, "mine\n")
			write(t, ws, "notes.txt", "todo\n")
			testrepo.Git(t, ws, "add", "notes.txt")
			syncRefused(t, ws, r.c0, tip, rel)
			wantContent(t, ws, rel, "mine\n")
			wantContent(t, ws, "notes.txt", "todo\n")
		})
	}
}

func TestSyncRefusalQuotesControlCharacters(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, oddName, "tip\n")
	ws := r.worktree(t, "wk/quoted")
	write(t, ws, oddName, "mine\n")
	syncRefused(t, ws, r.c0, tip, `node_modules/a b/\"q\" 'r'\n*é日.txt`)
	wantContent(t, ws, oddName, "mine\n")
}

func TestSyncRefusesAFileOverADirectoryOfIgnoredFiles(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "node_modules", "a file\n")
	ws := r.worktree(t, "wk/directory")
	files := []string{"node_modules/react/index.js", "node_modules/.installed-from"}
	for _, rel := range files {
		write(t, ws, rel, "mine\n")
	}
	syncRefused(t, ws, r.c0, tip, files...)
	for _, rel := range files {
		wantContent(t, ws, rel, "mine\n")
	}
}

func TestSyncRefusesAFileOverATrackedDirectoryHoldingAnIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "web", "a file\n")
	ws := r.worktree(t, "wk/mixed")
	write(t, ws, "web/.env", "SECRET=mine\n")
	syncRefused(t, ws, r.c0, tip, "web/.env")
	wantContent(t, ws, "web/.env", "SECRET=mine\n")
	wantContent(t, ws, "web/page.ts", "export const page = 1;\n")
}

func TestSyncRefusesADirectoryOverAnIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, ".env/shared/settings", "tip\n")
	ws := r.worktree(t, "wk/file")
	write(t, ws, ".env", "SECRET=mine\n")
	syncRefused(t, ws, r.c0, tip, ".env")
	wantContent(t, ws, ".env", "SECRET=mine\n")
}

func TestSyncRefusesADirectoryOverAnIgnoredSymlink(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, ".env/settings", "tip\n")
	ws := r.worktree(t, "wk/link")
	target := t.TempDir()
	write(t, target, "settings", "mine\n")
	link := filepath.Join(ws, ".env")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	syncRefused(t, ws, r.c0, tip, ".env")
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf(".env links to %q, %v, want %q", got, err, target)
	}
	wantContent(t, target, "settings", "mine\n")
}

func TestSyncAcceptsAnIdenticalIgnoredFile(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, ".env", "SECRET=same\n")
	ws := r.worktree(t, "wk/same")
	write(t, ws, ".env", "SECRET=same\n")
	syncClean(t, ws, r.c0, tip)
	wantContent(t, ws, ".env", "SECRET=same\n")
	if got := testrepo.Git(t, ws, "status", "--porcelain"); got != "" {
		t.Fatalf("status:\n%s", got)
	}
}

func TestSyncAcceptsAnIdenticalIgnoredSymlink(t *testing.T) {
	r := newRepo(t)
	source := r.worktree(t, "")
	ws := r.worktree(t, "wk/same-link")
	for _, dir := range []string{source, ws} {
		if err := os.Symlink("README.md", filepath.Join(dir, ".env")); err != nil {
			t.Fatal(err)
		}
	}
	testrepo.Git(t, source, "add", "-f", ".env")
	tip := r.commitOn(t, testrepo.Git(t, source, "write-tree"))
	syncClean(t, ws, r.c0, tip)
	if got, err := os.Readlink(filepath.Join(ws, ".env")); err != nil || got != "README.md" {
		t.Fatalf(".env links to %q, %v", got, err)
	}
}

func TestSyncRefusesAnIdenticalFileOfAnotherMode(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, ".env", "SECRET=same\n")
	ws := r.worktree(t, "wk/mode")
	write(t, ws, ".env", "SECRET=same\n")
	local := filepath.Join(ws, ".env")
	if err := os.Chmod(local, 0o755); err != nil {
		t.Fatal(err)
	}
	syncRefused(t, ws, r.c0, tip, ".env")
	if info, err := os.Lstat(local); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf(".env = %v, %v, want mode 0755 kept", info, err)
	}
}

func TestSyncLeavesAnUnrelatedIgnoredDirectory(t *testing.T) {
	r := newRepo(t)
	tip := r.tipWith(t, "node_modules/tool.js", "tip\n")
	ws := r.worktree(t, "wk/modules")
	write(t, ws, "node_modules/react/index.js", "react\n")
	sealed := filepath.Join(ws, "node_modules", "react")
	if err := os.Chmod(sealed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })
	syncClean(t, ws, r.c0, tip)
	if err := os.Chmod(sealed, 0o755); err != nil {
		t.Fatal(err)
	}
	wantContent(t, ws, "node_modules/react/index.js", "react\n")
	wantContent(t, ws, "node_modules/tool.js", "tip\n")
}

func TestSyncLossStaysInTheGitConfinement(t *testing.T) {
	TestShimLog(t)
}
