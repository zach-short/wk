package wk

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gate"
	"github.com/zach-short/wk/internal/gitx"
)

type Env struct {
	Repo      gitx.Repo
	Cfg       config.Config
	State     string
	Refill    func()
	WKExe     string
	home      string
	git       *gitx.Reader
	log       *syncWriter
	clock     func() time.Time
	sleep     func(time.Duration)
	gateAfter func(time.Duration, func()) gate.Timer

	gitReadLimit time.Duration
}

func Open(home, dir string, log io.Writer) (*Env, error) {
	return openWith(nil, home, dir, log)
}

func openWith(git *gitx.Reader, home, dir string, log io.Writer) (*Env, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("%q is relative; wk takes absolute paths only", home)
	}
	say := lineTo(log, "wk: ")
	repo, err := resolveGuarded(git, home, dir, say, say)
	if err != nil {
		return nil, err
	}
	return openRepo(home, repo, log)
}

func openRepo(home string, repo gitx.Repo, log io.Writer) (*Env, error) {
	path := filepath.Join(home, repo.Name+".toml")
	cfg, found, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	e := &Env{Repo: repo, Cfg: cfg, State: filepath.Join(home, repo.Name), home: home, log: &syncWriter{w: log}, clock: time.Now, sleep: time.Sleep, gitReadLimit: gcGitReadLimit}
	if !found {
		e.say("no %s; using the defaults", path)
	}
	if err := os.MkdirAll(e.State, 0o755); err != nil {
		return nil, err
	}
	return e, nil
}

func Resolve(home, dir string, log io.Writer) (gitx.Repo, error) {
	say := lineTo(log, "wk: ")
	return resolveGuarded(nil, home, dir, say, say)
}

// resolveGuarded is gitx.Resolve with its `git worktree list` under the admin lock of the
// repository's state directory in home (row 46). The list dies on a sibling that another wk
// process has half written, and every command resolves its repository first, so `wk new` could
// fail before it reached any lock. The common directory, and so the state directory, comes from
// `git rev-parse --git-common-dir`, which does not read the siblings and runs before the lock: the
// lock is held for the list alone. A state directory that does not exist yet holds no lock file,
// so no wk process is in the middle of an add there, and the list then runs without the lock. The
// wait is bounded, so a command never hangs on a stuck holder.
func resolveGuarded(git *gitx.Reader, home, dir string, wait, note func(string)) (gitx.Repo, error) {
	if !filepath.IsAbs(dir) {
		return gitx.Resolve(dir)
	}
	common, err := commonDirVia(git, dir)
	if err != nil {
		return gitx.Repo{}, err
	}
	name := filepath.Base(filepath.Dir(common))
	var lock *flock.Lock
	if info, err := os.Stat(filepath.Join(home, name)); err == nil && info.IsDir() {
		lock = takeAdminLockBounded(filepath.Join(home, name), false, wait, note)
	}
	list, err := git.Worktrees(dir)
	release(lock)
	if err != nil {
		return gitx.Repo{}, err
	}
	if len(list) == 0 {
		return gitx.Repo{}, errors.New("git worktree list printed no main checkout")
	}
	recordMainCheckout(git, home, name, dir, common)
	if err := git.Expired(); err != nil {
		return gitx.Repo{}, fmt.Errorf("this checkout was not recorded: %w", err)
	}
	return gitx.Repo{Primary: list[0].Path, CommonDir: common, Name: name}, nil
}

func repoName(dir string) (string, error) {
	common, err := commonDir(dir)
	if err != nil {
		return "", err
	}
	return filepath.Base(filepath.Dir(common)), nil
}

func commonDir(dir string) (string, error) {
	return commonDirVia(nil, dir)
}

