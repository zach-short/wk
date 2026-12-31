package changeset

import (
	"strings"
	"testing"
)

func TestTreeHoldsWorkOutsideTheSparseCheckout(t *testing.T) {
	for _, cone := range [][]string{{"--no-cone", "/*", "!/web/"}, {"--cone", "docs"}, {"--cone", "--sparse-index", "docs"}} {
		t.Run(strings.Join(cone, " "), func(t *testing.T) {
			w := newStagedWorktree(t)
			w.git(t, append([]string{"sparse-checkout", "set"}, cone...)...)
			w.put(t, "web/page.ts", "my edit\n")
			w.put(t, "web/new.ts", "my file\n")
			tree, err := Tree(w.dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := w.git(t, "show", tree+":web/page.ts"); got != "my edit" {
				t.Errorf("web/page.ts in the tree = %q", got)
			}
			if got := w.git(t, "-c", "advice.sparseIndexExpanded=false", "diff-tree", "-r", "--name-only", "HEAD", tree); got != "web/new.ts\nweb/page.ts" {
				t.Errorf("changed paths = %q", got)
			}
		})
	}
}

func TestTreeInASparseCheckoutHoldsOrdinaryWork(t *testing.T) {
	w := newStagedWorktree(t)
	w.git(t, "sparse-checkout", "set", "--no-cone", "/*", "!/web/")
	w.put(t, "docs/new file.txt", "new\n")
	w.put(t, "nested/file.txt", "inside\n")
	w.git(t, "-C", "nested", "init", "-q")
	w.git(t, "-C", "nested", "add", "-A")
	w.git(t, "-C", "nested", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "nested")
	w.remove(t, "README.md")
	tree, err := Tree(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "D\tREADME.md\nA\tdocs/new file.txt\nA\tnested"
	if got := w.git(t, "diff-tree", "-r", "--name-status", "HEAD", tree); got != want {
		t.Errorf("changes = %q, want %q", got, want)
	}
}
