package gitx

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zach-short/wk/internal/testrepo"
)

func init() { testrepo.Isolate() }

var flagSets = map[string][]string{
	"assume-unchanged": {"--assume-unchanged"},
	"skip-worktree":    {"--skip-worktree"},
	"both flags":       {"--assume-unchanged", "--skip-worktree"},
}

func setFlags(t *testing.T, dir string, flags []string, paths ...string) {
	t.Helper()
	for _, flag := range flags {
		gitWithInput(t, dir, strings.Join(paths, "\x00")+"\x00", "update-index", flag, "-z", "--stdin")
	}
}

func gitWithInput(t *testing.T, dir, input string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantHidden(t *testing.T, dir string, want ...string) {
	t.Helper()
	got, err := new(Reader).HiddenEdits(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("HiddenEdits = %q, want %q", got, want)
	}
}

func removeAll(t *testing.T, dir string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		must(t, os.RemoveAll(filepath.Join(dir, rel)))
	}
}

func symlink(t *testing.T, dir, target, rel string) {
	t.Helper()
	removeAll(t, dir, rel)
	must(t, os.Symlink(target, filepath.Join(dir, rel)))
}

// editFixture commits one file of each kind and returns a linked worktree of it.
func editFixture(t *testing.T) string {
	t.Helper()
	f := testrepo.New(t)
	f.Write(t, ".gitattributes", "*.txt text\n*.up filter=up\n")
	f.Write(t, "f", "one\n")
	f.Write(t, "t.txt", "one\ntwo\n")
	f.Write(t, "c.up", "ABC\n")
	f.Write(t, "d/in", "inside\n")
	symlink(t, f.Repo, "f", "link")
	put(t, f.Repo, "x.sh", "#!/bin/sh\n", 0o755)
	f.Git(t, "config", "filter.up.clean", "tr a-z A-Z")
	f.Commit(t, "one file of each kind")
	wt := filepath.Join(f.Root, "wt")
	f.Git(t, "worktree", "add", "--quiet", "--detach", wt)
	return wt
}

func TestHiddenEditsComparesAsGitDoes(t *testing.T) {
	all := []string{"f", "t.txt", "c.up", "d/in", "link", "x.sh"}
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, dir string)
		want []string
	}{
		{"nothing", func(*testing.T, string) {}, nil},
		{"content", func(t *testing.T, dir string) { put(t, dir, "f", "another\n", 0o644) }, []string{"f"}},
		{"content of the same size at the same time", func(t *testing.T, dir string) {
			info, err := os.Stat(filepath.Join(dir, "f"))
			must(t, err)
			put(t, dir, "f", "two\n", 0o644)
			must(t, os.Chtimes(filepath.Join(dir, "f"), info.ModTime(), info.ModTime()))
		}, []string{"f"}},
		{"truncated, at time zero", func(t *testing.T, dir string) {
			put(t, dir, "f", "", 0o644)
			must(t, os.Chtimes(filepath.Join(dir, "f"), time.Unix(0, 0), time.Unix(0, 0)))
		}, []string{"f"}},
		{"a new time only", func(t *testing.T, dir string) {
			must(t, os.Chtimes(filepath.Join(dir, "f"), time.Unix(9, 0), time.Unix(9, 0)))
		}, nil},
		{"line endings only", func(t *testing.T, dir string) { put(t, dir, "t.txt", "one\r\ntwo\r\n", 0o644) }, nil},
		{"line endings of a file without the text attribute", func(t *testing.T, dir string) { put(t, dir, "f", "one\r\n", 0o644) }, []string{"f"}},
		{"what the clean filter undoes", func(t *testing.T, dir string) { put(t, dir, "c.up", "abc\n", 0o644) }, nil},
		{"what the clean filter keeps", func(t *testing.T, dir string) { put(t, dir, "c.up", "abd\n", 0o644) }, []string{"c.up"}},
		{"executable bit on", func(t *testing.T, dir string) { put(t, dir, "f", "one\n", 0o755) }, []string{"f"}},
		{"executable bit off", func(t *testing.T, dir string) { put(t, dir, "x.sh", "#!/bin/sh\n", 0o644) }, []string{"x.sh"}},
		{"executable bit without core.fileMode", func(t *testing.T, dir string) {
			testrepo.Git(t, dir, "config", "core.fileMode", "false")
			put(t, dir, "f", "one\n", 0o755)
		}, nil},
		{"link in the place of a file", func(t *testing.T, dir string) { symlink(t, dir, "t.txt", "f") }, []string{"f"}},
		{"file in the place of a link", func(t *testing.T, dir string) {
			removeAll(t, dir, "link")
			put(t, dir, "link", "f", 0o644)
		}, []string{"link"}},
		{"another link target", func(t *testing.T, dir string) { symlink(t, dir, "nowhere", "link") }, []string{"link"}},
		{"folder in the place of a file", func(t *testing.T, dir string) {
			removeAll(t, dir, "f")
			put(t, dir, "f/work", "new\n", 0o644)
		}, []string{"f"}},
		{"empty folder in the place of a file", func(t *testing.T, dir string) {
			removeAll(t, dir, "f")
			must(t, os.Mkdir(filepath.Join(dir, "f"), 0o755))
		}, []string{"f"}},
		{"repository in the place of a file", func(t *testing.T, dir string) {
			removeAll(t, dir, "f")
			put(t, dir, "f/work", "new\n", 0o644)
			commitAll(t, filepath.Join(dir, "f"))
		}, []string{"f"}},
		{"named pipe in the place of a file", func(t *testing.T, dir string) {
			removeAll(t, dir, "f")
			must(t, syscall.Mkfifo(filepath.Join(dir, "f"), 0o644))
		}, []string{"f"}},
		{"missing files", func(t *testing.T, dir string) { removeAll(t, dir, "f", "d", "link") }, nil},
		{"file in the place of a parent folder", func(t *testing.T, dir string) {
			removeAll(t, dir, "d")
			put(t, dir, "d", "new\n", 0o644)
		}, nil},
		{"several edits", func(t *testing.T, dir string) {
			put(t, dir, "x.sh", "x\n", 0o755)
			put(t, dir, "d/in", "x\n", 0o644)
			put(t, dir, "f", "x\n", 0o644)
		}, []string{"d/in", "f", "x.sh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for name, flags := range flagSets {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					dir := editFixture(t)
					setFlags(t, dir, flags, all...)
					tc.edit(t, dir)
					wantHidden(t, dir, tc.want...)
				})
			}
		})
	}
}

