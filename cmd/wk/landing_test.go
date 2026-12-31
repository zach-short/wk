package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestSubmitPrintsOnlyTheIDAndLandParsesItsFlags(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	cfg := filepath.Join(f.Home, "demo.toml")
	data, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, append(data, "\n[landing]\nenabled = true\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(f.Root, "ws")
	f.Git(t, "worktree", "add", "--quiet", "-b", "ws", ws)
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", ws, "submit", "-m", "Change The Readme", "--row", "7"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("submit: exit %d\n%s", code, stderr.String())
	}
	id := strings.TrimSuffix(stdout.String(), "\n")
	if len(id) != 12 || strings.Contains(id, "\n") {
		t.Fatalf("stdout = %q; want the id alone", stdout.String())
	}
	if !strings.Contains(stderr.String(), "wk: includes README.md") {
		t.Fatalf("stderr lacks the included paths:\n%s", stderr.String())
	}
	stdout.Reset()
	for _, args := range [][]string{{"land", "--loop"}, {"status"}, {"land"}} {
		if code := run(append([]string{"--repo", f.Repo}, args...), &stdout, &stderr); code != exitOK {
			t.Fatalf("%v: exit %d\n%s", args, code, stderr.String())
		}
	}
	for _, want := range []string{"landed " + id, id + "  landed", "row 7: change the readme", "fast-forward possible: wk land --apply --expect "} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout.String())
		}
	}
	for _, args := range [][]string{
		{"submit"}, {"submit", "-m"}, {"submit", "-m", "--row"}, {"submit", "x"},
		{"land", "--apply"}, {"land", "--apply", "--expect"}, {"land", "--apply", "--expect", "-x"}, {"land", "--go"}, {"sync", "now"},
	} {
		if code := run(append([]string{"--repo", ws}, args...), &stdout, &stderr); code != exitUsage {
			t.Errorf("%v: exit %d; want usage", args, code)
		}
	}
}

func TestLandEndsWithTheStatusOfTheSignalThatStoppedAGate(t *testing.T) {
	for name, want := range map[string]int{"INT": 130, "TERM": 143} {
		t.Run(name, func(t *testing.T) {
			f := testrepo.New(t)
			t.Setenv("WK_HOME", f.Home)
			cfg := filepath.Join(f.Home, "demo.toml")
			data, err := os.ReadFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			gates := "\n[landing]\nenabled = true\n\n[[gates.run]]\nname = \"unit\"\nrun = [\"sh\", \"-c\", \"kill -" + name + " $PPID; exec sleep 20\"]\n"
			if err := os.WriteFile(cfg, append(data, gates...), 0o644); err != nil {
				t.Fatal(err)
			}
			ws := filepath.Join(f.Root, "ws")
			f.Git(t, "worktree", "add", "--quiet", "-b", "ws", ws)
			if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := run([]string{"--repo", ws, "submit", "-m", "change the readme", "--row", "7"}, &stdout, &stderr); code != exitOK {
				t.Fatalf("submit: exit %d\n%s", code, stderr.String())
			}
			id := strings.TrimSpace(stdout.String())

			if code := run([]string{"--repo", f.Repo, "land", "--loop"}, &stdout, &stderr); code != want {
				t.Errorf("land --loop: exit %d; want %d\n%s", code, want, stderr.String())
			}

			stdout.Reset()
			if code := run([]string{"--repo", f.Repo, "status"}, &stdout, &stderr); code != exitOK {
				t.Fatalf("status: exit %d\n%s", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), id+"  submitted") {
				t.Errorf("the changeset does not wait for the next pass:\n%s", stdout.String())
			}
		})
	}
}
