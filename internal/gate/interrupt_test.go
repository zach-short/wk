package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	planVar      = "WK_GATE_INTERRUPT_PLAN"
	cacheVar     = "WK_GATE_INTERRUPT_CACHE"
	helperWithin = 30 * time.Second

	block     = `exec sleep 60`
	keepAlive = `i=0; while [ $i -lt 600 ]; do sleep 0.1; i=$((i+1)); done`
)

type plannedGate struct {
	Name, Script  string
	Limit         time.Duration
	SignalAtStart bool
}

type plan struct {
	Dir          string
	Runs         [][]plannedGate
	Together     bool
	SignalAtEcho bool
	StayAfter    bool
}

type outcome struct {
	Results     []Result
	Err, Log    string
	Interrupted *InterruptError
}

func announce(name string) string {
	return `echo $$ > "$D/` + name + `.new"; mv "$D/` + name + `.new" "$D/` + name + `"; `
}

func announceBackground(name string) string {
	return `echo $! > "$D/` + name + `.new"; mv "$D/` + name + `.new" "$D/` + name + `"; `
}

func TestInterruptHelper(t *testing.T) {
	path := os.Getenv(planVar)
	if path == "" {
		t.Skip("runs only as the helper process of the interrupt tests")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	outcomes := make([]outcome, len(p.Runs))
	var running sync.WaitGroup
	for i, gates := range p.Runs {
		running.Add(1)
		run := func() {
			defer running.Done()
			outcomes[i] = p.run(gates)
		}
		if p.Together {
			go run()
		} else {
			run()
		}
	}
	running.Wait()
	if data, err = json.Marshal(outcomes); err != nil {
		t.Fatal(err)
	}
	publish(t, filepath.Join(p.Dir, "outcomes"), data)
	if p.StayAfter {
		time.Sleep(helperWithin)
	}
}

func (p plan) run(planned []plannedGate) outcome {
	var gates []Gate
	for _, g := range planned {
		made := Gate{Name: g.Name, Run: []string{"sh", "-c", g.Script}, Timeout: g.Limit}
		if g.SignalAtStart {
			made.AfterFunc = func(d time.Duration, f func()) Timer {
				signalSelf()
				return time.AfterFunc(d, f)
			}
		}
		gates = append(gates, made)
	}
	log := &signalingLog{armed: p.SignalAtEcho}
	results, err := Run(p.Dir, gates, map[string]string{"D": p.Dir}, []string{cacheVar}, log)
	out := outcome{Results: results, Log: log.text.String()}
	if err != nil {
		out.Err = err.Error()
		errors.As(err, &out.Interrupted)
	}
	return out
}

type signalingLog struct {
	text  strings.Builder
	armed bool
}

func (l *signalingLog) Write(p []byte) (int, error) {
	if l.armed {
		l.armed = false
		signalSelf()
	}
	return l.text.Write(p)
}

// signalSelf returns once every channel that catches SIGTERM has it: Stop
// waits for a delivery that has begun.
func signalSelf() {
	seen := make(chan os.Signal, 1)
	signal.Notify(seen, syscall.SIGTERM)
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	<-seen
	signal.Stop(seen)
}

func publish(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path+".new", data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

type helper struct {
	t        *testing.T
	dir, tmp string
	cmd      *exec.Cmd
	output   bytes.Buffer
	waited   chan error
}

func startHelper(t *testing.T, p plan, prefix ...string) *helper {
	t.Helper()
	h := &helper{t: t, dir: t.TempDir(), tmp: t.TempDir(), waited: make(chan error, 1)}
	p.Dir = h.dir
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	publish(t, filepath.Join(h.dir, "plan"), data)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := append(prefix, self, "-test.run=^TestInterruptHelper$", "-test.count=1")
	h.cmd = exec.Command(args[0], args[1:]...)
	h.cmd.Env = append(os.Environ(), planVar+"="+filepath.Join(h.dir, "plan"), "TMPDIR="+h.tmp, "GORACE=atexit_sleep_ms=0")
	h.cmd.Stdout, h.cmd.Stderr, h.cmd.WaitDelay = &h.output, &h.output, time.Second
	h.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := h.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = h.cmd.Process.Kill()
	})
	return h
}

