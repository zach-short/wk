package gate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	Pass = "pass"
	Fail = "fail"
	Skip = "skip"
)

const tailLines = 20

type Gate struct {
	Name, Dir     string
	Run, NeedsEnv []string
	Timeout       time.Duration
	AfterFunc     func(time.Duration, func()) Timer
}

type Timer interface{ Stop() bool }

type Result struct {
	Name, Status, Reason string
	Output               []byte
	Seconds              float64
}

func Run(root string, gates []Gate, env map[string]string, caches []string, log io.Writer) ([]Result, error) {
	cacheEnv, err := freshCaches(caches)
	defer removeCaches(cacheEnv, log)
	if err != nil {
		return nil, err
	}
	return runAll(root, gates, environ(env, cacheEnv), log)
}

func runAll(root string, gates []Gate, env []string, log io.Writer) ([]Result, error) {
	var results []Result
	for _, g := range gates {
		r, err := runOne(root, g, env)
		if err != nil {
			return results, err
		}
		echo(log, r)
		results = append(results, r)
		if r.Status == Fail {
			break
		}
	}
	return results, nil
}

func runOne(root string, g Gate, env []string) (Result, error) {
	if v, ok := unmet(g, env); ok {
		return Result{Name: g.Name, Status: Skip, Reason: v + " is unset"}, nil
	}
	if len(g.Run) == 0 {
		return Result{}, fmt.Errorf("gate %s has no command", g.Name)
	}
	return execute(root, g, env)
}

func Skips(g Gate, env map[string]string) bool {
	_, ok := unmet(g, environ(env, nil))
	return ok
}

func unmet(g Gate, env []string) (string, bool) {
	for _, v := range g.NeedsEnv {
		if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, v+"=") }) {
			return v, true
		}
	}
	return "", false
}

const pipeGrace = 2 * time.Second

func execute(root string, g Gate, env []string) (Result, error) {
	var out bytes.Buffer
	cmd := exec.Command(g.Run[0], g.Run[1:]...)
	cmd.Dir = filepath.Join(root, filepath.FromSlash(g.Dir))
	cmd.Env, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = env, &out, &out, pipeGrace
	start := time.Now()
	timedOut, err := runFor(cmd, g.Timeout, g.AfterFunc)
	r := Result{Name: g.Name, Status: Pass, Output: out.Bytes(), Seconds: time.Since(start).Seconds()}
	var exit *exec.ExitError
	switch {
	case timedOut:
		r.Status, r.Reason = Fail, fmt.Sprintf("timed out after %gs", g.Timeout.Seconds())
	case errors.As(err, &exit):
		r.Status, r.Reason = Fail, exit.Error()
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return Result{}, fmt.Errorf("gate %s: %w", g.Name, err)
	}
	return r, nil
}

func runFor(cmd *exec.Cmd, limit time.Duration, after func(time.Duration, func()) Timer) (timedOut bool, err error) {
	if limit <= 0 {
		return false, cmd.Run()
	}
	if after == nil {
		after = func(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	timer := after(limit, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	err = cmd.Wait()
	return !timer.Stop() && killed(cmd.ProcessState), err
}

func killed(ps *os.ProcessState) bool {
	ws, ok := ps.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled()
}

func freshCaches(vars []string) ([][2]string, error) {
	var made [][2]string
	for _, v := range vars {
		dir, err := os.MkdirTemp("", "wk-gate-"+v+"-")
		if err != nil {
			return made, fmt.Errorf("fresh cache for %s: %w", v, err)
		}
		made = append(made, [2]string{v, dir})
	}
	return made, nil
}

func removeCaches(caches [][2]string, log io.Writer) {
	for _, c := range caches {
		if err := os.RemoveAll(c[1]); err != nil {
			_, _ = fmt.Fprintf(log, "gate: could not remove the %s cache: %v\n", c[0], err)
		}
	}
}

func environ(env map[string]string, caches [][2]string) []string {
	out := os.Environ()
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	for _, c := range caches {
		out = append(out, c[0]+"="+c[1])
	}
	return out
}

func echo(log io.Writer, r Result) {
	head := fmt.Sprintf("gate %s: %s", r.Name, r.Status)
	if r.Reason != "" {
		head += ", " + r.Reason
	}
	_, _ = fmt.Fprintf(log, "%s (%.1fs)\n", head, r.Seconds)
	for _, line := range tail(r.Output, tailLines) {
		_, _ = fmt.Fprintf(log, "  %s\n", line)
	}
}

func Tail(out []byte) []string { return tail(out, tailLines) }

func tail(out []byte, n int) []string {
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
