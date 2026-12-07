package slot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

// The gate cache (row 33) lets `wk run` skip a gate that already passed on the same tree. It is
// off unless a [[slots.match]] entry of the repository's slots file sets cache = true, and it
// stores passes only: a red gate always runs again.
const (
	// NoCacheEnv, set to any value, makes wk run run the command even on a cached pass.
	NoCacheEnv = "WK_RUN_NO_CACHE"
	cacheDir   = "gate-cache"
	// cacheIndex is the private index the tree hash is written through, in the workspace's own
	// git directory, so it stays warm from run to run and never touches the real index. git takes
	// cacheIndex + ".lock" itself while it writes, so wk's own lock has another name.
	cacheIndex   = "wk-cache-index"
	cacheLock    = "wk-cache.flock"
	cacheVersion = "wk gate cache v1"
)

// cacheEntry is one stored pass, <WK_HOME>/<repo>/gate-cache/<key>.json.
type cacheEntry struct {
	Time       time.Time `json:"time"`
	RunSeconds float64   `json:"run_seconds"`
	Dir        string    `json:"dir"`
	Command    string    `json:"command"`
	Tree       string    `json:"tree"`
}

// gateCache is the cache as one run sees it: where the entry for this run's key lives, the
// tree the key was made from, and the stored pass when there is a fresh one.
type gateCache struct {
	dir  string
	ttl  time.Duration
	key  string
	tree string
	hit  *cacheEntry
}

// cacheLookup returns nil when the cache does not apply to this run: no NoCacheEnv, a landing
// gate (SayStartEnv), no repository, no slots file or no matching entry with cache = true. A
// failure to hash the tree is reported once and the run goes on uncached, so the cache can never
// turn a gate red or green.
func (r *runner) cacheLookup() *gateCache {
	if v, _ := envValue(r.env, NoCacheEnv); v != "" || r.sayStart || r.opts.Home == "" {
		return nil
	}
	repo, err := hookResolveRepo(r.dir)
	if err != nil {
		return nil
	}
	sf, found, err := LoadSlotsFile(filepath.Join(r.opts.Home, repo+".slots.toml"))
	if err != nil || !found || !cachedSpelling(sf, r.opts.Class, r.argv) {
		return nil
	}
	tree, err := treeHash(r.dir)
	if err != nil {
		r.warn("gate cache not used: " + err.Error())
		return nil
	}
	c := &gateCache{dir: filepath.Join(r.opts.Home, repo, cacheDir), ttl: time.Duration(sf.Cache.TTLHours) * time.Hour, tree: tree}
	c.key = cacheKey(tree, r.dir, r.argv, r.env, sf.Cache.Env)
	c.hit = c.read(time.Now())
	return c
}

// cachedSpelling reads the longest spelling that argv starts with, as the hook does, and says
// whether it is of this run's class and has cache = true.
func cachedSpelling(sf SlotsFile, class string, argv []string) bool {
	for _, s := range matchSpellings(sf) {
		if len(argv) >= len(s.words) && slices.Equal(argv[:len(s.words)], s.words) {
			return s.entry.Cache && s.entry.Class == class
		}
	}
	return false
}

