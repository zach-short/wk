package gate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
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

type InterruptError struct {
	Gate   string
	Signal syscall.Signal
}

func (e *InterruptError) Error() string {
	return fmt.Sprintf("gate %s: interrupted by signal: %s", e.Gate, e.Signal)
}

func Run(root string, gates []Gate, env map[string]string, caches []string, log io.Writer) ([]Result, error) {
	signals := catchSignals()
	defer signal.Stop(signals)
	results, err := runInFreshCaches(root, gates, env, caches, log, signals)
	signal.Stop(signals)
	return results, withLateSignal(err, signals, lastGate(gates, results))
}

func runInFreshCaches(root string, gates []Gate, env map[string]string, caches []string, log io.Writer, signals <-chan os.Signal) ([]Result, error) {
	cacheEnv, err := freshCaches(caches)
	defer removeCaches(cacheEnv, log)
	if err != nil {
		return nil, err
	}
	return runAll(root, gates, environ(env, cacheEnv), log, signals)
}

func runAll(root string, gates []Gate, env []string, log io.Writer, signals <-chan os.Signal) ([]Result, error) {
	var results []Result
	for _, g := range gates {
		if sig := pendingSignal(signals); sig != nil {
			return results, interruptedBy(sig, g.Name)
		}
		r, err := runOne(root, g, env, signals)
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

func catchSignals() chan os.Signal {
	var wanted []os.Signal
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(sig) {
			wanted = append(wanted, sig)
		}
	}
	signals := make(chan os.Signal, 1)
	// Notify without a signal would catch every signal.
	if len(wanted) > 0 {
		signal.Notify(signals, wanted...)
	}
	return signals
}

func pendingSignal(signals <-chan os.Signal) os.Signal {
	select {
	case sig := <-signals:
		return sig
	default:
		return nil
	}
}

func signalWithin(signals <-chan os.Signal, d time.Duration) os.Signal {
	select {
	case sig := <-signals:
		return sig
	case <-time.After(d):
		return pendingSignal(signals)
	}
}

func interruptedBy(sig os.Signal, gate string) *InterruptError {
	return &InterruptError{Gate: gate, Signal: sig.(syscall.Signal)}
}

func withLateSignal(err error, signals <-chan os.Signal, gate string) error {
	sig := pendingSignal(signals)
	var earlier *InterruptError
	if sig == nil || errors.As(err, &earlier) {
		return err
	}
	return errors.Join(interruptedBy(sig, gate), err)
}

func lastGate(gates []Gate, results []Result) string {
	switch {
	case len(results) > 0:
		return results[len(results)-1].Name
	case len(gates) > 0:
		return gates[0].Name
	}
	return ""
}

func runOne(root string, g Gate, env []string, signals <-chan os.Signal) (Result, error) {
	if v, ok := unmet(g, env); ok {
		return Result{Name: g.Name, Status: Skip, Reason: v + " is unset"}, nil
	}
	if len(g.Run) == 0 {
		return Result{}, fmt.Errorf("gate %s has no command", g.Name)
	}
	return execute(root, g, env, signals)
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

const (
	pipeGrace    = 2 * time.Second
	stopGrace    = 2 * time.Second
	signalSettle = 20 * time.Millisecond
	groupPoll    = 20 * time.Millisecond
)

func execute(root string, g Gate, env []string, signals <-chan os.Signal) (Result, error) {
	var out bytes.Buffer
	cmd := exec.Command(g.Run[0], g.Run[1:]...)
	cmd.Dir = filepath.Join(root, filepath.FromSlash(g.Dir))
	cmd.Env = env
	start := time.Now()
	timedOut, err := runInGroup(cmd, g, &out, signals)
	r := Result{Name: g.Name, Status: Pass, Output: out.Bytes(), Seconds: time.Since(start).Seconds()}
	var exit *exec.ExitError
	var interrupt *InterruptError
	switch {
	case errors.As(err, &interrupt):
		return Result{}, err
	case timedOut:
		r.Status, r.Reason = Fail, fmt.Sprintf("timed out after %gs", g.Timeout.Seconds())
	case errors.As(err, &exit):
		r.Status, r.Reason = Fail, exit.Error()
	case err != nil:
		return Result{}, fmt.Errorf("gate %s: %w", g.Name, err)
	}
	return r, nil
}

func runInGroup(cmd *exec.Cmd, g Gate, out *bytes.Buffer, signals <-chan os.Signal) (timedOut bool, err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return false, err
	}
	group := &processGroup{id: cmd.Process.Pid}
	limitPassed := group.killAfter(g.Timeout, g.AfterFunc)
	exited, copied := watchExit(cmd.Process.Pid), copyOutput(out, pipe)
	sig := awaitGate(exited, copied.done, signals)
	if sig != nil {
		group.stop(sig.(syscall.Signal), exited)
	}
	group.release()
	err = cmd.Wait()
	<-copied.done
	timedOut = limitPassed() && killed(cmd.ProcessState)
	switch {
	case sig != nil:
		return false, interruptedBy(sig, g.Name)
	case err == nil && !errors.Is(copied.err, os.ErrClosed):
		err = copied.err
	}
	return timedOut, err
}

func awaitGate(exited <-chan bool, copied <-chan struct{}, signals <-chan os.Signal) os.Signal {
	var bySignal bool
	select {
	case sig := <-signals:
		return sig
	case bySignal = <-exited:
	}
	select {
	case sig := <-signals:
		return sig
	case <-copied:
	case <-time.After(pipeGrace):
	}
	// One sender can signal the gate and wk together, the gate first.
	if bySignal {
		return signalWithin(signals, signalSettle)
	}
	return pendingSignal(signals)
}

type outputCopy struct {
	done chan struct{}
	err  error
}

func copyOutput(out *bytes.Buffer, pipe io.Reader) *outputCopy {
	c := &outputCopy{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		_, c.err = io.Copy(out, pipe)
	}()
	return c
}

// processGroup is signaled only until release. Its leader is not waited for
// before that, so the number cannot pass to another process.
type processGroup struct {
	id       int
	mu       sync.Mutex
	released bool
}

func (p *processGroup) signal(sig syscall.Signal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.released {
		_ = syscall.Kill(-p.id, sig)
	}
}

func (p *processGroup) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.released = true
}