func commonDirVia(git *gitx.Reader, dir string) (string, error) {
	return git.Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

var adminWaitBound = 5 * time.Second

// takeAdminLockBounded takes the admin lock of the state directory for one git call that must
// not fail or hang on the lock: the hook's (row 45) and every command's first resolve (row 46).
// A call that only reads the shared git directory takes it shared (exclusive false): it must not
// run beside a writer, but readers cannot harm each other, and a burst of ten commands would
// otherwise run their resolves one at a time (row 46 measured 0.2 s on a burst of ten creates).
// A call that writes takes it exclusive, as underAdminLock does. It returns nil, and the call runs without the lock, when the lock cannot be opened or is not
// free within adminWaitBound. wait is told once that the call waits; note is told why the call
// ran without the lock. Neither may write to stdout, which holds only a path.
func takeAdminLockBounded(state string, exclusive bool, wait, note func(string)) *flock.Lock {
	said := false
	deadline := time.Now().Add(adminWaitBound)
	for {
		lock, ok, err := flock.TryTake(adminLockFile(state), exclusive)
		if err != nil {
			note(fmt.Sprintf("admin lock not taken: %v; running git without it", err))
			return nil
		}
		if ok {
			return lock
		}
		if !said {
			wait(adminWaitNotice)
			said = true
		}
		if time.Now().After(deadline) {
			note(fmt.Sprintf("admin lock still held after %s; running git without it", adminWaitBound))
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func release(lock *flock.Lock) {
	if lock != nil {
		_ = lock.Release()
	}
}

func lineTo(w io.Writer, prefix string) func(string) {
	return func(msg string) { _, _ = fmt.Fprintf(w, "%s%s\n", prefix, msg) }
}

func (e *Env) say(format string, args ...any) {
	_, _ = fmt.Fprintf(e.log, "wk: "+format+"\n", args...)
}

func (e *Env) timed(step string, f func() error) error {
	start := time.Now()
	err := f()
	if err == nil {
		e.say("%-32s %6.2fs", step, time.Since(start).Seconds())
	}
	return err
}

func (e *Env) inPrimary(rel string) string {
	return filepath.Join(e.Repo.Primary, filepath.FromSlash(rel))
}

// copyFiles copies each listed file from the main checkout into root. The files are secrets
// (.env) and generated declarations; they are read and written inside this process and never
// printed, because a session that reads a .env file is refused by the auto-mode classifier.
func (e *Env) copyFiles(root string) error {
	copied, sources := readCopied(root), readHashes(nil, root, copySourcesName)
	for _, rel := range e.Cfg.Template.CopyFiles {
		src := e.inPrimary(rel)
		info, err := os.Stat(src)
		if os.IsNotExist(err) {
			e.say("skip copy of %s: the main checkout has none", rel)
			continue
		}
		if err != nil {
			return err
		}
		dst := filepath.Join(root, filepath.FromSlash(rel))
		sum, err := copyFile(src, dst, info.Mode().Perm())
		if err != nil {
			return fmt.Errorf("copy %s: %w", rel, err)
		}
		copied[copiedKey(rel)], sources[copiedKey(rel)] = sum, sum
		if err := writeCopied(root, copied); err != nil {
			return err
		}
		if err := writeHashes(root, copySourcesName, sources); err != nil {
			return err
		}
	}
	return nil
}

// copyFile reads all of src before it touches dst, so a source that cannot be read leaves no
// empty file that looks like an edited copy.
func copyFile(src, dst string, perm os.FileMode) (string, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), os.WriteFile(dst, data, perm)
}

func (e *Env) runCommands(root string, cmds []config.Command, extraEnv map[string]string) error {
	env := os.Environ()
	keys := make([]string, 0, len(extraEnv))
	for k := range extraEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+extraEnv[k])
	}
	for _, c := range cmds {
		cmd := exec.Command(c.Run[0], c.Run[1:]...)
		cmd.Dir = filepath.Join(root, filepath.FromSlash(c.Dir))
		cmd.Env = env
		cmd.Stdout = e.log
		cmd.Stderr = e.log
		step := fmt.Sprintf("%v in %s", c.Run, displayDir(c.Dir))
		if err := e.timed(step, cmd.Run); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
	}
	return nil
}

func displayDir(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