func commitAll(t *testing.T, dir string) {
	t.Helper()
	testrepo.Git(t, dir, "init", "--quiet")
	testrepo.Git(t, dir, "add", "--all")
	testrepo.Git(t, dir, "commit", "--quiet", "-m", "all")
}

func TestHiddenEditsFindsWhatDirtyPathsMisses(t *testing.T) {
	dir := editFixture(t)
	setFlags(t, dir, []string{"--assume-unchanged"}, "f")
	put(t, dir, "f", "work\n", 0o644)
	put(t, dir, "x.sh", "work\n", 0o755)
	dirty, err := DirtyPaths(dir)
	if err != nil || !slices.Equal(dirty, []string{"x.sh"}) {
		t.Fatalf("DirtyPaths = %q, %v", dirty, err)
	}
	hidden, err := HiddenEdits(dir)
	if err != nil || !slices.Equal(hidden, []string{"f"}) {
		t.Fatalf("HiddenEdits = %q, %v", hidden, err)
	}
}

func TestHiddenEditsLeavesALinkInThePlaceOfAFolderToDirtyPaths(t *testing.T) {
	dir := editFixture(t)
	elsewhere := t.TempDir()
	put(t, elsewhere, "in", "other\n", 0o644)
	setFlags(t, dir, flagSets["both flags"], "d/in")
	symlink(t, dir, elsewhere, "d")
	wantHidden(t, dir)
	dirty, err := DirtyPaths(dir)
	if err != nil || !slices.Contains(dirty, "d") {
		t.Fatalf("DirtyPaths = %q, %v; want the link d in it", dirty, err)
	}
}

func TestHiddenEditsReadsAttributesASparseCheckoutLeftOut(t *testing.T) {
	dir := editFixture(t)
	setFlags(t, dir, []string{"--skip-worktree"}, ".gitattributes", "c.up", "t.txt")
	removeAll(t, dir, ".gitattributes")
	put(t, dir, "c.up", "abc\n", 0o644)
	put(t, dir, "t.txt", "one\r\ntwo\r\n", 0o644)
	wantHidden(t, dir)
	put(t, dir, "c.up", "abd\n", 0o644)
	wantHidden(t, dir, "c.up")
}

// macOS refuses a file name that is not valid UTF-8. Linux takes it.
func namesTheDiskTakes(t *testing.T, names ...string) []string {
	t.Helper()
	probe := t.TempDir()
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		if utf8.ValidString(name) {
			return false
		}
		err := os.WriteFile(filepath.Join(probe, name), nil, 0o644)
		if err != nil && !errors.Is(err, syscall.EILSEQ) {
			t.Fatal(err)
		}
		return err != nil
	})
}

func TestHiddenEditsReadsOddPaths(t *testing.T) {
	odd := namesTheDiskTakes(t,
		"-dash", "--stdin", "a b", " lead", "trail ", "new\nline", "end\n", "tab\there", `"quoted"`, "it's",
		`back\slash`, "glob*[a]?", ":(top)x", "bytes\xff\xfe", "ünï", "d d/\n/-x",
	)
	f := testrepo.New(t)
	for _, p := range odd {
		put(t, f.Repo, p, "one\n", 0o644)
	}
	f.Commit(t, "odd paths")
	for name, flags := range flagSets {
		setFlags(t, f.Repo, flags, odd...)
		for _, p := range odd {
			put(t, f.Repo, p, name, 0o644)
		}
		want := slices.Clone(odd)
		slices.Sort(want)
		wantHidden(t, f.Repo, want...)
	}
}