func (p *processGroup) killAfter(limit time.Duration, after func(time.Duration, func()) Timer) (passed func() bool) {
	if limit <= 0 {
		return func() bool { return false }
	}
	if after == nil {
		after = func(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }
	}
	timer := after(limit, func() { p.signal(syscall.SIGKILL) })
	return func() bool { return !timer.Stop() }
}

func (p *processGroup) stop(sig syscall.Signal, exited <-chan bool) {
	p.signal(sig)
	p.awaitEmpty(exited)
	p.signal(syscall.SIGKILL)
	<-exited
	for end := time.Now().Add(stopGrace); hasLiveMember(p.id) && time.Now().Before(end); time.Sleep(groupPoll) {
		p.signal(syscall.SIGKILL)
	}
}

func (p *processGroup) awaitEmpty(exited <-chan bool) {
	end := time.Now().Add(stopGrace)
	select {
	case <-exited:
	case <-time.After(stopGrace):
		return
	}
	for hasLiveMember(p.id) && time.Now().Before(end) {
		time.Sleep(groupPoll)
	}
}

// hasLiveMember does not count the exited leader that is not waited for yet.
// Linux lets kill find that leader, other systems do not.
func hasLiveMember(group int) bool {
	if runtime.GOOS != "linux" {
		return syscall.Kill(-group, 0) == nil
	}
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	sawLeader := false
	for _, path := range stats {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		state, member := memberState(string(data), group)
		if member && state != "Z" && state != "X" {
			return true
		}
		sawLeader = sawLeader || member
	}
	return !sawLeader
}

func memberState(stat string, group int) (state string, member bool) {
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(fields) < 3 || fields[2] != strconv.Itoa(group) {
		return "", false
	}
	return fields[0], true
}

func watchExit(pid int) <-chan bool {
	exited := make(chan bool, 1)
	go func() {
		defer close(exited)
		exited <- awaitExit(pid)
	}()
	return exited
}

const (
	waitForPID   = 1
	childKilled  = 2
	childDumped  = 3
	childTrapped = 4
)

type childInfo struct {
	signo, errno, code int32
	_                  [29]int32
}

// awaitExit leaves the process to be waited for. Darwin also reports a
// stopped process here, so that report is asked for again.
func awaitExit(pid int) (bySignal bool) {
	for {
		var info childInfo
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, waitForPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		switch {
		case errno == syscall.EINTR:
		case errno == 0 && info.code >= childTrapped:
			time.Sleep(groupPoll)
		default:
			return errno == 0 && (info.code == childKilled || info.code == childDumped)
		}
	}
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
