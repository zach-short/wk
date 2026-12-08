package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/testrepo"
	"github.com/zach-short/wk/internal/wk"
)

func TestMain(m *testing.M) {
	testrepo.Isolate()
	// No test reaches the owner's launchd, not even to read it: a test that needs launchd
	// swaps in a recorder.
	launchd = func() (wk.Launchd, error) { return wk.Launchd{}, errors.New("no launchd in tests") }
	os.Exit(m.Run())
}

func TestGCDryRunReportsABrokenAgent(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	var targets []string
	printed := "gui/0/com.github.zach-short.wk.gc = {\n\tstate = not running\n\tlast exit code = 78: EX_CONFIG\n}\n"
	saved := launchd
	launchd = func() (wk.Launchd, error) {
		return wk.Launchd{Domain: "gui/0", Control: func(...string) error { t.Fatal("the dry run called launchctl to change state"); return nil },
			Print: func(target string) (string, error) { targets = append(targets, target); return printed, nil }}, nil
	}
	t.Cleanup(func() { launchd = saved })
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "gc"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	want := "gc agent com.github.zach-short.wk.gc: last exit code 78: EX_CONFIG, so scheduled gc is not running; fix: wk gc schedule install\n"
	if !strings.HasSuffix(stdout.String(), want) {
		t.Fatalf("stdout:\n%s\nwant it to end with %q", stdout.String(), want)
	}
	if len(targets) != 1 || targets[0] != "gui/0/com.github.zach-short.wk.gc" {
		t.Fatalf("launchctl print targets = %q", targets)
	}
}

func TestNewPrintsOnlyThePath(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "new", "12", "--sparse"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	want := filepath.Join(f.Repo, ".claude/worktrees/wk-12") + "\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want exactly %q", stdout.String(), want)
	}
	if !strings.Contains(stderr.String(), "wk: sparse checkout") {
		t.Fatalf("progress did not go to stderr:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "main-checkout") {
		t.Fatal("a copied secret reached stderr")
	}
}

