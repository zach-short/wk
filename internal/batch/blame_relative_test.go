package batch_test

import (
	"testing"

	"github.com/zach-short/wk/internal/batch"
)

func TestBlameRejectsPathsOutsideTheRepository(t *testing.T) {
	tests := []struct {
		name       string
		failed     []string
		diffs      map[string][]string
		wantID     string
		wantUnique bool
	}{
		{"absolute on both sides", []string{"/a.go"}, map[string][]string{"only": {"/a.go"}}, "", false},
		{"absolute directory over an absolute file", []string{"/dir/"}, map[string][]string{"only": {"/dir/x.go"}}, "", false},
		{"absolute after cleaning", []string{"//dir/../a.go"}, map[string][]string{"only": {"/./a.go"}}, "", false},
		{"parent on both sides", []string{"../a.go"}, map[string][]string{"only": {"../a.go"}}, "", false},
		{"parent after cleaning", []string{"dir/../../a.go"}, map[string][]string{"only": {"./../a.go"}}, "", false},
		{"bare parent on both sides", []string{".."}, map[string][]string{"only": {".."}}, "", false},
		{"bare parent after cleaning over a file under it", []string{"dir/../../"}, map[string][]string{"only": {"../a.go"}}, "", false},
		{"grandparent on both sides", []string{"../.."}, map[string][]string{"only": {"../../a.go"}}, "", false},

		{"absolute failed path only", []string{"/a.go"}, map[string][]string{"only": {"a.go"}}, "", false},
		{"absolute diff path only", []string{"a.go"}, map[string][]string{"only": {"/a.go"}}, "", false},
		{"parent failed path only", []string{"../a.go"}, map[string][]string{"only": {"a.go"}}, "", false},
		{"parent diff path only", []string{"a.go"}, map[string][]string{"only": {"../a.go"}}, "", false},

		{"invalid entries do not hide a valid match", []string{"/a.go", "../a.go", "..", "b.go"}, map[string][]string{
			"bad": {"/a.go", "../a.go", ".."}, "good": {"/z.go", "../z.go", "..", "b.go"},
		}, "good", true},
		{"invalid entries do not make a match ambiguous", []string{"b.go", "/a.go"}, map[string][]string{
			"bad": {"/a.go"}, "good": {"b.go"},
		}, "good", true},
		{"an inner .. that stays inside the repository", []string{"dir/../a.go"}, map[string][]string{
			"only": {"x/../a.go"},
		}, "only", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, unique := batch.Blame(tc.failed, tc.diffs)
			if id != tc.wantID || unique != tc.wantUnique {
				t.Errorf("Blame = %q, %v; want %q, %v", id, unique, tc.wantID, tc.wantUnique)
			}
		})
	}
}

func TestBlameKeepsRelativeMatches(t *testing.T) {
	tests := []struct {
		name       string
		failed     []string
		diffs      map[string][]string
		wantID     string
		wantUnique bool
	}{
		{"./dir/ matches a file under dir", []string{"./dir/"}, map[string][]string{
			"aaa": {"dir/x"}, "bbb": {"dirt/x"},
		}, "aaa", true},
		{"the root on both sides blames nobody", []string{".", "", "/", "./"}, map[string][]string{
			"only": {".", "", "/", "a.go"},
		}, "", false},
		{"two changesets touch the path", []string{"a.go"}, map[string][]string{
			"aaa": {"a.go"}, "bbb": {"a.go"},
		}, "", false},
		{"a file name beginning with two dots", []string{"..a.go"}, map[string][]string{"only": {"..a.go"}}, "only", true},
		{"a directory name beginning with two dots", []string{"./..dir/"}, map[string][]string{"only": {"..dir/x.go"}}, "only", true},
		{"a name of three dots", []string{"..."}, map[string][]string{"only": {".../x.go"}}, "only", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, unique := batch.Blame(tc.failed, tc.diffs)
			if id != tc.wantID || unique != tc.wantUnique {
				t.Errorf("Blame = %q, %v; want %q, %v", id, unique, tc.wantID, tc.wantUnique)
			}
		})
	}
}
