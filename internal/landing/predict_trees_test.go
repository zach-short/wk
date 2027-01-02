package landing

import (
	"os"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestPredictTakesATreeInEveryPlace(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			dir, temporary := t.TempDir(), t.TempDir()
			t.Setenv("TMPDIR", temporary)
			git := func(args ...string) string { t.Helper(); return testrepo.Git(t, dir, args...) }
			treeOf := func(names ...string) string {
				t.Helper()
				git("read-tree", "--empty")
				for _, name := range names {
					write(t, dir, name, name+"\n")
				}
				git(append([]string{"add", "--"}, names...)...)
				return git("write-tree")
			}
			git("init", "--quiet", "--object-format="+format)
			base, tip, theirs := treeOf("base"), treeOf("base", "ours"), treeOf("base", "theirs")
			want := treeOf("base", "ours", "theirs")
			predict := func(base, tip, theirs, want string) {
				t.Helper()
				logged(t, "Predict", func() {
					if got, conflicts, err := Predict(dir, base, tip, theirs); err != nil || got != want || len(conflicts) != 0 {
						t.Fatalf("Predict = %q, %q, %v; want %s", got, conflicts, err, want)
					}
				})
			}
			predict(base, tip, theirs, want)
			predict(base, base, base, base)

			if objects := git("cat-file", "--batch-all-objects", "--batch-check=%(objecttype)"); strings.Contains(objects, "commit") {
				t.Fatalf("a prediction put a commit in the repository:\n%s", objects)
			}
			if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
				t.Fatalf("left behind %v, %v", left, err)
			}
		})
	}
}