func TestUsageAndRefusals(t *testing.T) {
	isolated(t)
	for name, tc := range map[string]struct {
		args []string
		code int
		want string
	}{
		"no args":       {nil, exitUsage, "usage:"},
		"unknown":       {[]string{"frobnicate"}, exitUsage, "usage:"},
		"new no row":    {[]string{"new"}, exitUsage, "needs a row"},
		"new two rows":  {[]string{"new", "1", "2"}, exitUsage, "unexpected argument"},
		"new bad flag":  {[]string{"new", "1", "--fat"}, exitUsage, "unexpected argument"},
		"new two modes": {[]string{"new", "1", "--full", "--sparse"}, exitUsage, "exclude each other"},
		"relative repo": {[]string{"--repo", "demo", "new", "1"}, exitUsage, "relative"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want nothing", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestRelativeWKHomeIsRefused(t *testing.T) {
	t.Setenv("WK_HOME", "rel")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", t.TempDir(), "template", "refresh"}, &stdout, &stderr); code != exitError {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "WK_HOME") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestGCDryRunPrintsAVerdictPerWorktree(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	f.Git(t, "worktree", "add", "--quiet", "-b", "worktree-x", filepath.Join(f.Repo, ".claude/worktrees/x"), "main")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "gc"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "kept                       .claude/worktrees/x") ||
		!strings.Contains(stdout.String(), "0 of 1 removable; dry run") {
		t.Fatalf("stdout:\n%s", stdout.String())
	}
}

func TestVizRefusesBadArguments(t *testing.T) {
	isolated(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"viz", "--port", "9"}, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "unexpected arguments to wk viz") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestHiveRefusesBadArguments(t *testing.T) {
	isolated(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"hive", "--every", "1s"}, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "unexpected arguments to wk hive") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

// The terminal view reads the dry-run report and nothing else: the worktree is still on disk
// after the read.
func TestHiveLoaderReadsTheDryRunReport(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	dir := filepath.Join(f.Repo, ".claude/worktrees/x")
	f.Git(t, "worktree", "add", "--quiet", "-b", "worktree-x", dir, "main")
	var stderr bytes.Buffer
	env, err := wk.Open(f.Home, f.Repo, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	r, err := hiveLoader(env)()
	if err != nil {
		t.Fatal(err)
	}
	if r.Base != "main" || len(r.Worktrees) != 1 || r.Worktrees[0].Path != ".claude/worktrees/x" {
		t.Fatalf("report = %+v", r)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the read touched the worktree: %v", err)
	}
}

func TestGCRefusals(t *testing.T) {
	isolated(t)
	for _, args := range [][]string{{"gc", "--force"}, {"gc", "schedule"}, {"gc", "--apply", "now"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "unexpected arguments to wk gc") {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}

// A test binary is a go-build binary, so the install refuses it, which is the refusal an agent
// pointed at a `go run` binary would hit. No launchctl call is made.
func TestScheduleInstallRefusesTheTestBinary(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	called := false
	saved := launchd
	launchd = func() (wk.Launchd, error) {
		return wk.Launchd{AgentsDir: filepath.Join(f.Root, "agents"), Domain: "gui/0", Control: func(...string) error { called = true; return nil }}, nil
	}
	t.Cleanup(func() { launchd = saved })
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "gc", "schedule", "install"}, &stdout, &stderr); code != exitError {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "go install ./cmd/wk") || called {
		t.Fatalf("stderr %q, launchctl called %v", stderr.String(), called)
	}
}

// A folder that is gone cannot be resolved by git, so uninstall finds it in the registry.
func TestScheduleUninstallTakesOutAGoneFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WK_HOME", home)
	gone := filepath.Join(home, "checkouts", "removed")
	for path, body := range map[string]string{
		filepath.Join(home, "removed", "scheduled"): gone + "\n",
		filepath.Join(home, "removed.toml"):         "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var calls []string
	saved := launchd
	launchd = func() (wk.Launchd, error) {
		return wk.Launchd{AgentsDir: filepath.Join(home, "agents"), Domain: "gui/0", Control: func(args ...string) error { calls = append(calls, strings.Join(args, " ")); return nil }}, nil
	}
	t.Cleanup(func() { launchd = saved })
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", gone, "gc", "schedule", "uninstall"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(home, "removed", "scheduled")); !os.IsNotExist(err) {
		t.Fatalf("the scheduled file stays: %v\n%s", err, stdout.String())
	}
	if _, err := os.Stat(filepath.Join(home, "removed.toml")); err != nil {
		t.Fatalf("uninstall touched the config: %v", err)
	}
	stderr.Reset()
	if code := run([]string{"--repo", filepath.Join(home, "never"), "gc", "schedule", "uninstall"}, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "no scheduled repository") {
		t.Fatalf("an unknown gone path: exit %d, stderr %q", code, stderr.String())
	}
}

func feed(t *testing.T, input string) {
	t.Helper()
	stdin = strings.NewReader(input)
	t.Cleanup(func() { stdin = os.Stdin })
}

func TestHookPrintsOnlyThePath(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	feed(t, `{"hook_event_name":"WorktreeCreate","name":"agent-0123456789abcdef0","cwd":"`+f.Repo+`"}`)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"hook", "worktree-create"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if want := filepath.Join(f.Repo, ".claude/worktrees/agent-0123456789abcdef0") + "\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want exactly %q", stdout.String(), want)
	}
}

// A failed hook prints nothing on stdout, because Claude Code takes any stdout line as the path,
// and exits 2.
func TestHookFailurePrintsNoPath(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	feed(t, `{"hook_event_name":"WorktreeCreate","name":"a/b","cwd":"`+f.Repo+`"}`)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"hook", "worktree-create"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "cannot be a directory name") {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}

func TestHooksInstallRefusesTheTestBinary(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "hooks", "install"}, &stdout, &stderr); code != exitError {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "go install ./cmd/wk") {
		t.Fatalf("stderr %q", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.Repo, ".claude/settings.local.json")); !os.IsNotExist(err) {
		t.Fatal("a refused install wrote the settings file")
	}
}