func (h *helper) send(sig syscall.Signal, toGroup bool) {
	h.t.Helper()
	pid := h.cmd.Process.Pid
	if toGroup {
		pid = -pid
	}
	if err := syscall.Kill(pid, sig); err != nil {
		h.t.Fatalf("send %s: %v", sig, err)
	}
}

func (h *helper) await(name string) string {
	h.t.Helper()
	path := filepath.Join(h.dir, name)
	for end := time.Now().Add(helperWithin); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	_ = h.cmd.Process.Kill()
	h.t.Fatalf("the helper did not write %s within %s", name, helperWithin)
	return ""
}

func (h *helper) awaitProcess(name string) int {
	h.t.Helper()
	pid, err := strconv.Atoi(h.await(name))
	if err != nil {
		h.t.Fatal(err)
	}
	identity := identify(pid)
	h.t.Cleanup(func() {
		if live := liveProcesses(h.t, pid); len(live) > 0 {
			h.t.Errorf("processes of the gate still run after wk ended: %q", live)
		}
		killIfSame(pid, identity)
	})
	return pid
}

func identify(pid int) string {
	out, _ := exec.Command("ps", "-o", "lstart=,command=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

func killIfSame(pid int, identity string) {
	if identity != "" && identify(pid) == identity {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func (h *helper) wait() error {
	h.t.Helper()
	go func() { h.waited <- h.cmd.Wait() }()
	select {
	case err := <-h.waited:
		return err
	case <-time.After(helperWithin):
		_ = h.cmd.Process.Kill()
		h.t.Fatalf("the helper still ran after %s", helperWithin)
		return nil
	}
}

func (h *helper) outcomes() []outcome {
	h.t.Helper()
	if err := h.wait(); err != nil {
		h.t.Fatalf("the helper ended with %v, want a return from Run; caches left: %q\n%s", err, h.caches(), h.output.String())
	}
	var got []outcome
	if err := json.Unmarshal([]byte(h.await("outcomes")), &got); err != nil {
		h.t.Fatal(err)
	}
	if left := h.caches(); len(left) > 0 {
		h.t.Errorf("caches left: %q", left)
	}
	return got
}

func (h *helper) caches() []string {
	h.t.Helper()
	found, err := filepath.Glob(filepath.Join(h.tmp, "wk-gate-*"))
	if err != nil {
		h.t.Fatal(err)
	}
	return found
}

func (h *helper) assertNotRun(marker string) {
	h.t.Helper()
	if _, err := os.Stat(filepath.Join(h.dir, marker)); !os.IsNotExist(err) {
		h.t.Errorf("a gate after the interrupt ran: %s exists", marker)
	}
}

func assertInterrupted(t *testing.T, got outcome, gate string, sig syscall.Signal, before ...string) {
	t.Helper()
	if got.Interrupted == nil || got.Interrupted.Gate != gate || got.Interrupted.Signal != sig {
		t.Errorf("error = %q (%+v), want an interrupt of %s by %s", got.Err, got.Interrupted, gate, sig)
	}
	if !strings.Contains(got.Err, gate) || !strings.Contains(got.Err, sig.String()) {
		t.Errorf("error = %q, want it to name %s and %s", got.Err, gate, sig)
	}
	var names []string
	for _, r := range got.Results {
		names = append(names, r.Name)
		if r.Status != Pass {
			t.Errorf("result = %+v, want only passes before the interrupt", r)
		}
	}
	if strings.Join(names, " ") != strings.Join(before, " ") {
		t.Errorf("results = %q, want %q", names, before)
	}
	if strings.Contains(got.Log, ": "+Fail) {
		t.Errorf("log = %q, want no fail", got.Log)
	}
}

func assertResult(t *testing.T, got outcome, status, reason string) {
	t.Helper()
	if got.Err != "" || len(got.Results) != 1 || got.Results[0].Status != status || got.Results[0].Reason != reason {
		t.Errorf("outcome = %+v, want one %s with reason %q", got, status, reason)
	}
}

func liveProcesses(t *testing.T, pidOrGroup int) []string {
	t.Helper()
	out, err := exec.Command("ps", "-A", "-o", "pid=,pgid=,stat=").Output()
	if err != nil {
		t.Fatal(err)
	}
	var live []string
	want := strconv.Itoa(pidOrGroup)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && (f[0] == want || f[1] == want) && !strings.HasPrefix(f[2], "Z") {
			live = append(live, line)
		}
	}
	return live
}

func awaitExited(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(helperWithin); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if state := strings.TrimSpace(string(out)); state == "" || state[0] == 'Z' {
			return
		}
	}
	t.Fatalf("process %d did not exit within %s", pid, helperWithin)
}

func forEachLimit(t *testing.T, test func(t *testing.T, limit time.Duration)) {
	for name, limit := range map[string]time.Duration{"no limit": 0, "limit": time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, limit)
		})
	}
}