// cacheKey hashes everything a pass depends on that wk can see: the tree, the directory, the
// exact argv, PATH, and the variables the slots file names. Each part ends with a NUL, which no
// path, argument or variable can hold, so two different runs cannot spell the same key.
func cacheKey(tree, dir string, argv, env, names []string) string {
	h := sha256.New()
	part := func(s string) { _, _ = h.Write(append([]byte(s), 0)) }
	part(cacheVersion)
	part(tree)
	part(dir)
	part(fmt.Sprint(len(argv)))
	for _, a := range argv {
		part(a)
	}
	for _, name := range append([]string{"PATH"}, sortedUnique(names)...) {
		v, ok := envValue(env, name)
		part(fmt.Sprintf("%s:%t=%s", name, ok, v))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortedUnique(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return slices.Compact(out)
}

// treeHash is the tree the working directory would commit with every change and every untracked
// file that is not ignored added. It writes through a private index under an exclusive lock, so
// two gates of one workspace that start together do not race on it.
func treeHash(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--absolute-git-dir", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse in %s: %w", dir, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return "", fmt.Errorf("git rev-parse in %s: no work tree", dir)
	}
	gitDir, top := lines[0], lines[1]
	lock, err := flock.Take(filepath.Join(gitDir, cacheLock), true, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Release() }()
	index := filepath.Join(gitDir, cacheIndex)
	if err := seedIndex(filepath.Join(gitDir, "index"), index); err != nil {
		return "", err
	}
	if _, err := gitWithIndex(top, index, "add", "--all"); err != nil {
		return "", err
	}
	return gitWithIndex(top, index, "write-tree")
}

// seedIndex copies the real index the first time, so the first hash reuses its file stats and
// does not read every tracked file. A workspace with no index yet starts from an empty one.
func seedIndex(real, private string) error {
	if _, err := os.Stat(private); err == nil {
		return nil
	}
	data, err := os.ReadFile(real)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeAtomic(private, data)
}

func gitWithIndex(top, index string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", top}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index, "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (c *gateCache) path() string { return filepath.Join(c.dir, c.key+".json") }

// read returns the stored pass, or nil when there is none, it does not decode, or it is older
// than the TTL. A stale entry is left for the next store to prune.
func (c *gateCache) read(now time.Time) *cacheEntry {
	data, err := os.ReadFile(c.path())
	if err != nil {
		return nil
	}
	var e cacheEntry
	if json.Unmarshal(data, &e) != nil || e.Tree != c.tree || now.Sub(e.Time) > c.ttl || e.Time.After(now) {
		return nil
	}
	return &e
}

// store writes a pass, but only when the tree after the run is still the tree the key was made
// from: a pass on a tree that changed while the gate ran proves nothing about either tree.
func (c *gateCache) store(dir string, argv []string, ran time.Duration) error {
	after, err := treeHash(dir)
	if err != nil {
		return err
	}
	if after != c.tree {
		return nil
	}
	now := time.Now()
	data, err := json.Marshal(cacheEntry{Time: now, RunSeconds: ran.Seconds(), Dir: dir, Command: formatCommand(argv), Tree: c.tree})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	if err := writeAtomic(c.path(), data); err != nil {
		return err
	}
	c.prune(now)
	return nil
}

// prune removes the entries older than the TTL. A failure leaves them; read ignores them anyway.
func (c *gateCache) prune(now time.Time) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && strings.HasSuffix(e.Name(), ".json") && now.Sub(info.ModTime()) > c.ttl {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
}

// writeAtomic writes through a temporary file and a rename, so a reader never sees half a file.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// cachedPass ends a run on a hit: one line on stderr, one line in runs.log, exit 0. It takes no
// place and starts nothing.
func (r *runner) cachedPass(e *cacheEntry) int {
	r.say("cached pass from %s (ran %.1fs); set %s=1 to run it", e.Time.Format(logTimeLayout), e.RunSeconds, NoCacheEnv)
	dir := defaultSlotsDir(r.opts.Home)
	if m, found, err := LoadMachine(r.opts.Home); err == nil && found {
		dir = m.Dir
	}
	line := fmt.Sprintf("class=%s\tpid=%d\texit=0\twait=0.0s\trun=0.0s\tdir=%s\tcmd=%s\tcached=1\tsaved=%.1fs",
		r.opts.Class, os.Getpid(), noTabs(r.dir), noTabs(formatCommand(r.argv)), e.RunSeconds)
	if err := appendLog(dir, runsLog, line); err != nil {
		r.say("cannot write %s: %v", filepath.Join(dir, runsLog), err)
	}
	return 0
}