func TestHiddenEditsInASplitIndex(t *testing.T) {
	dir := editFixture(t)
	testrepo.Git(t, dir, "update-index", "--split-index")
	setFlags(t, dir, []string{"--assume-unchanged"}, "f")
	setFlags(t, dir, []string{"--skip-worktree"}, "x.sh", "t.txt")
	put(t, dir, "f", "work\n", 0o644)
	put(t, dir, "x.sh", "work\n", 0o755)
	if shared, _ := filepath.Glob(filepath.Join(testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "sharedindex.*")); len(shared) != 1 {
		t.Fatalf("the probe needs a split index: %q", shared)
	}
	testrepo.Git(t, dir, "config", "core.splitIndex", "true")
	before := snapshot(t, dir)
	wantHidden(t, dir, "f", "x.sh")
	sameSnapshot(t, before, snapshot(t, dir))
}

func TestHiddenEditsInASparseCheckout(t *testing.T) {
	for _, expected := range []string{"true", "false"} {
		for _, index := range []string{"--sparse-index", "--no-sparse-index"} {
			t.Run("expectFilesOutsideOfPatterns="+expected+" "+index, func(t *testing.T) {
				t.Parallel()
				f := testrepo.New(t)
				dir := filepath.Join(f.Root, "wt")
				f.Write(t, "packages/core/extra/deep.ts", "deep\n")
				f.Commit(t, "deep")
				f.Git(t, "worktree", "add", "--quiet", "--detach", dir)
				testrepo.Git(t, dir, "config", "sparse.expectFilesOutsideOfPatterns", expected)
				testrepo.Git(t, dir, "sparse-checkout", "set", "--cone", index, "web")
				collapsed := strings.Contains(testrepo.Git(t, dir, "ls-files", "--sparse", "--stage"), "040000")
				if collapsed != (index == "--sparse-index") {
					t.Fatalf("a sparse index: %v", collapsed)
				}
				put(t, dir, "web/page.ts", "staged\n", 0o644)
				testrepo.Git(t, dir, "add", "web/page.ts")
				put(t, dir, "web/empty", "", 0o644)
				testrepo.Git(t, dir, "add", "--intent-to-add", "web/empty")
				setFlags(t, dir, []string{"--assume-unchanged"}, "web/empty")
				before := snapshot(t, dir)
				wantHidden(t, dir, "web/empty")
				sameSnapshot(t, before, snapshot(t, dir))

				indexFile := filepath.Join(testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "index")
				put(t, dir, "packages/core/index.ts", "export const core = 1;\n", 0o644)
				wantHidden(t, dir, "web/empty")
				put(t, dir, "packages/core/extra/deep.ts", "work\n", 0o644)
				wantHidden(t, dir, "packages/core/extra/deep.ts", "web/empty")
				if after := snapshot(t, dir)[indexFile]; after != before[indexFile] {
					t.Error("the index changed")
				}
			})
		}
	}
}

func TestHiddenEditsBesideAnUnmergedPath(t *testing.T) {
	dir := editFixture(t)
	base := testrepo.Git(t, dir, "rev-parse", "HEAD")
	put(t, dir, "f", "ours\n", 0o644)
	testrepo.Git(t, dir, "commit", "--quiet", "-am", "ours")
	ours := testrepo.Git(t, dir, "rev-parse", "HEAD")
	testrepo.Git(t, dir, "checkout", "--quiet", "--detach", base)
	put(t, dir, "f", "theirs\n", 0o644)
	testrepo.Git(t, dir, "commit", "--quiet", "-am", "theirs")
	if err := exec.Command("git", "-C", dir, "merge", ours).Run(); err == nil {
		t.Fatal("the probe needs a conflict")
	}
	setFlags(t, dir, []string{"--assume-unchanged"}, "x.sh")
	put(t, dir, "x.sh", "work\n", 0o755)
	wantHidden(t, dir, "x.sh")
}

func TestHiddenEditsBesideUnmergedAttributes(t *testing.T) {
	dir := editFixture(t)
	blob := testrepo.Git(t, dir, "rev-parse", "HEAD:.gitattributes")
	gitWithInput(t, dir, fmt.Sprintf("0 %040d\t.gitattributes\n100644 %s 2\t.gitattributes\n100644 %s 3\t.gitattributes\n", 0, blob, blob), "update-index", "--index-info")
	setFlags(t, dir, []string{"--skip-worktree"}, "c.up")
	put(t, dir, "c.up", "abc\n", 0o644)
	wantHidden(t, dir)
	put(t, dir, "c.up", "abd\n", 0o644)
	wantHidden(t, dir, "c.up")
}

