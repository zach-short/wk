// Package wk makes warm workspaces: git worktrees whose dependency trees are copy-on-write
// clones of a template's.
package wk

import (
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
	Repo  gitx.Repo
	Cfg   config.Config
	State string
	// Refill starts a pool fill that outlives this process. Open leaves it nil, so a library
	// caller or a test never forks; the command line sets it to a detached `wk pool fill`.
	Refill func()
	// WKExe is the wk binary a gate is routed through, by `wk run --slot`, when the slots file
	// recognises its command (PD-10). Open leaves it "", and the gate then runs as it is; the
	// command line sets it for the landing worker.
	WKExe string
	home  string
	log   *syncWriter
	clock func() time.Time
	sleep func(time.Duration)
	// gateAfter is the clock that kills a gate past its timeout, copied into each gate by
	// gateList. Open leaves it nil, which is time.AfterFunc; tests only.
	gateAfter func(time.Duration, func()) gate.Timer
}

// Open resolves the repository holding dir and reads its config from home/<repo>.toml. All
// progress goes to log; stdout belongs to the caller, which prints one path there.
func Open(home, dir string, log io.Writer) (*Env, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("%q is relative; wk takes absolute paths only", home)
	}
	say := lineTo(log, "wk: ")
	repo, err := resolveGuarded(home, dir, say, say)
	if err != nil {
		return nil, err
	}
	return openRepo(home, repo, log)
}

// openRepo is Open for a repository already resolved: the hook resolves it under the admin lock
// before it opens its Env, and need not do it twice.
func openRepo(home string, repo gitx.Repo, log io.Writer) (*Env, error) {
	path := filepath.Join(home, repo.Name+".toml")
	cfg, found, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	e := &Env{Repo: repo, Cfg: cfg, State: filepath.Join(home, repo.Name), home: home, log: &syncWriter{w: log}, clock: time.Now, sleep: time.Sleep}
	if !found {
		e.say("no %s; using the defaults", path)
	}
	if err := os.MkdirAll(e.State, 0o755); err != nil {
		return nil, err
	}
	return e, nil
}

// Resolve is gitx.Resolve under the admin lock, for a command that needs the repository without
// an Env. A wait notice goes to log, never to stdout.
func Resolve(home, dir string, log io.Writer) (gitx.Repo, error) {
	say := lineTo(log, "wk: ")
	return resolveGuarded(home, dir, say, say)
}

// resolveGuarded is gitx.Resolve with its `git worktree list` under the admin lock of the
// repository's state directory in home (row 46). The list dies on a sibling that another wk
// process has half written, and every command resolves its repository first, so `wk new` could
// fail before it reached any lock. The common directory, and so the state directory, comes from
// `git rev-parse --git-common-dir`, which does not read the siblings and runs before the lock: the
// lock is held for the list alone. A state directory that does not exist yet holds no lock file,
// so no wk process is in the middle of an add there, and the list then runs without the lock. The
// wait is bounded, so a command never hangs on a stuck holder.
func resolveGuarded(home, dir string, wait, note func(string)) (gitx.Repo, error) {
	if !filepath.IsAbs(dir) {
		return gitx.Resolve(dir)
	}
	common, err := commonDir(dir)
	if err != nil {
		return gitx.Repo{}, err
	}
	name := filepath.Base(filepath.Dir(common))
	var lock *flock.Lock
	if info, err := os.Stat(filepath.Join(home, name)); err == nil && info.IsDir() {
		lock = takeAdminLockBounded(filepath.Join(home, name), false, wait, note)
	}
	list, err := gitx.Worktrees(dir)
	release(lock)
	if err != nil {
		return gitx.Repo{}, err
	}
	if len(list) == 0 {
		return gitx.Repo{}, errors.New("git worktree list printed no main checkout")
	}
	return gitx.Repo{Primary: list[0].Path, CommonDir: common, Name: name}, nil
}

// repoName is the Name gitx.Resolve gives, from `git rev-parse --git-common-dir` alone: it does
// not read the other worktrees, so a half-made sibling cannot fail it.
func repoName(dir string) (string, error) {
	common, err := commonDir(dir)
	if err != nil {
		return "", err
	}
	return filepath.Base(filepath.Dir(common)), nil
}

func commonDir(dir string) (string, error) {
	return gitx.Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// adminWaitBound bounds how long a reader or the hook fallback waits for the admin lock. A
// holder keeps it for one git call, so a longer wait means a stuck holder, and the caller must
// still go on.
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

// lineTo writes each message to w as one line that starts with prefix.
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
		if err := copyFile(src, dst, info.Mode().Perm()); err != nil {
			return fmt.Errorf("copy %s: %w", rel, err)
		}
	}
	return nil
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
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

// syncWriter serialises writes: clones report from several goroutines at once.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
