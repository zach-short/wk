package slot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/testrepo"
)

// cacheFixture is a throwaway repository named demo, a WK_HOME with a machine file and a slots
// file, and a counter file outside the repository, so a run that counts itself does not change
// the tree it is keyed on.
type cacheFixture struct {
	t       *testing.T
	repo    testrepo.Fixture
	counter string
}

const cacheSlotsTOML = `
[[slots.match]]
spelling = "sh"
class = "check"
cache = true

[[slots.match]]
spelling = "sh -c"
class = "check"

[[slots.match]]
spelling = "sh -e"
class = "check"
cache = true

[cache]
env = ["GATE_MODE"]
`

func newCacheFixture(t *testing.T, slotsTOML string) cacheFixture {
	t.Helper()
	repo := testrepo.New(t)
	writeFile(t, filepath.Join(repo.Home, machineFile), "[slots.check]\ncapacity = 2\n")
	writeFile(t, filepath.Join(repo.Home, "demo.slots.toml"), slotsTOML)
	return cacheFixture{t: t, repo: repo, counter: filepath.Join(repo.Root, "counter")}
}

// run runs `wk run --slot check` in the repository with env added to the test's own, and
// returns the exit code and stderr.
func (f cacheFixture) run(env []string, argv ...string) (int, string) {
	f.t.Helper()
	dir := f.t.TempDir()
	out, errOut := createFile(f.t, filepath.Join(dir, "stdout")), createFile(f.t, filepath.Join(dir, "stderr"))
	// A caller's own NoCacheEnv or SayStartEnv would turn every hit here into a miss.
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, NoCacheEnv+"=") || strings.HasPrefix(kv, SayStartEnv+"=")
	})
	opts := RunOptions{Class: "check", Dir: f.repo.Repo, Home: f.repo.Home, Stdout: out, Stderr: errOut,
		Env: append(base, env...)}
	code := Run(opts, argv)
	return code, readFile(f.t, errOut.Name())
}

// counted is a command in the "sh" spelling that appends one line to the counter and exits code.
func (f cacheFixture) counted(code string) []string {
	return []string{"sh", "-e", "-c", "echo ran >> '" + f.counter + "'; exit " + code}
}

func (f cacheFixture) ran() int {
	f.t.Helper()
	data, err := os.ReadFile(f.counter)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Count(string(data), "ran\n")
}

