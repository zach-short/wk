package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

const retiredNotice = "retired keys do nothing and can be deleted"

func oldConfig(t *testing.T) (testrepo.Fixture, string) {
	t.Helper()
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	path := filepath.Join(f.Home, "demo.toml")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, "\n[new]\nmax_seconds_cold = 10.0\nburst_size = 10\n"...)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return f, path
}

func TestConfigShowNamesRetiredKeysOnStderrOnly(t *testing.T) {
	f, path := oldConfig(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "config", "show"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	want := "wk: " + path + ": " + retiredNotice + ": new.burst_size, new.max_seconds_cold\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want exactly %q", stderr.String(), want)
	}
	for _, absent := range []string{retiredNotice, "burst_size", "max_seconds_cold"} {
		if strings.Contains(stdout.String(), absent) {
			t.Errorf("stdout holds %q:\n%s", absent, stdout.String())
		}
	}
}

func TestNewAndTheHooksSayNothingOfRetiredKeys(t *testing.T) {
	f, _ := oldConfig(t)
	agent := filepath.Join(f.Repo, ".claude/worktrees/agent-old")
	edit := `{"cwd":"` + f.Repo + `","tool_name":"Bash","tool_input":{"command":"ls"}}`
	for _, call := range []struct {
		args  []string
		stdin string
		out   string
	}{
		{args: []string{"new", "12"}, out: filepath.Join(f.Repo, ".claude/worktrees/wk-12") + "\n"},
		{args: []string{"hook", "worktree-create"}, stdin: `{"cwd":"` + f.Repo + `","name":"agent-old"}`, out: agent + "\n"},
		{args: []string{"hook", "pre-tool-use"}, stdin: edit},
		{args: []string{"hook", "lease", "--repo", f.Repo}, stdin: `{"cwd":"` + f.Repo + `","tool_name":"Edit","tool_input":{"file_path":"README.md"}}`},
		{args: []string{"hook", "subagent-stop"}, stdin: `{"cwd":"` + agent + `"}`},
		{args: []string{"hook", "worktree-remove"}, stdin: `{"worktree_path":"` + agent + `"}`},
	} {
		t.Run(strings.Join(call.args, " "), func(t *testing.T) {
			feed(t, call.stdin)
			var stdout, stderr bytes.Buffer
			args := call.args
			if args[0] == "new" {
				args = append([]string{"--repo", f.Repo}, args...)
			}
			if code := run(args, &stdout, &stderr); code != exitOK {
				t.Fatalf("exit %d\n%s", code, stderr.String())
			}
			if stdout.String() != call.out {
				t.Errorf("stdout = %q, want %q", stdout.String(), call.out)
			}
			if strings.Contains(stderr.String(), retiredNotice) {
				t.Errorf("stderr holds the notice:\n%s", stderr.String())
			}
		})
	}
}
