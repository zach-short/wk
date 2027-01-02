package proctree

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestParseStatReadsANameWithParenthesesAndSpaces(t *testing.T) {
	stat := "42 (a) b (c) Z 7 42 42 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 250 0 0"
	p, err := parseStat([]byte(stat), time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	want := Process{PID: 42, PPID: 7, Name: "a) b (c", Zombie: true, Start: time.Unix(1002, 500_000_000)}
	if p != want {
		t.Fatalf("got %+v, want %+v", p, want)
	}
	for _, cut := range []string{"", "42 (x", "42 (x) S 7"} {
		if _, err := parseStat([]byte(cut), time.Time{}); err == nil {
			t.Errorf("parsed %q", cut)
		}
	}
}

func TestSystemShowsAChildItsParentAndItsEnvironment(t *testing.T) {
	before := time.Now()
	cmd := exec.Command("sleep", "30")
	cmd.Env = append(os.Environ(), MarkEnv+"=m1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	table, err := System{}.Processes()
	if err != nil {
		t.Fatal(err)
	}
	child := byPID(table)[pid]
	if child.PPID != os.Getpid() || child.UID != os.Getuid() || child.Name != "sleep" || child.Zombie {
		t.Fatalf("child %+v", child)
	}
	if early := before.Sub(child.Start); early < -time.Second || early > 2*time.Second {
		t.Fatalf("the child started at %s, want about %s", child.Start, before)
	}
	if again, ok := Find(pid); !ok || !again.same(child) {
		t.Fatalf("read again: %+v, found %v; want %+v", again, ok, child)
	}
	if env, err := (System{}).Environ(pid); err != nil || !HasMark(env, "m1") || !slices.Contains(env, MarkEnv+"=m1") {
		t.Fatalf("environment %q, %v", env, err)
	}
	if session, err := (System{}).Session(pid); err != nil || session != pid {
		t.Fatalf("session %d, %v; want %d", session, err, pid)
	}
	if err := (System{}).Signal(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if p, ok := Find(pid); ok && p.Zombie {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the killed child does not show as a zombie")
		}
	}
	_ = cmd.Wait()
	if p, ok := Find(pid); ok {
		t.Fatalf("found %+v after the wait", p)
	}
}

func TestATracedChildKeepsItsParent(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Ptrace: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	if p, ok := Find(cmd.Process.Pid); !ok || p.Traced || p.PPID != os.Getpid() {
		t.Fatalf("traced child %+v, found %v", p, ok)
	}
}