// git itself refuses to flag an unmerged path; an index another program wrote can have one.
func TestHiddenEditsReadsAFlaggedUnmergedEntryOnce(t *testing.T) {
	dir := editFixture(t)
	blob := testrepo.Git(t, dir, "rev-parse", "HEAD:f")
	bin := t.TempDir()
	realGit := lookGit(t)
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' ls-files '*) printf 'm 100644 %s 1\\tf\\0m 100644 %s 2\\tf\\0';; *) exec %s \"$@\";; esac\n", blob, blob, realGit)
	put(t, bin, "git", script, 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	wantHidden(t, dir, "f")
}

func TestHiddenEditsBeforeTheFirstCommitAndIntentToAdd(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		for name, flags := range flagSets {
			t.Run(format+" "+name, func(t *testing.T) {
				dir := t.TempDir()
				testrepo.Git(t, dir, "init", "--quiet", "--object-format="+format)
				wantHidden(t, dir)
				for _, p := range []string{"added", "changed", "empty", "ita", "ita-empty", "ita-gone"} {
					content := "one\n"
					if strings.Contains(p, "empty") {
						content = ""
					}
					put(t, dir, p, content, 0o644)
				}
				testrepo.Git(t, dir, "add", "added", "changed", "empty")
				testrepo.Git(t, dir, "add", "--intent-to-add", "ita", "ita-empty", "ita-gone")
				setFlags(t, dir, flags, "added", "changed", "empty", "ita", "ita-empty", "ita-gone")
				put(t, dir, "changed", "two\n", 0o644)
				removeAll(t, dir, "ita-gone")
				wantHidden(t, dir, "changed", "ita", "ita-empty")
			})
		}
	}
}

func TestHiddenEditsWhenAnIntentToAddPathIsInHead(t *testing.T) {
	dir := editFixture(t)
	put(t, dir, "was-empty", "", 0o644)
	put(t, dir, "was-full", "one\n", 0o644)
	put(t, dir, "still-empty", "", 0o644)
	testrepo.Git(t, dir, "add", "--all")
	testrepo.Git(t, dir, "commit", "--quiet", "-m", "two files")
	put(t, dir, "was-full", "", 0o644)
	testrepo.Git(t, dir, "rm", "--quiet", "--cached", "was-empty", "was-full")
	testrepo.Git(t, dir, "add", "--intent-to-add", "was-empty", "was-full")
	setFlags(t, dir, flagSets["both flags"], "was-empty", "was-full", "still-empty")
	wantHidden(t, dir, "was-empty", "was-full")
}

func TestHiddenEditsInAFlaggedSubmodule(t *testing.T) {
	f := testrepo.New(t)
	sub := filepath.Join(f.Repo, "sub")
	put(t, sub, "inner", "one\n", 0o644)
	commitAll(t, sub)
	f.Commit(t, "a submodule")
	f.Git(t, "config", "diff.ignoreSubmodules", "all")
	f.Git(t, "config", "status.showUntrackedFiles", "no")
	testrepo.Git(t, sub, "config", "status.showUntrackedFiles", "normal")
	setFlags(t, f.Repo, flagSets["both flags"], "sub")
	wantHidden(t, f.Repo)

	put(t, sub, "inner", "work\n", 0o644)
	wantHidden(t, f.Repo, "sub")
	testrepo.Git(t, sub, "checkout", "--quiet", "inner")
	wantHidden(t, f.Repo)

	put(t, sub, "untracked", "work\n", 0o644)
	wantHidden(t, f.Repo, "sub")
	testrepo.Git(t, sub, "add", "untracked")
	testrepo.Git(t, sub, "commit", "--quiet", "-m", "a commit the index does not record")
	wantHidden(t, f.Repo, "sub")

	must(t, os.Rename(filepath.Join(sub, ".git"), filepath.Join(f.Root, "moved")))
	wantHidden(t, f.Repo, "sub")
	put(t, sub, ".git", "gitdir: /nowhere\n", 0o644)
	if got, err := HiddenEdits(f.Repo); err == nil {
		t.Fatalf("a submodule git cannot open: HiddenEdits = %q, want an error", got)
	}
	removeAll(t, f.Repo, "sub")
	wantHidden(t, f.Repo)
	must(t, os.Mkdir(sub, 0o755))
	wantHidden(t, f.Repo)
	removeAll(t, f.Repo, "sub")
	put(t, f.Repo, "sub", "a file\n", 0o644)
	wantHidden(t, f.Repo, "sub")
}