func TestPoolAndHooksRefuseBadArguments(t *testing.T) {
	isolated(t)
	for _, args := range [][]string{{"pool", "drain"}, {"hooks", "add"}, {"pool"}, {"hook", "worktree-delete"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitUsage {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}

// isolated runs a refusal test from an empty directory with an empty WK_HOME, so a case that
// is not refused acts on no real repository. The test's own working directory is inside the
// wk repository, which a `wk new` there would change.
func isolated(t *testing.T) {
	t.Helper()
	t.Setenv("WK_HOME", t.TempDir())
	t.Chdir(t.TempDir())
}

// Exit 2 from a SubagentStop hook would keep the subagent running, so any input, even junk,
// exits 0 and prints nothing on stdout.
func TestSubagentStopNeverBlocksTheStop(t *testing.T) {
	isolated(t)
	for _, input := range []string{"{", `{"agent_id":"a0123456789abcdef","cwd":"/nowhere"}`, ""} {
		feed(t, input)
		var stdout, stderr bytes.Buffer
		if code := run([]string{"hook", "subagent-stop"}, &stdout, &stderr); code != exitOK || stdout.Len() != 0 {
			t.Errorf("input %q: exit %d, stdout %q", input, code, stdout.String())
		}
	}
}

func TestWorktreeRemoveRefusesBadInput(t *testing.T) {
	isolated(t)
	feed(t, `{"worktree_path":"relative/path"}`)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"hook", "worktree-remove"}, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "not absolute") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

// bareRepo is the demo repository with its fixture config removed, as a repository wk has never
// seen, and with a package.json committed beside the fixture's bun.lock and ignored .env.
func bareRepo(t *testing.T) (testrepo.Fixture, string) {
	t.Helper()
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	path := filepath.Join(f.Home, "demo.toml")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.Write(t, "package.json", "{}\n")
	f.Commit(t, "add package.json")
	return f, path
}

func TestSetupYesWritesAConfigThatLoads(t *testing.T) {
	f, path := bareRepo(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "setup", "--yes"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if want := path + "\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want exactly %q", stdout.String(), want)
	}
	cfg, found, err := config.Load(path)
	if err != nil || !found {
		t.Fatalf("written config does not load: found %v, err %v", found, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`refresh_on = "bun.lock"`, `"node_modules"`, `".env"`, `base = "main"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("config lacks %s:\n%s", want, body)
		}
	}
	if cfg.Landing.Enabled {
		t.Error("setup --yes turned landing on")
	}
	for _, want := range []string{"wk setup: base main", "wk setup: clone dir node_modules", "wk setup: copy file .env", "wk setup: install bun install"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
}

func TestSetupYesRefusesAnExistingConfig(t *testing.T) {
	f, path := bareRepo(t)
	const mine = "# hand-written note\n[workspace]\nbase = \"trunk\"\n"
	if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "setup", "--yes"}, &stdout, &stderr); code != exitError {
		t.Fatalf("exit %d, want %d\n%s", code, exitError, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), path) {
		t.Fatalf("stdout %q, stderr %q, want nothing and the file's name", stdout.String(), stderr.String())
	}
	if got, _ := os.ReadFile(path); string(got) != mine {
		t.Fatalf("the config changed:\n%s", got)
	}
}

func TestSetupPrintWritesNothing(t *testing.T) {
	f, path := bareRepo(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "setup", "--print"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `refresh_on = "bun.lock"`) {
		t.Fatalf("stdout is not the config:\n%s", stdout.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("--print wrote %s (stat err %v)", path, err)
	}
}

func TestSetupNeedsYesOrPrint(t *testing.T) {
	f, path := bareRepo(t)
	for _, args := range [][]string{{"setup"}, {"setup", "--no"}} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"--repo", f.Repo}, args...), &stdout, &stderr); code != exitUsage {
			t.Fatalf("%v: exit %d\n%s", args, code, stderr.String())
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%v wrote %s", args, path)
		}
	}
}

const initExe = "/opt/wk-selftest/bin/wk"

type initFixture struct {
	testrepo.Fixture
	config, plist string
	launchctl     []string
	bootstrapErr  error
}

// newInitFixture stands in for the three things wk init reaches outside the repository: the
// user's settings under HOME, an installed wk binary and launchd. The fixture also ignores the
// local settings file, as Claude Code's global ignore does and testrepo.Isolate hides: without
// that, the hooks leave the template with a changed path and its next refresh refuses it.
func newInitFixture(t *testing.T) *initFixture {
	t.Helper()
	f := &initFixture{Fixture: testrepo.New(t)}
	t.Setenv("WK_HOME", f.Home)
	t.Setenv("HOME", t.TempDir())
	f.Write(t, ".gitignore", "node_modules/\n.env\n.next/\n.claude/worktrees/\n.claude/settings.local.json\n")
	f.Commit(t, "ignore the local settings")
	f.config = filepath.Join(f.Home, "demo.toml")
	agents := filepath.Join(f.Root, "agents")
	f.plist = filepath.Join(agents, wk.AgentLabel+".plist")
	savedExe, savedLaunchd := installedExe, launchd
	installedExe = func() (string, error) { return initExe, nil }
	launchd = func() (wk.Launchd, error) {
		return wk.Launchd{AgentsDir: agents, Domain: "gui/0",
			Control: func(args ...string) error {
				f.launchctl = append(f.launchctl, args[0])
				if args[0] == "bootstrap" {
					return f.bootstrapErr
				}
				return nil
			},
			Print: func(string) (string, error) { return "last exit code = 0", nil }}, nil
	}
	t.Cleanup(func() { installedExe, launchd = savedExe, savedLaunchd })
	return f
}

func (f *initFixture) run(t *testing.T) (code int, stdout, stderr string) {
	t.Helper()
	var out, log bytes.Buffer
	code = run([]string{"--repo", f.Repo, "init"}, &out, &log)
	return code, out.String(), log.String()
}

func (f *initFixture) settings() string { return filepath.Join(f.Repo, ".claude/settings.local.json") }

func (f *initFixture) templateSettings() string {
	return filepath.Join(f.Repo, ".claude/worktrees/wk-template/.claude/settings.local.json")
}

// wantSetUp checks what the four steps leave behind, and their order on stderr.
func (f *initFixture) wantSetUp(t *testing.T, stderr string) {
	t.Helper()
	for _, path := range []string{f.config, f.settings(), f.templateSettings(), f.plist} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("not made: %v", err)
		}
	}
	last := -1
	for _, step := range []string{"config", "template", "hooks", "schedule"} {
		line := "wk init: " + step + ": "
		if at := strings.Index(stderr, line); at <= last || strings.Count(stderr, line) != 1 {
			t.Errorf("want one %q line, in step order:\n%s", line, stderr)
		} else {
			last = at
		}
	}
}

func TestInitSetsUpAFreshRepository(t *testing.T) {
	f := newInitFixture(t)
	// The default config of a repository with a lockfile runs the real package manager.
	f.Git(t, "rm", "--quiet", "bun.lock")
	f.Commit(t, "no lockfile")
	if err := os.Remove(f.config); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := f.run(t)
	if code != exitOK {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if want := f.config + "\n"; stdout != want {
		t.Fatalf("stdout = %q, want exactly %q", stdout, want)
	}
	if !strings.Contains(stderr, "wk init: config: wrote "+f.config) {
		t.Errorf("the config was not reported as written:\n%s", stderr)
	}
	f.wantSetUp(t, stderr)
}

func TestInitKeepsAConfigAndIsSafeToRunAgain(t *testing.T) {
	f := newInitFixture(t)
	before, err := os.ReadFile(f.config)
	if err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		code, stdout, stderr := f.run(t)
		if code != exitOK || stdout != f.config+"\n" {
			t.Fatalf("run %d: exit %d, stdout %q\n%s", round, code, stdout, stderr)
		}
		if !strings.Contains(stderr, "wk init: config: kept "+f.config) {
			t.Errorf("run %d did not report the kept config:\n%s", round, stderr)
		}
		f.wantSetUp(t, stderr)
		if round == 2 && !strings.Contains(stderr, f.settings()+": unchanged") {
			t.Errorf("the second run changed the hooks:\n%s", stderr)
		}
	}
	if after, _ := os.ReadFile(f.config); !bytes.Equal(after, before) {
		t.Errorf("the config changed:\n%s", after)
	}
	if got := strings.Join(f.launchctl, " "); got != "bootout bootstrap" {
		t.Errorf("launchctl calls = %q, want one load over two runs", got)
	}
}

func TestInitStopsAtTheStepThatFails(t *testing.T) {
	write := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for step, tc := range map[string]struct {
		breakIt         func(*testing.T, *initFixture)
		hooks, schedule bool
	}{
		"config":   {breakIt: func(t *testing.T, f *initFixture) { write(t, f.config, "nonsense = [") }},
		"template": {breakIt: func(t *testing.T, f *initFixture) { write(t, f.config, "[workspace]\nbase = \"gone\"\n") }},
		"hooks": {breakIt: func(t *testing.T, f *initFixture) {
			write(t, filepath.Join(f.Home, "demo.slots.toml"), "nonsense = [")
		}},
		"schedule": {breakIt: func(_ *testing.T, f *initFixture) { f.bootstrapErr = errors.New("refused") }, hooks: true, schedule: true},
	} {
		t.Run(step, func(t *testing.T) {
			f := newInitFixture(t)
			tc.breakIt(t, f)
			code, stdout, stderr := f.run(t)
			if code != exitError || stdout != "" {
				t.Fatalf("exit %d, stdout %q\n%s", code, stdout, stderr)
			}
			if !strings.Contains(stderr, "wk init: stopped at the "+step+" step: ") || strings.Contains(stderr, "wk init: "+step+": ") {
				t.Errorf("stderr does not name the %s step:\n%s", step, stderr)
			}
			for path, want := range map[string]bool{f.settings(): tc.hooks, f.plist: tc.schedule} {
				if _, err := os.Stat(path); (err == nil) != want {
					t.Errorf("%s: exists %v, want %v", path, err == nil, want)
				}
			}
		})
	}
}

func TestInitRefusesArguments(t *testing.T) {
	isolated(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init", "--yes"}, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "unexpected arguments to wk init") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestDoctorExitCodeAndJSON(t *testing.T) {
	f := newInitFixture(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"doctor"}, &stdout, &stderr); code != exitError {
		t.Fatalf("before init: exit %d\n%s%s", code, stdout.String(), stderr.String())
	}
	if want := "demo: not scheduled"; !strings.Contains(stdout.String(), want) {
		t.Fatalf("stdout:\n%s\nwant %q", stdout.String(), want)
	}
	if code, _, log := f.run(t); code != exitOK {
		t.Fatalf("init: exit %d\n%s", code, log)
	}
	stdout.Reset()
	if code := run([]string{"doctor", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("after init: exit %d\n%s%s", code, stdout.String(), stderr.String())
	}
	var d wk.Doctor
	if err := json.Unmarshal(stdout.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Repos) != 1 || d.Repos[0].Path != f.Repo || d.Repos[0].Fix != "" {
		t.Fatalf("repos = %+v", d.Repos)
	}
	for _, key := range []string{"name", "path", "folder_exists", "hooks_installed", "scheduled", "template_refreshed", "last_hook_call", "slots_file", "fix"} {
		if !strings.Contains(stdout.String(), `"`+key+`":`) {
			t.Errorf("no %q in\n%s", key, stdout.String())
		}
	}
	if code := run([]string{"doctor", "--fix"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("bad argument: exit %d", code)
	}
}