func (f cacheFixture) entries() []string {
	f.t.Helper()
	names, err := filepath.Glob(filepath.Join(f.repo.Home, "demo", cacheDir, "*.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	return names
}

func TestCacheSkipsAPassOnTheSameTree(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	if code, stderr := f.run(nil, f.counted("0")...); code != 0 || stderr != "" {
		t.Fatalf("first run: exit %d, stderr %q; want 0 and nothing", code, stderr)
	}
	code, stderr := f.run(nil, f.counted("0")...)
	if code != 0 || f.ran() != 1 {
		t.Fatalf("second run: exit %d, ran %d times; want 0 and one run", code, f.ran())
	}
	if !strings.HasPrefix(stderr, "wk run: cached pass from ") || !strings.Contains(stderr, NoCacheEnv+"=1") {
		t.Fatalf("stderr %q, want the cached pass line naming %s", stderr, NoCacheEnv)
	}
	lines, err := readLines(filepath.Join(f.repo.Home, "slots", runsLog))
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || strings.Contains(lines[0], "cached=") || !strings.Contains(lines[1], "\tcached=1\tsaved=") {
		t.Fatalf("runs.log %q, want a plain line, then one with cached=1 and saved=", lines)
	}
}

func TestCacheRunsAgainWhenTheKeyChanges(t *testing.T) {
	cases := []struct {
		name   string
		change func(f cacheFixture) []string // returns the env of the second run
	}{
		{"tracked file", func(f cacheFixture) []string { f.repo.Write(t, "web/page.ts", "export const page = 2;\n"); return nil }},
		{"untracked file", func(f cacheFixture) []string { f.repo.Write(t, "web/new.ts", "new\n"); return nil }},
		{"named env", func(f cacheFixture) []string { return []string{"GATE_MODE=ci"} }},
		{"PATH", func(f cacheFixture) []string { return []string{"PATH=/bin:/usr/bin:/sbin"} }},
		{"no-cache env", func(f cacheFixture) []string { return []string{NoCacheEnv + "=1"} }},
		{"landing gate", func(f cacheFixture) []string { return []string{SayStartEnv + "=1"} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCacheFixture(t, cacheSlotsTOML)
			f.run([]string{"PATH=/usr/bin:/bin"}, f.counted("0")...)
			env := append([]string{"PATH=/usr/bin:/bin"}, c.change(f)...)
			if code, stderr := f.run(env, f.counted("0")...); code != 0 || strings.Contains(stderr, "cached pass") {
				t.Fatalf("exit %d, stderr %q; want a real run", code, stderr)
			}
			if f.ran() != 2 {
				t.Fatalf("ran %d times, want 2", f.ran())
			}
		})
	}
}

func TestCacheIgnoresAnIgnoredFile(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	f.run(nil, f.counted("0")...)
	f.repo.Write(t, ".env", "SECRET=changed\n")
	if f.run(nil, f.counted("0")...); f.ran() != 1 {
		t.Fatalf("ran %d times, want 1: an ignored file is not part of the key, as the README says", f.ran())
	}
}

func TestCacheNeverStoresAFailure(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	for range 2 {
		if code, _ := f.run(nil, f.counted("3")...); code != 3 {
			t.Fatalf("exit %d, want 3", code)
		}
	}
	if f.ran() != 2 || len(f.entries()) != 0 {
		t.Fatalf("ran %d times with %d entries, want 2 runs and no entry", f.ran(), len(f.entries()))
	}
}

func TestCacheOnlyForASpellingThatOptsIn(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	// "sh -c" is longer than "sh" and has no cache key, so it decides.
	argv := []string{"sh", "-c", "echo ran >> '" + f.counter + "'"}
	f.run(nil, argv...)
	f.run(nil, argv...)
	if f.ran() != 2 {
		t.Fatalf("ran %d times, want 2: the longest spelling has cache off", f.ran())
	}
}

func TestCacheOffWithoutTheKey(t *testing.T) {
	f := newCacheFixture(t, "[[slots.match]]\nspelling = \"sh\"\nclass = \"check\"\n")
	f.run(nil, f.counted("0")...)
	f.run(nil, f.counted("0")...)
	if f.ran() != 2 || len(f.entries()) != 0 {
		t.Fatalf("ran %d times with %d entries, want 2 runs and no entry", f.ran(), len(f.entries()))
	}
}

func TestCacheDoesNotStoreWhenTheRunChangedTheTree(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML)
	inside := filepath.Join(f.repo.Repo, "made-by-gate.txt")
	if code, _ := f.run(nil, "sh", "-e", "-c", "echo x > '"+inside+"'"); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if n := len(f.entries()); n != 0 {
		t.Fatalf("%d entries, want none: the tree after the run is not the tree the key holds", n)
	}
}

func TestCacheEntryExpires(t *testing.T) {
	f := newCacheFixture(t, cacheSlotsTOML+"ttl_hours = 1\n")
	f.run(nil, f.counted("0")...)
	names := f.entries()
	if len(names) != 1 {
		t.Fatalf("%d entries, want 1", len(names))
	}
	var e cacheEntry
	if err := json.Unmarshal([]byte(readFile(t, names[0])), &e); err != nil {
		t.Fatal(err)
	}
	e.Time = e.Time.Add(-2 * time.Hour)
	data, _ := json.Marshal(e)
	writeFile(t, names[0], string(data))
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(names[0], old, old); err != nil {
		t.Fatal(err)
	}
	f.run(nil, f.counted("0")...)
	if f.ran() != 2 {
		t.Fatalf("ran %d times, want 2: the stored pass is older than ttl_hours", f.ran())
	}
	if got := f.entries(); len(got) != 1 || got[0] != names[0] {
		t.Fatalf("entries %q, want the one fresh entry under the same key", got)
	}
}

func TestTreeHashIsSafeInParallel(t *testing.T) {
	repo := testrepo.New(t)
	repo.Write(t, "web/untracked.ts", "u\n")
	var wg sync.WaitGroup
	trees := make([]string, 6)
	errs := make([]error, 6)
	for i := range trees {
		wg.Add(1)
		go func() {
			defer wg.Done()
			trees[i], errs[i] = treeHash(repo.Repo)
		}()
	}
	wg.Wait()
	for i := range trees {
		if errs[i] != nil || trees[i] != trees[0] || len(trees[0]) != 40 {
			t.Fatalf("tree %d = %q, %v; want the same 40-character tree each time", i, trees[i], errs[i])
		}
	}
	if status := repo.Git(t, "status", "--porcelain"); !strings.Contains(status, "?? web/untracked.ts") {
		t.Fatalf("git status %q: the real index must still see the file as untracked", status)
	}
}

func TestCacheKeySeparatesItsParts(t *testing.T) {
	t.Parallel()
	base := cacheKey("t", "/d", []string{"a", "b"}, []string{"PATH=/bin"}, nil)
	for name, other := range map[string]string{
		"joined argv": cacheKey("t", "/d", []string{"a b"}, []string{"PATH=/bin"}, nil),
		"dir":         cacheKey("t", "/e", []string{"a", "b"}, []string{"PATH=/bin"}, nil),
		"unset named": cacheKey("t", "/d", []string{"a", "b"}, []string{"PATH=/bin"}, []string{"X"}),
		"empty named": cacheKey("t", "/d", []string{"a", "b"}, []string{"PATH=/bin", "X="}, []string{"X"}),
	} {
		if other == base {
			t.Errorf("%s gives the same key as the base", name)
		}
	}
	if cacheKey("t", "/d", nil, nil, []string{"B", "A", "A"}) != cacheKey("t", "/d", nil, nil, []string{"A", "B"}) {
		t.Error("the order or a repeat of the env names changed the key")
	}
}