func TestHiddenEditsResistsSettingsThatWriteOrHide(t *testing.T) {
	dir := editFixture(t)
	ran := filepath.Join(t.TempDir(), "ran")
	hooks := t.TempDir()
	put(t, hooks, "post-index-change", "#!/bin/sh\n: >"+ran+"\n", 0o755)
	put(t, hooks, "monitor", "#!/bin/sh\n: >"+ran+"\n", 0o755)
	setFlags(t, dir, flagSets["both flags"], "f", "x.sh")
	put(t, dir, "f", "work\n", 0o644)
	for key, value := range map[string]string{
		"core.hooksPath":      hooks,
		"core.fsmonitor":      filepath.Join(hooks, "monitor"),
		"core.ignoreStat":     "true",
		"core.splitIndex":     "true",
		"index.sparse":        "true",
		"diff.external":       "false",
		"diff.renames":        "copies",
		"core.checkStat":      "minimal",
		"core.trustctime":     "false",
		"core.safecrlf":       "true",
		"core.quotePath":      "true",
		"submodule.recurse":   "true",
		"core.preloadIndex":   "true",
		"core.untrackedCache": "true",
	} {
		testrepo.Git(t, dir, "config", key, value)
	}
	removeAll(t, filepath.Dir(ran), "ran")
	before := snapshot(t, dir)
	wantHidden(t, dir, "f")
	sameSnapshot(t, before, snapshot(t, dir))
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a hook ran")
	}
}

type fileState struct {
	mode    fs.FileMode
	modTime time.Time
	content string
}

// snapshot reads the worktree at dir and the whole repository it belongs to. Every git command
// that reads a split index, `git diff HEAD` too, sets the time of the shared index file, so that
// time is left out.
func snapshot(t *testing.T, dir string) map[string]fileState {
	t.Helper()
	states := map[string]fileState{}
	for _, top := range []string{dir, testrepo.Git(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")} {
		must(t, filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			state := fileState{mode: info.Mode(), modTime: info.ModTime()}
			if strings.HasPrefix(d.Name(), "sharedindex.") {
				state.modTime = time.Time{}
			}
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				state.content = string(data)
			}
			states[p] = state
			return nil
		}))
	}
	return states
}