func TestInterruptStopsTheGate(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		for target, toGroup := range map[string]bool{"wk alone": false, "group": true} {
			t.Run(sig.String()+" to "+target, func(t *testing.T) {
				forEachLimit(t, func(t *testing.T, limit time.Duration) {
					h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "slow", Script: announce("ready") + block, Limit: limit}}}})
					h.awaitProcess("ready")
					if made := h.caches(); len(made) != 1 {
						t.Errorf("caches while the gate runs = %q, want one", made)
					}
					h.send(sig, toGroup)
					assertInterrupted(t, h.outcomes()[0], "slow", sig)
				})
			})
		}
	}
}

func TestInterruptKillsAGateThatIgnoresTheSignal(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "deaf", Script: "trap '' TERM; " + announce("ready") + keepAlive, Limit: limit}}}})
		h.awaitProcess("ready")
		h.send(syscall.SIGTERM, false)
		assertInterrupted(t, h.outcomes()[0], "deaf", syscall.SIGTERM)
	})
}

func TestInterruptReachesTheGateOnce(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		script := `trap 'echo hit >> "$D/hits"' INT; ` + announce("ready") + keepAlive
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "counts", Script: script, Limit: limit}}}})
		h.awaitProcess("ready")
		h.send(syscall.SIGINT, true)
		assertInterrupted(t, h.outcomes()[0], "counts", syscall.SIGINT)
		if hits := h.await("hits"); hits != "hit" {
			t.Errorf("the gate saw %q, want one hit", hits)
		}
	})
}

func TestInterruptStopsGrandchildren(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		script := `sleep 60 >/dev/null 2>&1 & ` + announceBackground("plain") +
			`(trap '' TERM; : > "$D/armed"; ` + keepAlive + `) >/dev/null 2>&1 & ` + announceBackground("deaf") +
			announce("ready") + block
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "parent", Script: script, Limit: limit}}}})
		h.awaitProcess("ready")
		h.awaitProcess("plain")
		h.awaitProcess("deaf")
		h.await("armed")
		h.send(syscall.SIGTERM, false)
		assertInterrupted(t, h.outcomes()[0], "parent", syscall.SIGTERM)
	})
}

func TestInterruptAfterTheLeaderExitedStopsItsChild(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		script := `sleep 60 & ` + announceBackground("child") + announce("ready") + `exit 0`
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "left", Script: script, Limit: limit}}}})
		h.awaitProcess("child")
		awaitExited(t, h.awaitProcess("ready"))
		h.send(syscall.SIGTERM, false)
		assertInterrupted(t, h.outcomes()[0], "left", syscall.SIGTERM)
	})
}

func TestInterruptIgnoredHangupLetsTheGateFinish(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		script := announce("ready") + `i=0; while [ ! -e "$D/go" ] && [ $i -lt 600 ]; do sleep 0.1; i=$((i+1)); done; test -e "$D/go"`
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "nohup", Script: script, Limit: limit}}}},
			"sh", "-c", `trap '' HUP; exec "$0" "$@"`)
		h.awaitProcess("ready")
		h.send(syscall.SIGHUP, true)
		publish(t, filepath.Join(h.dir, "go"), nil)
		assertResult(t, h.outcomes()[0], Pass, "")
	})
}

