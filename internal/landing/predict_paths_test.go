package landing

import (
	"slices"
	"testing"
)

func TestPredictNamesConflictPathsExactly(t *testing.T) {
	for _, name := range []string{`a "quoted" name.txt`, "tab\there.txt", "line\nbreak.txt", `back\slash.txt`, "café.txt"} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			tip := r.tipWith(t, name, "theirs\n")
			tree := r.treeWith(t, name, "mine\n")
			_, conflicts, err := Predict(r.Repo, r.c0, tip, tree)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(conflicts, []string{name}) {
				t.Fatalf("conflicts = %q, want %q", conflicts, name)
			}
		})
	}
}
