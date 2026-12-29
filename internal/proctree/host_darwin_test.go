package proctree

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestSystemShowsATracedProcessAndItsOwnEnvironment(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Ptrace: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	table, err := System{}.Processes()
	if err != nil {
		t.Fatal(err)
	}
	rows := byPID(table)
	if !rows[cmd.Process.Pid].Traced || rows[os.Getpid()].Traced {
		t.Fatalf("traced: child %v, the test %v", rows[cmd.Process.Pid].Traced, rows[os.Getpid()].Traced)
	}
	if env, err := (System{}).Environ(os.Getpid()); err != nil || len(env) == 0 {
		t.Fatalf("environment of the test: %d entries, %v", len(env), err)
	}
}