func TestInterruptKeepsEarlierResultsAndLaterRunsWork(t *testing.T) {
	h := startHelper(t, plan{Runs: [][]plannedGate{
		{
			{Name: "first", Script: `test -d "$` + cacheVar + `"`},
			{Name: "second", Script: announce("ready") + block},
			{Name: "third", Script: `: > "$D/third"`},
		},
		{{Name: "passes", Script: "true"}},
		{{Name: "fails", Script: "exit 3"}},
		{{Name: "hangs", Script: block, Limit: 300 * time.Millisecond}},
		{{Name: "kills itself", Script: "kill -TERM $$"}},
	}})
	h.awaitProcess("ready")
	h.send(syscall.SIGTERM, false)
	got := h.outcomes()
	assertInterrupted(t, got[0], "second", syscall.SIGTERM, "first")
	h.assertNotRun("third")
	assertResult(t, got[1], Pass, "")
	assertResult(t, got[2], Fail, "exit status 3")
	assertResult(t, got[3], Fail, "timed out after 0.3s")
	assertResult(t, got[4], Fail, "signal: terminated")
}

func TestInterruptBetweenGatesStartsNoOther(t *testing.T) {
	h := startHelper(t, plan{SignalAtEcho: true, Runs: [][]plannedGate{{
		{Name: "done", Script: "true"},
		{Name: "next", Script: `: > "$D/next"`},
	}}})
	assertInterrupted(t, h.outcomes()[0], "next", syscall.SIGTERM, "done")
	h.assertNotRun("next")
}

func TestInterruptAfterTheLastGateIsReported(t *testing.T) {
	h := startHelper(t, plan{SignalAtEcho: true, Runs: [][]plannedGate{{{Name: "last", Script: "true"}}}})
	assertInterrupted(t, h.outcomes()[0], "last", syscall.SIGTERM, "last")
}

func TestInterruptRightAfterTheStartStopsTheGate(t *testing.T) {
	h := startHelper(t, plan{Runs: [][]plannedGate{{
		{Name: "new", Script: `sleep 5; : > "$D/finished"`, Limit: time.Minute, SignalAtStart: true},
	}}})
	assertInterrupted(t, h.outcomes()[0], "new", syscall.SIGTERM)
	h.assertNotRun("finished")
}

func TestInterruptStopsConcurrentRuns(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		h := startHelper(t, plan{Together: true, Runs: [][]plannedGate{
			{{Name: "left", Script: announce("left") + block, Limit: limit}},
			{{Name: "right", Script: announce("right") + block, Limit: limit}},
		}})
		h.awaitProcess("left")
		h.awaitProcess("right")
		h.send(syscall.SIGTERM, false)
		got := h.outcomes()
		assertInterrupted(t, got[0], "left", syscall.SIGTERM)
		assertInterrupted(t, got[1], "right", syscall.SIGTERM)
	})
}

func TestInterruptHandlingEndsWithRun(t *testing.T) {
	h := startHelper(t, plan{StayAfter: true, Runs: [][]plannedGate{{{Name: "quick", Script: "true"}}}})
	h.await("outcomes")
	h.send(syscall.SIGTERM, false)
	var exit *exec.ExitError
	if err := h.wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Errorf("the helper ended with %v after Run returned, want death by SIGTERM", err)
	}
}

func TestInterruptGateReadsNoInput(t *testing.T) {
	forEachLimit(t, func(t *testing.T, limit time.Duration) {
		h := startHelper(t, plan{Runs: [][]plannedGate{{{Name: "reads", Script: "cat", Limit: limit}}}})
		assertResult(t, h.outcomes()[0], Pass, "")
	})
}

type lateTimer struct{ fire func() }

func (l lateTimer) Stop() bool {
	l.fire()
	return false
}

func TestInterruptLateLimitSignalsNoGroupAfterTheWait(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child")
	g := Gate{
		Name:      "late",
		Run:       []string{"sh", "-c", `sleep 60 >/dev/null 2>&1 & echo $! > "$0"`, pidFile},
		Timeout:   time.Minute,
		AfterFunc: func(_ time.Duration, f func()) Timer { return lateTimer{f} },
	}
	res, err := Run(t.TempDir(), []Gate{g}, nil, nil, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Status != Pass {
		t.Errorf("results = %+v, want one pass", res)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	identity := identify(pid)
	t.Cleanup(func() { killIfSame(pid, identity) })
	if live := liveProcesses(t, pid); len(live) != 1 {
		t.Errorf("live = %q, want the child untouched: its group leader was already waited for", live)
	}
}