func sameSnapshot(t *testing.T, before, after map[string]fileState) {
	t.Helper()
	for p, b := range before {
		if a, ok := after[p]; !ok || a.mode != b.mode || !a.modTime.Equal(b.modTime) || a.content != b.content {
			t.Errorf("%q changed", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%q is new", p)
		}
	}
}

func TestHiddenEditsLeavesTheIndexAlone(t *testing.T) {
	for name, flags := range flagSets {
		t.Run(name, func(t *testing.T) {
			dir := editFixture(t)
			setFlags(t, dir, flags, "f", "x.sh")
			put(t, dir, "f", "work\n", 0o644)
			index := filepath.Join(testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "index")
			must(t, os.Chtimes(index, time.Unix(1e9, 0), time.Unix(1e9, 0)))
			before := snapshot(t, dir)
			if _, ok := before[index]; !ok {
				t.Fatalf("the snapshot does not hold %q", index)
			}
			wantHidden(t, dir, "f")
			sameSnapshot(t, before, snapshot(t, dir))
		})
	}
}

func lookGit(t *testing.T) string {
	t.Helper()
	file, err := exec.LookPath("git")
	must(t, err)
	return file
}

// wrapGit puts a script first in PATH that runs body and then the real git, and returns the
// file in which it logs one line for each git command.
func wrapGit(t *testing.T, body string) string {
	t.Helper()
	realGit := lookGit(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	put(t, bin, "git", fmt.Sprintf("#!/bin/sh\necho started >>%q\n%s\nexec %q \"$@\"\n", log, body, realGit), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return log
}

func startedGits(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	must(t, err)
	must(t, os.Remove(log))
	return strings.Count(string(data), "\n")
}

func TestHiddenEditsStartsAConstantNumberOfGits(t *testing.T) {
	f := testrepo.New(t)
	many := make([]string, 400)
	for i := range many {
		many[i] = fmt.Sprintf("many/%03d", i)
		put(t, f.Repo, many[i], "", 0o644)
	}
	f.Commit(t, "many")
	log := wrapGit(t, "")
	count := func(want ...string) int {
		wantHidden(t, f.Repo, want...)
		return startedGits(t, log)
	}
	if n := count(); n != 1 {
		t.Fatalf("no flagged file: %d git commands, want 1", n)
	}
	flag := func(paths ...string) {
		setFlags(t, f.Repo, []string{"--skip-worktree"}, paths...)
		_ = startedGits(t, log)
	}
	flag(many[0])
	one := count()
	flag(many...)
	if all := count(); all != one || all != 6 {
		t.Fatalf("%d git commands for 1 empty flagged file, %d for 400; want 6", one, all)
	}
	for _, p := range many {
		put(t, f.Repo, p, "work\n", 0o644)
	}
	if n := count(many...); n != 4 {
		t.Fatalf("400 edits: %d git commands, want 4", n)
	}
	removeAll(t, f.Repo, "many")
	if n := count(); n != 1 {
		t.Fatalf("400 flagged files missing on disk: %d git commands, want 1", n)
	}
}

func emptyTempFolder(t *testing.T) (check func()) {
	t.Helper()
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	return func() {
		t.Helper()
		left, err := os.ReadDir(temp)
		if err != nil || len(left) != 0 {
			t.Fatalf("left in the temporary folder: %v, %v", left, err)
		}
	}
}

func TestHiddenEditsKeepsItsScratchIndexPrivateAndRemovesIt(t *testing.T) {
	dir := editFixture(t)
	setFlags(t, dir, []string{"--assume-unchanged"}, "f")
	put(t, dir, "f", "work\n", 0o644)
	seen := filepath.Join(t.TempDir(), "seen")
	wrapGit(t, fmt.Sprintf(`if [ -n "$GIT_INDEX_FILE" ]; then ls -ld "$(dirname "$GIT_INDEX_FILE")" >>%q; fi`, seen))
	nothingLeft := emptyTempFolder(t)
	wantHidden(t, dir, "f")
	nothingLeft()
	data, err := os.ReadFile(seen)
	must(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, line := range lines {
		if !strings.HasPrefix(line, "drwx------") || !strings.Contains(line, os.Getenv("TMPDIR")) {
			t.Fatalf("the scratch folder: %q", line)
		}
	}
	if len(lines) != 3 {
		t.Fatalf("%d git commands used a scratch index, want 3", len(lines))
	}
}

func TestHiddenEditsRemovesItsScratchIndexAfterAnError(t *testing.T) {
	dir := editFixture(t)
	setFlags(t, dir, []string{"--assume-unchanged"}, "c.up", "f")
	put(t, dir, "f", "work\n", 0o644)
	testrepo.Git(t, dir, "config", "filter.up.clean", "false")
	testrepo.Git(t, dir, "config", "filter.up.required", "true")
	nothingLeft := emptyTempFolder(t)
	if got, err := new(Reader).HiddenEdits(dir); err == nil || got != nil {
		t.Fatalf("a required clean filter fails: HiddenEdits = %q, %v; want an error", got, err)
	}
	nothingLeft()
}

func TestHiddenEditsStopsAtTheTimeLimit(t *testing.T) {
	for _, slow := range []string{"ls-files", "--index-info", "--refresh", "diff-files", "--cached --name-status", "--ita-invisible-in-index"} {
		t.Run(slow, func(t *testing.T) {
			dir := editFixture(t)
			put(t, dir, "nothing", "", 0o644)
			testrepo.Git(t, dir, "add", "nothing")
			setFlags(t, dir, []string{"--assume-unchanged"}, "f", "nothing")
			log := wrapGit(t, fmt.Sprintf(`case " $* " in *' %s '*) /bin/sleep 30;; esac`, slow))
			nothingLeft := emptyTempFolder(t)
			r := NewReader(time.Second)
			start := time.Now()
			got, err := r.HiddenEdits(dir)
			if !errors.Is(err, errReadLimit) || err != r.Expired() || got != nil {
				t.Fatalf("HiddenEdits = %q, %v; Expired = %v", got, err, r.Expired())
			}
			if took := time.Since(start); took > 20*time.Second {
				t.Fatalf("it took %s", took)
			}
			nothingLeft()
			_ = startedGits(t, log)
			if _, err := r.HiddenEdits(dir); err != r.Expired() {
				t.Fatalf("a later call: %v", err)
			}
			if _, err := os.Stat(log); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a later call started git: %v", err)
			}
		})
	}
}

func TestHiddenEditsReturnsAnErrorForWhatItCannotCheck(t *testing.T) {
	expectError := func(t *testing.T, dir string) {
		t.Helper()
		if got, err := new(Reader).HiddenEdits(dir); err == nil || got != nil {
			t.Fatalf("HiddenEdits = %q, %v; want an error", got, err)
		}
	}
	t.Run("no repository", func(t *testing.T) { expectError(t, t.TempDir()) })
	t.Run("missing folder", func(t *testing.T) { expectError(t, filepath.Join(t.TempDir(), "gone")) })
	t.Run("bare repository", func(t *testing.T) {
		dir := t.TempDir()
		testrepo.Git(t, dir, "init", "--quiet", "--bare")
		expectError(t, dir)
	})
	t.Run("folder inside a worktree", func(t *testing.T) { expectError(t, filepath.Join(editFixture(t), "d")) })
	t.Run("damaged index", func(t *testing.T) {
		dir := editFixture(t)
		put(t, testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"), "index", "damaged", 0o644)
		expectError(t, dir)
	})
	t.Run("entry of an unknown form", func(t *testing.T) {
		dir := editFixture(t)
		bin := t.TempDir()
		put(t, bin, "git", "#!/bin/sh\nprintf 'S surprise\\0'\n", 0o755)
		t.Setenv("PATH", bin)
		expectError(t, dir)
	})
	t.Run("temporary folder inside the worktree", func(t *testing.T) {
		dir := editFixture(t)
		setFlags(t, dir, []string{"--assume-unchanged"}, "f")
		t.Setenv("TMPDIR", filepath.Join(dir, "d"))
		expectError(t, dir)
	})
	t.Run("temporary folder inside the git directory", func(t *testing.T) {
		dir := editFixture(t)
		setFlags(t, dir, []string{"--assume-unchanged"}, "f")
		t.Setenv("TMPDIR", testrepo.Git(t, dir, "rev-parse", "--absolute-git-dir"))
		expectError(t, dir)
	})
	for _, rel := range []string{"f", "d"} {
		t.Run("no permission for "+rel, func(t *testing.T) {
			if testrepo.IgnoresFileModes() {
				t.Skip("root reads everything")
			}
			dir := editFixture(t)
			setFlags(t, dir, []string{"--assume-unchanged"}, "f", "d/in")
			must(t, os.Chmod(filepath.Join(dir, rel), 0))
			defer func() { _ = os.Chmod(filepath.Join(dir, rel), 0o755) }()
			expectError(t, dir)
		})
	}
}

const randomRepositories = 240

func TestHiddenEditsAgreesWithASlowReference(t *testing.T) {
	found := make([]int, randomRepositories)
	t.Run("repositories", func(t *testing.T) {
		for i := range randomRepositories {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				dir := randomRepository(t, rand.New(rand.NewPCG(20261231, uint64(i))))
				want := slowHiddenEdits(t, dir)
				found[i] = len(want)
				before := snapshot(t, dir)
				wantHidden(t, dir, want...)
				sameSnapshot(t, before, snapshot(t, dir))
			})
		}
	})
	edited, edits := 0, 0
	for _, n := range found {
		edits += n
		if n > 0 {
			edited++
		}
	}
	t.Logf("%d repositories, %d of them with hidden edits, %d hidden edits", randomRepositories, edited, edits)
	if edited < randomRepositories/4 || edited == randomRepositories {
		t.Fatalf("%d of %d repositories have hidden edits: the random edits test too little", edited, randomRepositories)
	}
}

var randomPaths = []string{
	"plain", "a b.txt", "new\nline.txt", `q"uote.up`, `back\slash`, "-dash.txt", "gl*b[x]?", "raw\xff.up",
	"dir/one.txt", "dir/two.up", "dir/deep/three", "other/four.txt", "other/five", "empty",
}

var randomContents = []string{"", "one\n", "two\n", "one\ntwo\n", "one\r\ntwo\r\n", "ONE\nTWO\n", "mixed\r\nend\n", "nul\x00\r\n", "$Id$\n", "$Id: 1 $\n"}

func pick[T any](rng *rand.Rand, from []T) T { return from[rng.IntN(len(from))] }

func randomRepository(t *testing.T, rng *rand.Rand) string {
	t.Helper()
	names := namesTheDiskTakes(t, randomPaths...)
	f := testrepo.New(t)
	dir := f.Repo
	unborn := rng.IntN(8) == 0
	if unborn {
		dir = filepath.Join(f.Root, "unborn")
		must(t, os.Mkdir(dir, 0o755))
		testrepo.Git(t, dir, "init", "--quiet")
	}
	config := func(key, value string) { testrepo.Git(t, dir, "config", key, value) }
	config("filter.up.clean", "tr a-z A-Z")
	config("core.autocrlf", pick(rng, []string{"false", "false", "true", "input"}))
	config("core.fileMode", pick(rng, []string{"true", "true", "false"}))
	if rng.IntN(2) == 0 {
		put(t, dir, ".gitattributes", pick(rng, []string{"*.txt text\n", "* text=auto\n", "*.up filter=up\n*.txt text eol=crlf\n", "* ident\n*.up -text\n"}), 0o644)
	}
	if rng.IntN(4) == 0 {
		put(t, dir, "dir/.gitattributes", "*.txt -text\n*.up filter=up\n", 0o644)
	}
	for _, p := range names {
		if rng.IntN(5) == 0 {
			symlink(t, dir, pick(rng, []string{"plain", "gone"}), mkParent(t, dir, p))
			continue
		}
		put(t, dir, p, pick(rng, randomContents), pick(rng, []os.FileMode{0o644, 0o644, 0o755}))
	}
	testrepo.Git(t, dir, "add", "--all")
	if !unborn {
		testrepo.Git(t, dir, "commit", "--quiet", "-m", "random")
	}
	if !unborn && rng.IntN(2) == 0 {
		testrepo.Git(t, dir, "rm", "--quiet", "--cached", "empty")
		testrepo.Git(t, dir, "add", "--intent-to-add", "empty")
	}
	put(t, dir, "ita", pick(rng, randomContents), 0o644)
	testrepo.Git(t, dir, "add", "--intent-to-add", "ita")
	if rng.IntN(4) == 0 {
		blob := testrepo.Git(t, dir, "hash-object", "-w", "--no-filters", ".git/HEAD")
		gitWithInput(t, dir, fmt.Sprintf("100644 %s 1\tconflict\n100644 %s 3\tconflict\n", blob, blob), "update-index", "--index-info")
	}
	if rng.IntN(4) == 0 {
		testrepo.Git(t, dir, "update-index", "--split-index")
	}
	if rng.IntN(3) == 0 {
		config("core.sparseCheckout", "true")
		config("sparse.expectFilesOutsideOfPatterns", pick(rng, []string{"true", "false"}))
		put(t, filepath.Join(dir, ".git"), "info/sparse-checkout", "/*\n!/dir/\n", 0o644)
	}
	// Both lists go through one command each, assume-unchanged first: a git that reads the index
	// in a sparse checkout drops skip-worktree from files on disk.
	var assume, skip []string
	for _, p := range append([]string{"ita", ".gitattributes"}, names...) {
		if _, err := os.Lstat(filepath.Join(dir, p)); err != nil {
			continue
		}
		if rng.IntN(5) < 2 {
			assume = append(assume, p)
		}
		if rng.IntN(5) < 2 {
			skip = append(skip, p)
		}
	}
	if len(assume) > 0 {
		setFlags(t, dir, []string{"--assume-unchanged"}, assume...)
	}
	if len(skip) > 0 {
		setFlags(t, dir, []string{"--skip-worktree"}, skip...)
	}
	for _, p := range append([]string{"ita", ".gitattributes"}, names...) {
		if rng.IntN(3) == 0 {
			randomEdit(t, rng, dir, p)
		}
	}
	return dir
}

func mkParent(t *testing.T, dir, rel string) string {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755))
	return rel
}

