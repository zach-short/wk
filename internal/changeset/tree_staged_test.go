package changeset

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/testrepo"
)

type stagedWorktree struct {
	dir    string
	gitDir string
}

func newStagedWorktree(t *testing.T) stagedWorktree {
	t.Helper()
	f := testrepo.New(t)
	dir := filepath.Join(f.Root, "staged")
	f.Git(t, "worktree", "add", "--quiet", "-b", "staged", dir)
	return stagedWorktree{dir: dir, gitDir: testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir")}
}

func (w stagedWorktree) git(t *testing.T, args ...string) string {
	t.Helper()
	return testrepo.Git(t, w.dir, args...)
}

func (w stagedWorktree) put(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(w.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w stagedWorktree) forceStage(t *testing.T, rel, content string) {
	t.Helper()
	w.put(t, rel, content)
	w.git(t, "--literal-pathspecs", "add", "--force", "--sparse", "--", rel)
}

func (w stagedWorktree) remove(t *testing.T, rel string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(w.dir, rel)); err != nil {
		t.Fatal(err)
	}
}

func (w stagedWorktree) commit(t *testing.T) {
	t.Helper()
	w.git(t, "commit", "--quiet", "--no-verify", "-m", "base")
}

func (w stagedWorktree) indexBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(w.gitDir, "index"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (w stagedWorktree) gitDirNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(w.gitDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (w stagedWorktree) requireUntouched(t *testing.T, act func()) {
	t.Helper()
	index, names := w.indexBytes(t), w.gitDirNames(t)
	act()
	if !bytes.Equal(index, w.indexBytes(t)) {
		t.Error("Tree changed the workspace index")
	}
	if got := w.gitDirNames(t); !slices.Equal(got, names) {
		t.Errorf("git directory holds %q, want %q", got, names)
	}
}

func (w stagedWorktree) tree(t *testing.T) string {
	t.Helper()
	var tree string
	w.requireUntouched(t, func() {
		var err error
		if tree, err = Tree(w.dir); err != nil {
			t.Fatal(err)
		}
	})
	return tree
}

func (w stagedWorktree) entries(t *testing.T, tree string) map[string]string {
	t.Helper()
	held := map[string]string{}
	for _, record := range strings.Split(w.git(t, "ls-tree", "-r", "-z", tree), "\x00") {
		if meta, path, ok := strings.Cut(record, "\t"); ok {
			fields := strings.Fields(meta)
			held[path] = fields[0] + " " + fields[2]
		}
	}
	return held
}

func (w stagedWorktree) requireFile(t *testing.T, tree, rel, mode, content string) {
	t.Helper()
	got, ok := w.entries(t, tree)[rel]
	if !ok {
		t.Errorf("tree has no %q", rel)
		return
	}
	gotMode, blob, _ := strings.Cut(got, " ")
	if gotMode != mode {
		t.Errorf("%q has mode %s, want %s", rel, gotMode, mode)
	}
	if gotContent, err := gitx.Run(w.dir, "cat-file", "blob", blob); err != nil {
		t.Error(err)
	} else if gotContent != strings.TrimRight(content, "\n") {
		t.Errorf("%q holds %q, want %q", rel, gotContent, content)
	}
}

func (w stagedWorktree) requireAbsent(t *testing.T, tree, rel string) {
	t.Helper()
	if got, ok := w.entries(t, tree)[rel]; ok {
		t.Errorf("tree holds %q as %s", rel, got)
	}
}

func (w stagedWorktree) requireDirtyPaths(t *testing.T, tree string, want ...string) {
	t.Helper()
	dirty, err := gitx.DirtyPaths(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	var changed []string
	for _, p := range strings.Split(w.git(t, "diff-tree", "-r", "--name-only", "--no-renames", "-z", "HEAD", tree), "\x00") {
		if p != "" {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	if !slices.Equal(changed, dirty) {
		t.Errorf("tree changes %q, DirtyPaths lists %q", changed, dirty)
	}
	slices.Sort(want)
	if !slices.Equal(changed, want) {
		t.Errorf("tree changes %q, want %q", changed, want)
	}
}

func TestTreeHoldsAForceStagedIgnoredFile(t *testing.T) {
	w := newStagedWorktree(t)
	w.forceStage(t, ".env", "A=1\n")
	w.put(t, "web/.env", "ignored\n")
	tree := w.tree(t)
	w.requireFile(t, tree, ".env", "100644", "A=1\n")
	w.requireAbsent(t, tree, "web/.env")
	w.requireDirtyPaths(t, tree, ".env")
}

func TestTreeHoldsTheWorkingContentAndModeOfAStagedPath(t *testing.T) {
	w := newStagedWorktree(t)
	w.forceStage(t, ".env", "A=1\n")
	w.forceStage(t, "node_modules/tool", "old\n")
	w.git(t, "update-index", "--chmod=+x", "node_modules/tool")
	w.put(t, ".env", "A=2\n")
	w.put(t, "node_modules/tool", "new\n")
	if err := os.Chmod(filepath.Join(w.dir, ".env"), 0o755); err != nil {
		t.Fatal(err)
	}
	tree := w.tree(t)
	w.requireFile(t, tree, ".env", "100755", "A=2\n")
	w.requireFile(t, tree, "node_modules/tool", "100644", "new\n")
	w.requireDirtyPaths(t, tree, ".env", "node_modules/tool")
}

func TestTreeHoldsAStagedSymlink(t *testing.T) {
	w := newStagedWorktree(t)
	if err := os.Symlink("README.md", filepath.Join(w.dir, ".env")); err != nil {
		t.Fatal(err)
	}
	w.git(t, "add", "--force", ".env")
	tree := w.tree(t)
	w.requireFile(t, tree, ".env", "120000", "README.md")
	w.requireDirtyPaths(t, tree, ".env")
}

func TestTreeDropsAStagedPathThatLeftTheDisk(t *testing.T) {
	w := newStagedWorktree(t)
	w.forceStage(t, ".env", "A=1\n")
	w.forceStage(t, "web/.env", "A=1\n")
	w.forceStage(t, "node_modules/a/b", "b\n")
	w.forceStage(t, ".next/a/b", "b\n")
	w.remove(t, ".env")
	w.remove(t, "node_modules/a")
	w.put(t, "node_modules/a", "now a file\n")
	w.remove(t, ".next/a")
	if err := os.Symlink("../web", filepath.Join(w.dir, ".next/a")); err != nil {
		t.Fatal(err)
	}
	w.remove(t, "web/.env")
	w.put(t, "web/.env/inner", "now a directory\n")
	tree := w.tree(t)
	w.requireDirtyPaths(t, tree)
}

func TestTreeHoldsAStagedPathThatReplacesAFileOrDirectory(t *testing.T) {
	w := newStagedWorktree(t)
	w.remove(t, "README.md")
	w.forceStage(t, "README.md/.env", "A=1\n")
	w.remove(t, "packages")
	w.forceStage(t, "packages", "file\n")
	tree := w.tree(t)
	w.requireFile(t, tree, "README.md/.env", "100644", "A=1\n")
	w.requireFile(t, tree, "packages", "100644", "file\n")
	w.requireDirtyPaths(t, tree, "README.md", "README.md/.env", "packages", "packages/core/index.ts")
}

func TestTreeChangesExactlyTheDirtyPaths(t *testing.T) {
	w := newStagedWorktree(t)
	for _, rel := range []string{"edited", "staged", "staged-then-edited", "staged-then-undone", "deleted", "staged-deletion", "executable", "clean"} {
		w.put(t, rel, "base\n")
	}
	w.git(t, "add", "--all")
	w.commit(t)

	w.put(t, "edited", "edit\n")
	w.put(t, "staged", "edit\n")
	w.put(t, "staged-then-edited", "older\n")
	w.put(t, "staged-then-undone", "edit\n")
	w.git(t, "add", "staged", "staged-then-edited", "staged-then-undone")
	w.put(t, "staged-then-edited", "newer\n")
	w.put(t, "staged-then-undone", "base\n")
	w.remove(t, "deleted")
	w.git(t, "rm", "--quiet", "staged-deletion")
	if err := os.Chmod(filepath.Join(w.dir, "executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.put(t, "untracked/file", "new\n")
	w.put(t, "intent", "intent\n")
	w.put(t, "intent-empty", "")
	w.put(t, "node_modules/intent", "intent\n")
	w.put(t, "intent-gone", "gone\n")
	w.git(t, "add", "--force", "--intent-to-add", "intent", "intent-empty", "intent-gone", "node_modules/intent")
	w.remove(t, "intent-gone")
	w.forceStage(t, ".env", "A=1\n")
	w.put(t, "node_modules/ignored", "ignored\n")

	tree := w.tree(t)
	w.requireFile(t, tree, "staged-then-edited", "100644", "newer\n")
	w.requireFile(t, tree, "node_modules/intent", "100644", "intent\n")
	w.requireFile(t, tree, "intent-empty", "100644", "")
	w.requireDirtyPaths(t, tree, ".env", "deleted", "edited", "executable", "intent", "intent-empty",
		"node_modules/intent", "staged", "staged-deletion", "staged-then-edited", "untracked/file")
}

func TestTreeTakesNamesLiterally(t *testing.T) {
	names := []string{
		"with space", " lead and trail ", `"double" 'single'`, "new\nline", "last newline\n", "tab\there",
		"-A", "--force", "[a]*.txt", "*", "?", "!bang", "#hash", ":(top)x", ":!y", `back\slash`, "über-日本語-🙂",
	}
	w := newStagedWorktree(t)
	var want []string
	for _, name := range names {
		staged, untracked, edited, deleted := "node_modules/"+name, "untracked/"+name, "edited/"+name, "deleted/"+name
		w.forceStage(t, staged, "older\n")
		w.put(t, staged, "newer\n")
		w.forceStage(t, edited, "base\n")
		w.forceStage(t, deleted, "base\n")
		want = append(want, staged, untracked, edited, deleted, name)
	}
	w.git(t, "commit", "--quiet", "--no-verify", "-m", "base", "--", "edited", "deleted")
	for _, name := range names {
		w.put(t, "untracked/"+name, "new\n")
		w.put(t, "edited/"+name, "edit\n")
		w.remove(t, "deleted/"+name)
		w.forceStage(t, name, "root\n")
	}
	w.put(t, "node_modules/a1.txt", "a pattern would match this\n")
	tree := w.tree(t)
	w.requireAbsent(t, tree, "node_modules/a1.txt")
	for _, name := range names {
		w.requireFile(t, tree, "node_modules/"+name, "100644", "newer\n")
	}
	w.requireDirtyPaths(t, tree, want...)
}

func TestTreeFollowsAPathRemovedFromTheIndexAlone(t *testing.T) {
	w := newStagedWorktree(t)
	for _, rel := range []string{".env", "web/.env", "kept", "rewritten"} {
		w.forceStage(t, rel, "base\n")
	}
	w.commit(t)
	w.git(t, "rm", "--quiet", "--cached", ".env", "web/.env", "kept", "rewritten")
	w.put(t, "web/.env", "changed\n")
	w.put(t, "rewritten", "changed\n")
	tree := w.tree(t)
	w.requireAbsent(t, tree, ".env")
	w.requireAbsent(t, tree, "web/.env")
	w.requireAbsent(t, tree, "kept")
	w.requireFile(t, tree, "rewritten", "100644", "changed\n")
	w.requireDirtyPaths(t, tree, ".env", "web/.env", "kept", "rewritten")
}

func TestTreeLeavesOutEditsHiddenFromDirtyPaths(t *testing.T) {
	w := newStagedWorktree(t)
	w.git(t, "update-index", "--assume-unchanged", "README.md")
	w.git(t, "update-index", "--skip-worktree", "bun.lock")
	w.put(t, "README.md", "hidden\n")
	w.put(t, "bun.lock", "hidden\n")
	w.put(t, "web/page.ts", "edit\n")
	w.requireDirtyPaths(t, w.tree(t), "web/page.ts")
}

func TestTreeTakesTheWorkingContentOfUnmergedPaths(t *testing.T) {
	w := newStagedWorktree(t)
	w.git(t, "checkout", "--quiet", "-b", "theirs")
	w.put(t, "README.md", "theirs\n")
	w.forceStage(t, ".env", "theirs\n")
	w.git(t, "add", "README.md")
	w.commit(t)
	w.git(t, "checkout", "--quiet", "staged")
	w.put(t, "README.md", "ours\n")
	w.forceStage(t, ".env", "ours\n")
	w.git(t, "add", "README.md")
	w.commit(t)
	if _, err := gitx.Run(w.dir, "merge", "theirs"); err == nil {
		t.Fatal("the merge did not conflict")
	}
	blob := w.git(t, "rev-parse", "HEAD:README.md")
	unmerged := "100644 " + blob + " 2\tnode_modules/unmerged\n100644 " + blob + " 3\tnode_modules/unmerged\n"
	cmd := exec.Command("git", "-C", w.dir, "update-index", "--index-info")
	cmd.Stdin = strings.NewReader(unmerged)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	w.put(t, "README.md", "half resolved\n")
	w.put(t, "node_modules/unmerged", "both\n")
	tree := w.tree(t)
	w.requireFile(t, tree, "README.md", "100644", "half resolved\n")
	w.requireFile(t, tree, "node_modules/unmerged", "100644", "both\n")
	w.requireDirtyPaths(t, tree, ".env", "README.md", "node_modules/unmerged")
}

func TestTreeHoldsStagedPathsInASparseCheckout(t *testing.T) {
	for _, sparseIndex := range []string{"--no-sparse-index", "--sparse-index"} {
		t.Run(sparseIndex, func(t *testing.T) {
			w := newStagedWorktree(t)
			w.git(t, "sparse-checkout", "set", "--cone", sparseIndex, "web")
			head := w.entries(t, "HEAD")
			w.forceStage(t, "docs/incomplete/offdisk", "only in the index\n")
			w.git(t, "sparse-checkout", "reapply")
			if _, err := os.Lstat(filepath.Join(w.dir, "docs/incomplete/offdisk")); err == nil {
				t.Fatal("sparse checkout left the staged file on disk")
			}
			w.forceStage(t, "web/.env", "older\n")
			w.forceStage(t, "docs/.env", "older\n")
			w.forceStage(t, "docs/gone", "gone\n")
			w.put(t, "web/.env", "newer\n")
			w.put(t, "docs/.env", "newer\n")
			w.remove(t, "docs/gone")
			tree := w.tree(t)
			w.requireFile(t, tree, "web/.env", "100644", "newer\n")
			w.requireFile(t, tree, "docs/.env", "100644", "newer\n")
			w.requireFile(t, tree, "docs/incomplete/offdisk", "100644", "only in the index\n")
			w.requireAbsent(t, tree, "docs/gone")
			held := w.entries(t, tree)
			for rel, want := range head {
				if held[rel] != want {
					t.Errorf("%q is %q, want %q as in HEAD", rel, held[rel], want)
				}
			}
			if len(held) != len(head)+3 {
				t.Errorf("tree holds %d paths, want %d", len(held), len(head)+3)
			}
		})
	}
}

func TestTreeFromASubdirectoryHoldsTheWholeWorkspace(t *testing.T) {
	w := newStagedWorktree(t)
	w.forceStage(t, ".env", "A=1\n")
	want := w.tree(t)
	got, err := Tree(filepath.Join(w.dir, "web"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("tree from web is %s, want %s", got, want)
	}
	w.requireDirtyPaths(t, got, ".env")
}

func TestTreeLeavesNoSharedIndex(t *testing.T) {
	w := newStagedWorktree(t)
	w.git(t, "config", "core.splitIndex", "true")
	w.forceStage(t, ".env", "A=1\n")
	w.requireDirtyPaths(t, w.tree(t), ".env")
}

func TestTreeLeavesNothingBehindWhenAStagedPathFails(t *testing.T) {
	failures := map[string]func(*testing.T, stagedWorktree){
		"staged path cannot be read": func(t *testing.T, w stagedWorktree) {
			w.git(t, "config", "filter.broken.clean", "false")
			w.git(t, "config", "filter.broken.required", "true")
			w.put(t, "node_modules/.gitattributes", "secret filter=broken\n")
			w.put(t, "node_modules/secret", "newer\n")
		},
		"untracked repository has no commit": func(t *testing.T, w stagedWorktree) {
			w.git(t, "init", "--quiet", "nested")
		},
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			w := newStagedWorktree(t)
			w.forceStage(t, "node_modules/secret", "older\n")
			fail(t, w)
			w.requireUntouched(t, func() {
				if tree, err := Tree(w.dir); err == nil {
					t.Errorf("Tree returned %s and no error", tree)
				}
			})
		})
	}
}
