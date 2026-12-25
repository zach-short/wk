package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/wk"
)

func (f *initFixture) register(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, log bytes.Buffer
	code = run(append([]string{"--repo", f.Repo, "register"}, args...), &out, &log)
	return code, out.String(), log.String()
}

func tree(t *testing.T, roots ...string) string {
	t.Helper()
	var b strings.Builder
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				b.WriteString(path + "/\n")
				return nil
			}
			content, err := os.ReadFile(path)
			b.WriteString(path + " " + string(content) + "\n")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func TestRegisterNamesMissingStepsAndChangesNothing(t *testing.T) {
	f := newInitFixture(t)
	if err := os.Remove(f.config); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.Root, f.Home, os.Getenv("HOME"))
	code, stdout, stderr := f.register(t)
	if code != exitOK || stdout != "missing: config, template, hooks, schedule\n" {
		t.Fatalf("exit %d, stdout %q\n%s", code, stdout, stderr)
	}
	if after := tree(t, f.Root, f.Home, os.Getenv("HOME")); after != before {
		t.Errorf("the dry run changed files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(f.launchctl) != 0 {
		t.Errorf("launchctl calls = %q", f.launchctl)
	}
}

func TestRegisterApplyRunsOnlyTheMissingSteps(t *testing.T) {
	f := newInitFixture(t)
	code, stdout, stderr := f.register(t, "--apply")
	if code != exitOK || stdout != "" {
		t.Fatalf("exit %d, stdout %q\n%s", code, stdout, stderr)
	}
	if strings.Contains(stderr, "wk register: config: ") || !strings.Contains(stderr, "wk register: schedule: ") {
		t.Errorf("want every step but the config:\n%s", stderr)
	}
	for _, args := range [][]string{nil, {"--apply"}} {
		if code, stdout, stderr := f.register(t, args...); code != exitOK || stdout != "nothing is missing\n" {
			t.Fatalf("%v: exit %d, stdout %q\n%s", args, code, stdout, stderr)
		}
	}
	if err := os.Remove(f.settings()); err != nil {
		t.Fatal(err)
	}
	if _, stdout, _ := f.register(t); stdout != "missing: hooks\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	code, _, stderr = f.register(t, "--apply")
	if code != exitOK || !strings.Contains(stderr, "wk register: hooks: ") || strings.Contains(stderr, "wk register: template: ") || strings.Contains(stderr, "wk register: schedule: ") {
		t.Fatalf("exit %d, want only the hooks step:\n%s", code, stderr)
	}
	if got := strings.Join(f.launchctl, " "); got != "bootout bootstrap" {
		t.Errorf("launchctl calls = %q, want one load", got)
	}
}

func TestRegisterAndInitRefuseAJobOfAnotherHome(t *testing.T) {
	f := newInitFixture(t)
	agents := filepath.Dir(f.plist)
	launchd = func() (wk.Launchd, error) {
		return wk.Launchd{AgentsDir: agents, Domain: "gui/0",
			Control: func(...string) error { t.Fatal("launchctl was asked to change state"); return nil },
			Print: func(string) (string, error) {
				return "\tenvironment = {\n\t\tWK_HOME => /another/.wk\n\t}\n", nil
			}}, nil
	}
	code, _, stderr := f.run(t)
	if code != exitError || !strings.Contains(stderr, "stopped at the schedule step: ") || !strings.Contains(stderr, "/another/.wk") {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if _, stdout, _ := f.register(t); stdout != "missing: schedule\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	if _, err := os.Stat(f.plist); !os.IsNotExist(err) {
		t.Fatalf("the plist was written: %v", err)
	}
}

func TestRegisterRefusesOtherArguments(t *testing.T) {
	isolated(t)
	for _, args := range [][]string{{"--yes"}, {"--apply", "--apply"}, {"demo"}} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"register"}, args...), &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "unexpected arguments to wk register") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}
