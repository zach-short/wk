package landing_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/landing"
	"github.com/zach-short/wk/internal/testrepo"
)

func replaceDocsWithAFile(t *testing.T, f testrepo.Fixture) {
	t.Helper()
	f.Git(t, "rm", "-rq", "docs")
	f.Write(t, "docs", "now a file\n")
}

func add(path string) func(t *testing.T, f testrepo.Fixture) {
	return func(t *testing.T, f testrepo.Fixture) { f.Write(t, path, "landed\n") }
}

func TestBlockersNameOnlyUntrackedFiles(t *testing.T) {
	for name, test := range map[string]struct {
		present string
		next    func(t *testing.T, f testrepo.Fixture)
		want    []string
	}{
		"a rename that changes only the case": {next: func(t *testing.T, f testrepo.Fixture) {
			f.Git(t, "mv", "-f", "Page.txt", "page.txt")
		}},
		"a folder that becomes a file":                          {next: replaceDocsWithAFile},
		"a folder with an ignored file that becomes a file":     {present: "docs/local.env", want: []string{"docs/local.env"}, next: replaceDocsWithAFile},
		"a folder with a new file that becomes a file":          {present: "docs/new.txt", want: []string{"docs/new.txt"}, next: replaceDocsWithAFile},
		"an ignored file with a name that looks like a pattern": {present: "[a].env", want: []string{"[a].env"}, next: add("[a].env")},
		"an ignored file where a folder arrives":                {present: "local.env", want: []string{"local.env"}, next: add("local.env/a.txt")},
		"a new file where a folder arrives":                     {present: "out", want: []string{"out"}, next: add("out/deep/a.txt")},
		"a new file where a nested folder arrives":              {present: "docs/out", want: []string{"docs/out"}, next: add("docs/out/a.txt")},
		"a new file beside the files of a new folder":           {present: "out/b.txt", next: add("out/a.txt")},
		"a tracked file that becomes a folder": {next: func(t *testing.T, f testrepo.Fixture) {
			f.Git(t, "rm", "-q", "Page.txt")
			f.Write(t, "Page.txt/a.txt", "landed\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			f.Write(t, ".gitignore", "*.env\n")
			f.Write(t, "Page.txt", "x\n")
			f.Write(t, "docs/a.txt", "x\n")
			f.Commit(t, "start")
			f.Git(t, "checkout", "--quiet", "-b", "next")
			test.next(t, f)
			f.Git(t, "add", "--all", "--force")
			f.Git(t, "commit", "--quiet", "--no-verify", "-m", "next")
			to := strings.TrimSpace(f.Git(t, "rev-parse", "HEAD"))
			f.Git(t, "checkout", "--quiet", "--force", "main")
			if test.present != "" {
				f.Write(t, filepath.FromSlash(test.present), "only here\n")
			}
			blockers, err := landing.Blockers(f.Repo, "main", to)
			if err != nil || !slices.Equal(blockers, test.want) {
				t.Fatalf("blockers %q, %v; want %q", blockers, err, test.want)
			}
		})
	}
}

func TestBlockersNameAnUntrackedFileInAnotherCase(t *testing.T) {
	for name, test := range map[string]struct{ present, added string }{
		"an ignored file":                   {"Local.env", "local.env"},
		"a new file":                        {"Notes.txt", "notes.txt"},
		"an ignored file in a folder":       {"Conf/a.env", "conf/a.env"},
		"a new file where a folder arrives": {"Out", "out/a.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			f.Write(t, ".gitignore", "*.env\n")
			f.Commit(t, "start")
			f.Git(t, "checkout", "--quiet", "-b", "next")
			f.Write(t, test.added, "landed\n")
			f.Git(t, "add", "--all", "--force")
			f.Git(t, "commit", "--quiet", "--no-verify", "-m", "next")
			to := strings.TrimSpace(f.Git(t, "rev-parse", "HEAD"))
			f.Git(t, "checkout", "--quiet", "--force", "main")
			f.Write(t, test.present, "only here\n")
			var want []string
			if caseIsIgnored(t, f.Repo) {
				want = []string{test.present}
			}
			blockers, err := landing.Blockers(f.Repo, "main", to)
			if err != nil || !slices.Equal(blockers, want) {
				t.Fatalf("blockers %q, %v; want %q", blockers, err, want)
			}
		})
	}
}

func caseIsIgnored(t *testing.T, repo string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(repo, ".GITIGNORE"))
	return err == nil
}
