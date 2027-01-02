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

const (
	NoCacheEnv = "WK_RUN_NO_CACHE"
	cacheDir   = "gate-cache"
	// cacheIndex is the private index the tree hash is written through, in the workspace's own
	// git directory, so the hash never touches the real index. git takes cacheIndex + ".lock"
	// itself while it writes, so wk's own lock has another name.
	cacheIndex   = "wk-cache-index"
	cacheLock    = "wk-cache.flock"
	cacheVersion = "wk gate cache v1"
)

// PrivateNames are the files that the cache leaves in the git directory of a worktree.
var PrivateNames = []string{cacheIndex, cacheLock}

type cacheEntry struct {
	Time       time.Time `json:"time"`
	RunSeconds float64   `json:"run_seconds"`
	Dir        string    `json:"dir"`
	Command    string    `json:"command"`
	Tree       string    `json:"tree"`
}

type gateCache struct {
	dir  string
	ttl  time.Duration
	key  string
	tree string
	hit  *cacheEntry
}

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

func cachedSpelling(sf SlotsFile, class string, argv []string) bool {
	for _, s := range matchSpellings(sf) {
		if len(argv) >= len(s.words) && slices.Equal(argv[:len(s.words)], s.words) {
			return s.entry.Cache && s.entry.Class == class
		}
	}
	return false
}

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
	if err := copyIndex(filepath.Join(gitDir, "index"), index); err != nil {
		return "", err
	}
	if err := clearHidingMarks(top, index); err != nil {
		return "", err
	}
	if _, err := gitWithIndex(top, index, "", "add", "--all", "--sparse"); err != nil {
		return "", err
	}
	if err := refuseNestedRepositories(top, index); err != nil {
		return "", err
	}
	return gitWithIndex(top, index, "", "write-tree")
}

// copyIndex keeps the time of the real index: git compares it with the time of each file to find
// an edit of the same size in the same second.
func copyIndex(real, private string) error {
	info, err := os.Stat(real)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(private); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return err
	}
	if err := writeAtomic(private, data, privateMode); err != nil {
		return err
	}
	return os.Chtimes(private, info.ModTime(), info.ModTime())
}

// clearHidingMarks removes skip-worktree and assume-unchanged, under which git reports the old
// content of a file that the command reads from the disk.
func clearHidingMarks(top, index string) error {
	listed, err := gitWithIndex(top, index, "", "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	var marked strings.Builder
	for _, line := range strings.Split(listed, "\x00") {
		tag, path, found := strings.Cut(line, " ")
		if found && (tag == "S" || tag != strings.ToUpper(tag)) {
			marked.WriteString(path + "\x00")
		}
	}
	if marked.Len() == 0 {
		return nil
	}
	for _, mark := range []string{"--no-skip-worktree", "--no-assume-unchanged"} {
		if _, err := gitWithIndex(top, index, marked.String(), "update-index", mark, "-z", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// refuseNestedRepositories stops the cache where a folder is a repository of its own: the tree
// holds only its commit, and not the files that the command reads.
func refuseNestedRepositories(top, index string) error {
	listed, err := gitWithIndex(top, index, "", "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(listed, "\x00") {
		details, path, _ := strings.Cut(line, "\t")
		if !strings.HasPrefix(details, "160000 ") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(top, path))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("%s is a repository of its own", path)
		}
	}
	return nil
}

func gitWithIndex(top, index, input string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", top}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index, "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (c *gateCache) path() string { return filepath.Join(c.dir, c.key+".json") }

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
	if err := writeAtomic(c.path(), data, privateMode); err != nil {
		return err
	}
	c.prune(now)
	return nil
}

func (c *gateCache) prune(now time.Time) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && (strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".lock")) && now.Sub(info.ModTime()) > c.ttl {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
}

const privateMode fs.FileMode = 0o600

func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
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

func (r *runner) logDir() string {
	if m, found, err := LoadMachine(r.opts.Home); err == nil && found {
		return m.Dir
	}
	return defaultSlotsDir(r.opts.Home)
}

func (r *runner) cachedPass(e *cacheEntry) int {
	r.cachedHit = true
	r.say("cached pass from %s (ran %.1fs); set %s=1 to run it", e.Time.Format(logTimeLayout), e.RunSeconds, NoCacheEnv)
	dir := r.logDir()
	line := fmt.Sprintf("class=%s\tpid=%d\texit=0\twait=%.1fs\trun=0.0s%s\tdir=%s\tcmd=%s\tcached=1\tsaved=%.1fs",
		r.opts.Class, os.Getpid(), r.totalWait().Seconds(), r.clock.logField(), noTabs(r.dir), noTabs(formatCommand(r.argv)), e.RunSeconds)
	if err := appendLog(dir, runsLog, line); err != nil {
		r.say("cannot write %s: %v", filepath.Join(dir, runsLog), err)
	}
	return 0
}