func randomEdit(t *testing.T, rng *rand.Rand, dir, p string) {
	t.Helper()
	file := filepath.Join(dir, p)
	info, err := os.Lstat(file)
	if err != nil {
		return
	}
	switch kind := rng.IntN(8); {
	case kind == 0:
		removeAll(t, dir, p)
	case kind == 1:
		symlink(t, dir, pick(rng, []string{"plain", "gone", "dir"}), p)
	case kind == 2:
		removeAll(t, dir, p)
		must(t, os.Mkdir(file, 0o755))
		if rng.IntN(2) == 0 {
			put(t, dir, p+"/inside", "work\n", 0o644)
		}
	case kind == 3 && strings.Contains(p, "/"):
		parent := filepath.Dir(file)
		moved := filepath.Join(t.TempDir(), "moved")
		must(t, os.Rename(parent, moved))
		must(t, os.Symlink(moved, parent))
	case !info.Mode().IsRegular():
		symlink(t, dir, "plain", p)
	case kind == 4:
		must(t, os.Chmod(file, info.Mode().Perm()^0o111))
	case kind == 5:
		must(t, os.Chtimes(file, time.Unix(1e9, 0), time.Unix(1e9, 0)))
	default:
		put(t, dir, p, pick(rng, randomContents), info.Mode().Perm())
	}
}

// slowHiddenEdits clears the flags in a full copy of the repository and asks git diff-files.
// diff-files alone also lists a file whose size changed and whose clean content did not, and
// git diff drops those, so an edit is a path that both list.
func slowHiddenEdits(t *testing.T, dir string) []string {
	t.Helper()
	temp, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	copied := filepath.Join(temp, "copy")
	if out, err := exec.Command("cp", "-a", dir, copied).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v\n%s", err, out)
	}
	flagged := map[string]bool{}
	var paths []string
	for _, record := range strings.Split(testrepo.Git(t, copied, "-c", "core.sparseCheckout=false", "ls-files", "-v", "-z"), "\x00") {
		if tag, p, _ := strings.Cut(record, " "); tag != "" && tag != "H" && tag != "M" {
			flagged[p] = true
			paths = append(paths, p)
		}
	}
	testrepo.Git(t, copied, "config", "core.sparseCheckout", "false")
	if len(paths) == 0 {
		return nil
	}
	setFlags(t, copied, []string{"--no-assume-unchanged", "--no-skip-worktree"}, paths...)
	testrepo.Git(t, copied, "update-index", "-q", "--unmerged", "--refresh")
	differs := map[string]int{}
	for _, command := range []string{"diff-files", "diff"} {
		out, err := exec.Command("git", "-C", copied, command, "--name-only", "--no-renames", "-z").Output()
		must(t, err)
		names := strings.Split(string(out), "\x00")
		slices.Sort(names)
		for _, p := range slices.Compact(names) {
			differs[p]++
		}
	}
	var edits []string
	for p, times := range differs {
		if times == 2 && flagged[p] && onDiskInside(copied, p) {
			edits = append(edits, p)
		}
	}
	slices.Sort(edits)
	return edits
}

func onDiskInside(dir, p string) bool {
	file := filepath.Join(dir, p)
	if _, err := os.Lstat(file); err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(file))
	return err == nil && parent == filepath.Dir(file)
}
