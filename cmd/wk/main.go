package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/daemon"
	"github.com/zach-short/wk/internal/gate"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/hive"
	"github.com/zach-short/wk/internal/setup"
	"github.com/zach-short/wk/internal/slot"
	"github.com/zach-short/wk/internal/viz"
	"github.com/zach-short/wk/internal/wk"
)

const usage = `usage:
  wk version
  wk [--repo <absolute dir>]
  wk [--repo <absolute dir>] setup --yes [--print]
  wk [--repo <absolute dir>] init
  wk [--repo <absolute dir>] register [--apply]
  wk [--repo <absolute dir>] template refresh
  wk [--repo <absolute dir>] new <row> [--sparse|--full]
  wk [--repo <absolute dir>] gc [--apply|--json]
  wk [--repo <absolute dir>] gc set-aside
  wk [--repo <absolute dir>] gc restore <entry>
  wk [--repo <absolute dir>] gc discard <entry>|--expired
  wk [--repo <absolute dir>] gc schedule install|uninstall
  wk gc scheduled
  wk doctor [--coverage] [--json]
  wk [--repo <absolute dir>] viz [--addr <host:port>]
  wk [--repo <absolute dir>] hive
  wk [--repo <absolute dir>] pool fill|status
  wk [--repo <absolute dir>] hooks install|uninstall
  wk [--repo <absolute dir>] claim <row>|--none
  wk [--repo <absolute dir>] lease add <path>...
  wk [--repo <absolute dir>] release
  wk [--repo <absolute dir>] status [--json]
  wk [--repo <absolute dir>] config show
  wk [--repo <absolute dir>] submit -m <message> [--row <n>] [--review <ref>]
  wk [--repo <absolute dir>] sync
  wk [--repo <absolute dir>] land [--loop | --apply --expect <hash>]
  wk hook worktree-create|worktree-remove|subagent-stop|pre-tool-use < <Claude Code hook input>
  wk hook pre-tool-use codex|gemini < <that agent's hook input>
  wk hook lease --repo <absolute main checkout> < <Claude Code hook input>
  wk run [--slot <class>] [--disk <MB>] [--scratch] [--reap] [--keep] [--trim <path>]... [--receipt <file>] -- <command> [args...]
  wk slots [--json]
  wk stop [--any-checkout] <pid>
  wk disk [--json]
  wk disk plan [--json] [<dir>...]
  wk disk apply <plan> [--only <n>[,<n>]...]
  wk disk check [--class <class>] [--need <MB>]
  wk disk hold --pid <pid> --need <MB> [--class <class>] [--note <text>]
  wk disk drop <claim>
  wk disk own <dir> --owner <name> [--pid <pid>] [--caches] [--keep <path>]...
  wk disk done <dir> --owner <name> [--keep <path>]...
  wk disk size <dir>...
  wk disk volume <dir>
  wk stats [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--json]

wk alone, in a terminal, opens setup: it reads the repository, writes its config and warms the
template. Once the config exists it opens a home screen instead, and never overwrites the file.
wk setup --yes is that setup with no terminal and no questions: it writes the config with each
option the guided setup starts on, and nothing else. It prints the config's path on stdout and
each choice it made on stderr, and exits 1 without writing when the config exists. --print writes
nothing and prints the config on stdout. It builds no template and installs no hook or schedule.
wk init sets a repository up in one command, in four steps: the config of wk setup --yes, which
is kept as it is when it exists, then wk template refresh, wk hooks install and wk gc schedule
install. It is safe to run again. Each step's result is one line on stderr, the first step that
fails stops the command with its name, and the config's path is the only line on stdout, printed
when all four succeed.

The repository is the one holding --repo, or the current directory. Config is read from
$WK_HOME/<repo>.toml, where WK_HOME defaults to ~/.wk. wk new prints the workspace's absolute
path on stdout and everything else on stderr. Without a flag it follows workspace.sparse;
--sparse and --full override it.

wk gc lists every worktree with its verdict, then every orphan branch gc owns, and changes
nothing; --apply takes away the removable worktrees and branches, and deletes none of them; --json
prints the worktree verdicts as one JSON document for tools. wk gc also prints one line when
the launchd agent is loaded and its last exit code is not 0.
A removal moves the whole workspace, with its private git data, to $WK_HOME/<repo>/set-aside.
It checks the workspace again there, and puts it back when something changed. wk gc set-aside
lists each entry with its state, the last day of its 14 days and its original path. wk gc restore
<entry> brings back the workspace and its branch. It overwrites nothing, and keeps the entry when
it fails. Only wk gc discard deletes: one entry, or with --expired each entry older than 14 days
that holds no only copy of a commit or a file.
wk gc schedule install adds the repository to the one launchd agent, which runs wk gc scheduled
every gc.apply_interval_minutes (the shortest of the repositories'); wk gc scheduled runs
gc --apply in each of them. A repository whose folder has been gone for 7 days of passes loses
its scheduled file; its config and state stay. uninstall takes the repository out, and deletes
the agent with the last one; --repo may name a folder that is gone.

wk register names the steps of wk init that this repository still lacks (config, template,
hooks, schedule) and changes nothing; with --apply it runs only those steps.
wk doctor prints one row for each $WK_HOME/<repo>.toml: the main checkout, whether that folder
exists, whether the four hooks are installed, whether it is scheduled, the template's last
refresh, the last hook call and whether a slots file exists. Then it names the fix for each
repository that needs one. It only reads, runs no fix, and exits 1 when any needs one. --json
prints the same as one JSON document.

wk doctor --coverage also lists repository state without a project config, and the checkouts
that wk recorded: every command that opens a repository records its main checkout. It adds
whether each is configured and how many linked worktrees it has, and gives two checkouts of one
name a row each. State without a config that has a schedule, hook log, template record or Git
administration lock file always needs action. Anything else it finds without a config needs
none while its checkout is known and has no linked worktrees.

wk viz serves the hive page on --addr (default 127.0.0.1:8787). The page reads the live
verdicts on every load. Its remove button removes one dead worktree, judged again first, and
nothing else.
wk hive draws the same hive in the terminal and reads the verdicts again every 3 seconds.
Arrow keys select a cell, q quits. Like wk gc without --apply, it changes nothing.

wk new takes a ready pool slot when there is one and then tops the pool up in the background
(pool.size full and pool.sparse_size sparse slots); wk pool fill does the topping up in the
foreground and wk pool status lists the slots. Its log is $WK_HOME/<repo>/pool.log.
wk hooks install adds the WorktreeCreate, WorktreeRemove, SubagentStop and PreToolUse hooks to
the main checkout's and the template's .claude/settings.local.json, with a wrapped twin of each
permission rule that covers a gate of $WK_HOME/<repo>.slots.toml, and keeps every other key;
uninstall removes only those entries and twins.
wk hook worktree-create reads Claude Code's JSON on stdin, makes a warm worktree, falls back to
a plain git worktree when that fails, and prints the path. wk hook subagent-stop marks a
stopped subagent's own worktree for gc, and never blocks the stop. wk hook worktree-remove
removes a worktree the owner discarded. Their log is $WK_HOME/<repo>/hook.log.
wk hook pre-tool-use routes each gate of a Bash command listed in $WK_HOME/<repo>.slots.toml
through wk run --slot, and always exits 0; its misses and errors go to missed.log and
errors.log in the slots directory. With codex or gemini it reads and answers in the format of
that agent's own PreToolUse hook.

wk claim reads row <row>'s "Files it owns" cell from leases.board, prints every token it cannot
read, and leases the paths it read to the workspace holding the directory; it refuses a path
another workspace leases and names that workspace's row. --none claims no path, for a session
that does not edit. wk lease add widens the claim, wk release drops it, and wk status lists
every claim. The store is $WK_HOME/<repo>/leases.json.
wk config show prints the effective config of $WK_HOME/<repo>.toml as TOML, and whether the
file was found.

wk submit, in a workspace with landing.enabled true, writes the working tree as a changeset
(the row from the claim, or --row), appends it to $WK_HOME/<repo>/queue.jsonl, prints its id
as the only line on stdout, and starts the landing worker. wk land --loop is that worker: one
at a time under landing.lock, it lands every submitted changeset onto landing.ref in order by
compare-and-swap, refuses one that conflicts, and exits when the queue is empty; its log is
$WK_HOME/<repo>/landing.log. With [[gates.run]] in the config, it gates each batch of up to
gates.batch_max changesets once in the trial at gates.trial_dir, lands a green batch, marks the
changeset a red gate traces to failed, and fast-forwards and pushes the base branch when
landing.ff_main and landing.push are true; a skipped gate never counts as a pass. wk sync moves the workspace to the landing tip with its work
carried across; a conflict leaves git's markers in the tree. wk land prints the landing tip
against the base branch and the dirty paths in the main checkout that block a fast-forward;
wk land --apply --expect <hash> fast-forwards the base branch to the landing ref while it
still holds <hash>, then pushes it to landing.remote when landing.push is true. wk status
lists every changeset after the leases, the last gate run, and why the base branch did not move.
wk hook lease judges one Edit, Write, MultiEdit, NotebookEdit or Bash call against the leases
when leases.enabled is true. It prints Claude Code's deny on stdout, logs each deny to
$WK_HOME/<repo>/hook.log, and always exits 0. wk hooks install adds its two PreToolUse entries
only while leases.enabled is true.

wk run runs the command after -- with its input, output, signals and exit status unchanged.
With --slot it first takes a place of that class from $WK_HOME/machine.toml, waiting in
arrival order while every place is held; without that file, or on any failure of its own, it
runs the command unslotted with one line on stderr. A cancelled run ends what its command started
and did not stop, except a process that opened a session of its own. --reap ends them after any
run, those with their own session too. Without --reap, wk run names what still runs. A program of
macOS itself that lost its parent at once can be missed. Each --trim path, relative to the git top
level, is removed after the command ends, except with --keep and in the main checkout, the
template or a pool slot. A gate whose slots-file entry sets cache = true is skipped with exit 0
when it already passed on the same tree; WK_RUN_NO_CACHE=1 runs it anyway.
With $WK_HOME/disk.toml, wk run also claims disk space before the command starts, and waits while
the volume cannot hold every claim above floor_mb. --disk names the size in MB instead of the
class's reserve_mb. With $WK_HOME/cpu.conf, it also waits while one more run would take the busy cores of
the machine past max_busy_cores or the kernel reports memory pressure, and starts the command at
the niceness that file names.
--scratch gives the command the [scratch] volume as WK_SCRATCH, and exits 75
without starting it when that volume is not mounted, or is mounted but a test write on it fails
or does not end. --receipt writes one JSON object to <file> when the run ends, with class, held,
started, cached, wait_seconds, run_seconds, exit, signal, cpu_seconds, max_rss_mb,
processes_ended and processes_left.
A regular file already there is removed when the run begins.

wk disk prints the free space, the claims on it and whether a new job would start. wk disk plan
is a dry run: it finds build output in the given folders, or in every registered run, and says
for each piece why it can go or why it stays. wk disk apply carries out one saved plan, checks
every piece again first, and finishes a cleanup that was interrupted. Only output inside a run
that wk disk own registered and wk disk done closed can go; --caches lets idle build caches go
before that. wk disk check exits 0 when a job of that size would start now and 75 when it would
not. wk disk hold claims space for a process that wk did not start, until that process ends or
wk disk drop is called. wk disk size prints a folder's logical, allocated and private bytes, and
wk disk volume prints the value for scratch.volume_uuid.

wk stop ends one run that holds a place, waits for one or waits for an identical cached run, named
by the pid wk slots shows. It refuses a run of another checkout without --any-checkout. When the
wk run itself is gone and its command still runs, wk stop ends the command and what it started.

wk slots lists each class's places, waiters and last runs, and the last day of missed.log and
errors.log; --json prints the same as one JSON document, and says for each class whether a new
run would start now and which rule holds it back (new_run).
wk stats reports from wk's own logs how the places and the warm creates performed between two
local dates, both included (every date by default): per class and per command, the runs, nonzero
exits, wait and run times, and CPU hours and mean cores where the log has them;
how the waits overlapped; the waits over 10 minutes and the commands
that held the places during them; commands issued again in the same directory within 10 minutes
of the last one ending; missed.log by reason and the hook's deadline misses in errors.log; and
each repository's warm creates in hook.log, from a pool slot or the template as the warm line
says, or, for a line older than 2026-10-26 that names no source, unattributed when another create
overlapped it. --json prints the
same as one JSON document, with every row the text leaves out.
`

// version is set at release time with -ldflags "-X main.version=<tag>".
var version = "dev"

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2

	exitSignalBase = 128
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		_, _ = fmt.Fprintln(stdout, "wk", version)
		return exitOK
	}
	if rest := skipRepoFlag(args); len(rest) > 0 && (rest[0] == "run" || isPreToolUse(rest)) {
		return runInFront(rest, stdout, stderr)
	}
	if len(args) >= 2 && args[0] == "hook" && args[1] == "lease" {
		return runLeaseHook(args[2:], stdout)
	}
	repoDir, rest, err := splitRepoFlag(args)
	if err != nil || (len(rest) == 0 && !interactive()) {
		return fail(stderr, err, exitUsage)
	}
	home, err := wkHome()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	switch {
	case len(rest) == 0:
		return runSetup(home, repoDir, stderr)
	case rest[0] == "setup":
		return runSetupYes(home, repoDir, rest[1:], stdout, stderr)
	case rest[0] == "init":
		return runInit(home, repoDir, rest[1:], stdout, stderr)
	case rest[0] == "register":
		return runRegister(home, repoDir, rest[1:], stdout, stderr)
	case len(rest) == 2 && rest[0] == "template" && rest[1] == "refresh":
		env, err := wk.Open(home, repoDir, stderr)
		if err != nil {
			return fail(stderr, err, exitError)
		}
		return fail(stderr, env.RefreshTemplate(), exitError)
	case rest[0] == "new":
		row, checkout, err := parseNew(rest[1:])
		if err != nil {
			return fail(stderr, err, exitUsage)
		}
		env, err := wk.Open(home, repoDir, stderr)
		if err != nil {
			return fail(stderr, err, exitError)
		}
		env.Refill = spawnFill(env)
		path, err := env.New(row, checkout)
		if err != nil {
			return fail(stderr, err, exitError)
		}
		_, _ = fmt.Fprintln(stdout, path)
		return exitOK
	case slices.Equal(rest, []string{"gc", "scheduled"}) && len(rest) != len(args):
		return fail(stderr, errors.New("wk gc scheduled runs in every scheduled repository and takes no --repo; wk --repo <dir> gc --apply runs in one"), exitUsage)
	case rest[0] == "gc":
		return runGC(home, repoDir, rest[1:], stdout, stderr)
	case rest[0] == "disk":
		return runDisk(home, rest[1:], stdout, stderr)
	case rest[0] == "doctor":
		return runDoctor(home, rest[1:], stdout, stderr)
	case rest[0] == "viz":
		return runViz(home, repoDir, rest[1:], stderr)
	case rest[0] == "hive":
		return runHive(home, repoDir, rest[1:], stderr)
	case len(rest) == 2 && rest[0] == "pool":
		return runPool(home, repoDir, rest[1], stdout, stderr)
	case len(rest) == 2 && rest[0] == "hooks":
		return runHooks(home, repoDir, rest[1], stdout, stderr)
	case rest[0] == "slots":
		return runSlots(home, rest[1:], stdout, stderr)
	case rest[0] == "stop":
		return runStop(home, rest[1:], stdout, stderr)
	case rest[0] == "stats":
		return runStats(home, rest[1:], stdout, stderr)
	case len(rest) == 2 && rest[0] == "status" && rest[1] == "--json":
		return runLanding(home, repoDir, stderr, func(env *wk.Env) error { return env.StatusJSON(stdout) })
	case rest[0] == "claim" || rest[0] == "lease" || rest[0] == "release" || rest[0] == "status":
		return runLeases(home, repoDir, rest, stdout, stderr)
	case rest[0] == "submit":
		return runSubmit(home, repoDir, rest[1:], stdout, stderr)
	case len(rest) == 1 && rest[0] == "sync":
		return runLanding(home, repoDir, stderr, func(env *wk.Env) error { return env.Sync(repoDir, stdout) })
	case rest[0] == "land":
		return runLand(home, repoDir, rest[1:], stdout, stderr)
	case len(rest) == 2 && rest[0] == "config" && rest[1] == "show":
		return runConfigShow(home, repoDir, stdout, stderr)
	case len(rest) == 2 && rest[0] == "hook" && rest[1] == "worktree-create":
		return runWorktreeCreate(home, stdout, stderr)
	case len(rest) == 2 && rest[0] == "hook" && rest[1] == "worktree-remove":
		what, err := wk.WorktreeRemove(home, stdin)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "wk hook: %v\n", err)
			return exitError
		}
		_, _ = fmt.Fprintln(stderr, "wk hook: "+what)
		return exitOK
	case len(rest) == 2 && rest[0] == "hook" && rest[1] == "subagent-stop":
		// Exit 2 from a SubagentStop hook would keep the subagent running, so this one always
		// exits 0 and prints nothing on stdout, which Claude Code would read as a decision.
		_ = wk.SubagentStop(home, stdin)
		return exitOK
	}
	return fail(stderr, nil, exitUsage)
}

var stdin io.Reader = os.Stdin

// runWorktreeCreate exits 2 on failure, which Claude Code reads as a blocking hook error, and
// prints nothing on stdout then, because any stdout line would be taken as the path.
func runWorktreeCreate(home string, stdout, stderr io.Writer) int {
	path, err := wk.WorktreeCreate(home, stdin, stderr, func(env *wk.Env) { env.Refill = spawnFill(env) })
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "wk hook: %v\n", err)
		return exitUsage
	}
	_, _ = fmt.Fprintln(stdout, path)
	return exitOK
}

func runPool(home, repoDir, what string, stdout, stderr io.Writer) int {
	if what != "fill" && what != "status" {
		return fail(stderr, fmt.Errorf("unexpected argument to wk pool: %q", what), exitUsage)
	}
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if what == "status" {
		return fail(stderr, env.PoolStatus(stdout), exitError)
	}
	_, _ = fmt.Fprintf(stderr, "wk pool fill at %s\n", time.Now().Format(time.RFC3339))
	return fail(stderr, env.FillPool(), exitError)
}

func runHooks(home, repoDir, what string, stdout, stderr io.Writer) int {
	if what != "install" && what != "uninstall" {
		return fail(stderr, fmt.Errorf("unexpected argument to wk hooks: %q", what), exitUsage)
	}
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if what == "uninstall" {
		return fail(stderr, env.HooksUninstall(stdout), exitError)
	}
	exe, err := installedExe()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	return fail(stderr, env.HooksInstall(exe, stdout), exitError)
}

// runLeaseHook is wk hook lease. It exits 0 on every path, a panic included: the hook denies by
// printing JSON, and exit 2 would block a call by accident (owner amendments, 2026-10-16). A
// panic outside wk.LeaseHook prints the deny, because the guard fails closed (audit 1, N1).
func runLeaseHook(args []string, stdout io.Writer) (code int) {
	defer func() {
		if r := recover(); r != nil {
			wk.LeaseDeny(stdout, fmt.Sprintf("wk: the lease hook failed (%v); report it", r))
			code = exitOK
		}
	}()
	home, err := wkHome()
	if err != nil {
		home = os.Getenv("WK_HOME")
	}
	wk.LeaseHook(home, args, stdin, stdout)
	return exitOK
}

func runLeases(home, repoDir string, rest []string, stdout, stderr io.Writer) int {
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	switch {
	case len(rest) == 2 && rest[0] == "claim" && rest[1] == "--none":
		err = env.ClaimNone(repoDir, stdout)
	case len(rest) == 2 && rest[0] == "claim" && !strings.HasPrefix(rest[1], "-"):
		err = env.Claim(repoDir, rest[1], stdout)
	case len(rest) > 2 && rest[0] == "lease" && rest[1] == "add":
		err = env.LeaseAdd(repoDir, rest[2:], stdout)
	case len(rest) == 1 && rest[0] == "release":
		err = env.Release(repoDir, stdout)
	case len(rest) == 1 && rest[0] == "status":
		err = env.Status(stdout)
	default:
		return fail(stderr, fmt.Errorf("unexpected arguments: %q", strings.Join(rest, " ")), exitUsage)
	}
	return fail(stderr, err, exitError)
}

func runLanding(home, repoDir string, stderr io.Writer, cmd func(*wk.Env) error) int {
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	err = cmd(env)
	return fail(stderr, err, landingExit(err))
}

func landingExit(err error) int {
	var interrupted *gate.InterruptError
	if errors.As(err, &interrupted) {
		return exitSignalBase + int(interrupted.Signal)
	}
	return exitError
}

func runSubmit(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	flags, err := parseSubmit(args)
	if err != nil {
		return fail(stderr, err, exitUsage)
	}
	return runLanding(home, repoDir, stderr, func(env *wk.Env) error {
		if err := env.Submit(repoDir, flags["-m"], flags["--row"], flags["--review"], stdout); err != nil {
			return err
		}
		spawnLand(env, stderr)
		return nil
	})
}

func parseSubmit(args []string) (map[string]string, error) {
	flags := map[string]string{}
	for i := 0; i < len(args); i += 2 {
		a := args[i]
		if (a != "-m" && a != "--row" && a != "--review") || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
			return nil, fmt.Errorf("unexpected argument to wk submit: %q", strings.Join(args[i:], " "))
		}
		if _, given := flags[a]; given {
			return nil, fmt.Errorf("%s is given twice", a)
		}
		flags[a] = args[i+1]
	}
	if flags["-m"] == "" {
		return nil, errors.New("wk submit needs -m with a message")
	}
	return flags, nil
}

func runLand(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	what := strings.Join(args, " ")
	switch {
	case what == "":
		return runLanding(home, repoDir, stderr, func(env *wk.Env) error { return env.Land(stdout) })
	case what == "--loop":
		return runLanding(home, repoDir, stderr, func(env *wk.Env) error {
			env.WKExe = slotExe()
			return env.LandLoop(stdout)
		})
	case len(args) == 3 && args[0] == "--apply" && args[1] == "--expect" && args[2] != "" && args[2][0] != '-':
		return runLanding(home, repoDir, stderr, func(env *wk.Env) error { return env.LandApply(args[2], stdout) })
	}
	return fail(stderr, fmt.Errorf("unexpected arguments to wk land: %q", what), exitUsage)
}

func spawnLand(env *wk.Env, stderr io.Writer) {
	exe, err := installedExe()
	if err != nil || wk.TransientBinary(exe) {
		return
	}
	if err := daemon.Spawn(exe, []string{"--repo", env.Repo.Primary, "land", "--loop"}, env.LandingLogPath()); err != nil {
		_, _ = fmt.Fprintf(stderr, "wk: the landing worker did not start (%v); the timer runs it, or run wk land --loop\n", err)
	}
}

func slotExe() string {
	exe, err := installedExe()
	if err != nil || wk.TransientBinary(exe) {
		return ""
	}
	return exe
}

func runConfigShow(home, repoDir string, stdout, stderr io.Writer) int {
	repo, err := wk.Resolve(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	path := filepath.Join(home, repo.Name+".toml")
	cfg, found, retired, err := config.LoadRetired(path)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if len(retired) > 0 {
		_, _ = fmt.Fprintf(stderr, "wk: %s: retired keys do nothing and can be deleted: %s\n", path, strings.Join(retired, ", "))
	}
	return fail(stderr, config.Show(stdout, cfg, path, found), exitError)
}

func skipRepoFlag(args []string) []string {
	if len(args) >= 2 && args[0] == "--repo" {
		return args[2:]
	}
	return args
}

func isPreToolUse(rest []string) bool {
	if len(rest) < 2 || rest[0] != "hook" || rest[1] != "pre-tool-use" {
		return false
	}
	return len(rest) == 2 || len(rest) == 3 && (rest[2] == string(slot.HostCodex) || rest[2] == string(slot.HostGemini))
}

func runInFront(rest []string, stdout, stderr io.Writer) int {
	home, err := wkHome()
	if err != nil {
		home = os.Getenv("WK_HOME")
	}
	if rest[0] == "run" {
		return runSlot(home, rest[1:], stderr)
	}
	return runPreToolUse(home, preToolUseHost(rest), stdout)
}

type runArgs struct {
	class   string
	diskMB  int
	receipt string
	scratch bool
	reap    bool
	keep    bool
	trim    []string
	argv    []string
}

// runSlot is wk run. The command gets this process's own three files, never the writers run()
// is handed: slot.Run passes *os.File through untouched and would copy anything else through a
// pipe. A bad argument list exits 2, which is a red gate, never a green one (SB-8).
func runSlot(home string, args []string, stderr io.Writer) int {
	ra, err := parseRun(args)
	if err != nil {
		return fail(stderr, err, exitUsage)
	}
	dir, err := os.Getwd()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	opts := slot.RunOptions{
		Class: ra.class, DiskMB: ra.diskMB, Scratch: ra.scratch, Reap: ra.reap, Trim: ra.trim, Keep: ra.keep, Receipt: ra.receipt, Dir: dir, Home: home,
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Env: os.Environ(),
	}
	opts.TrimAllowed = len(ra.trim) > 0 && !ra.keep && wk.TrimAllowed(home, dir)
	return slot.Run(opts, ra.argv)
}

func parseRun(args []string) (runArgs, error) {
	var ra runArgs
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			ra.argv = args[i+1:]
			return ra, ra.checkCommand()
		case a == "--keep":
			ra.keep = true
		case a == "--scratch":
			ra.scratch = true
		case a == "--reap":
			ra.reap = true
		case (a == "--slot" || a == "--trim" || a == "--disk" || a == "--receipt") && i+1 < len(args):
			i++
			if err := ra.set(a, args[i]); err != nil {
				return ra, err
			}
		default:
			return ra, fmt.Errorf("unexpected argument to wk run: %q", a)
		}
	}
	return ra, errors.New("wk run needs -- before the command")
}

func (ra *runArgs) set(flag, value string) error {
	switch {
	case value == "" || strings.HasPrefix(value, "-"):
		return fmt.Errorf("%s needs a value, not %q", flag, value)
	case flag == "--trim":
		ra.trim = append(ra.trim, value)
	case flag == "--disk":
		mb, err := strconv.Atoi(value)
		if err != nil || mb < 1 {
			return fmt.Errorf("--disk needs a size in MB, not %q", value)
		}
		ra.diskMB = mb
	case flag == "--receipt" && ra.receipt != "":
		return errors.New("--receipt is given twice")
	case flag == "--receipt":
		ra.receipt = value
	case ra.class != "":
		return errors.New("--slot is given twice")
	default:
		ra.class = value
	}
	return nil
}

func (ra runArgs) checkCommand() error {
	if len(ra.argv) == 0 {
		return errors.New("wk run needs a command after --")
	}
	return nil
}

func runStop(home string, args []string, stdout, stderr io.Writer) int {
	o, err := parseStop(args)
	if err != nil {
		return fail(stderr, err, exitUsage)
	}
	o.Home = home
	if o.Dir, err = os.Getwd(); err != nil {
		return fail(stderr, err, exitError)
	}
	said, err := slot.Stop(o)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	_, _ = fmt.Fprintln(stdout, said)
	return exitOK
}

func parseStop(args []string) (o slot.StopOptions, err error) {
	for _, a := range args {
		pid, numberErr := strconv.Atoi(a)
		switch {
		case a == "--any-checkout":
			o.AnyCheckout = true
		case numberErr == nil && pid > 1 && o.PID == 0:
			o.PID = pid
		default:
			return o, fmt.Errorf("unexpected argument to wk stop: %q", a)
		}
	}
	if o.PID == 0 {
		return o, errors.New("wk stop needs the pid of a run, as wk slots shows it")
	}
	return o, nil
}

func runSlots(home string, args []string, stdout, stderr io.Writer) int {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return fail(stderr, fmt.Errorf("unexpected arguments to wk slots: %q", strings.Join(args, " ")), exitUsage)
	}
	st, err := slot.ReadStatus(home)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if !asJSON {
		_, _ = fmt.Fprint(stdout, st.Text())
		return exitOK
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return fail(stderr, enc.Encode(st), exitError)
}

func runDoctor(home string, args []string, stdout, stderr io.Writer) int {
	var asJSON, coverage bool
	for _, arg := range args {
		switch {
		case arg == "--json" && !asJSON:
			asJSON = true
		case arg == "--coverage" && !coverage:
			coverage = true
		default:
			return fail(stderr, fmt.Errorf("unexpected arguments to wk doctor: %q", strings.Join(args, " ")), exitUsage)
		}
	}
	d, err := wk.ReadDoctorCoverage(home, coverage)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if !asJSON {
		_, _ = fmt.Fprint(stdout, d.Text())
	} else {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(d); err != nil {
			return fail(stderr, err, exitError)
		}
	}
	if d.NeedsAction() {
		return exitError
	}
	return exitOK
}

func runStats(home string, args []string, stdout, stderr io.Writer) int {
	r, asJSON, err := parseStats(args)
	if err != nil {
		return fail(stderr, err, exitUsage)
	}
	st, err := wk.ReadStats(home, r)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if !asJSON {
		_, _ = fmt.Fprint(stdout, st.Text())
		return exitOK
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return fail(stderr, enc.Encode(st), exitError)
}

func parseStats(args []string) (r slot.Range, asJSON bool, err error) {
	dates := map[string]string{}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		switch flag := args[i]; {
		case flag == "--json" && !asJSON:
			asJSON = true
		case (flag == "--since" || flag == "--until") && !seen[flag] && i+1 < len(args):
			seen[flag] = true
			i++
			dates[flag] = args[i]
		default:
			return slot.Range{}, false, fmt.Errorf("unexpected argument to wk stats: %q", flag)
		}
	}
	r, err = slot.ParseRange(dates["--since"], dates["--until"])
	return r, asJSON, err
}

func preToolUseHost(rest []string) slot.HookHost {
	if len(rest) == 3 {
		return slot.HookHost(rest[2])
	}
	return slot.HostClaude
}

// runPreToolUse is wk hook pre-tool-use. It exits 0 on every path, a panic included: exit 2 from
// a PreToolUse hook blocks the Bash call it stands in front of (SB-14).
func runPreToolUse(home string, host slot.HookHost, stdout io.Writer) (code int) {
	defer func() {
		if recover() != nil {
			code = exitOK
		}
	}()
	exe, _ := installedExe()
	slot.HookPreToolUse(stdin, stdout, slot.HookDeps{Exe: exe, Home: home, LogDir: slotsLogDir(home), Host: host})
	return exitOK
}

func slotsLogDir(home string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	if m, found, err := slot.LoadMachine(home); found && err == nil {
		return m.Dir
	}
	return filepath.Join(home, "slots")
}

func spawnFill(env *wk.Env) func() {
	return func() {
		exe, err := installedExe()
		if err != nil || wk.TransientBinary(exe) {
			return
		}
		log, err := os.OpenFile(env.PoolLogPath(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		defer func() { _ = log.Close() }()
		cmd := exec.Command(exe, "--repo", env.Repo.Primary, "pool", "fill")
		cmd.Dir = "/"
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if cmd.Start() == nil {
			_ = cmd.Process.Release()
		}
	}
}

var installedExe = realInstalledExe

func realInstalledExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	return wk.StablePath(exe), nil
}

var launchd = realLaunchd

const launchctlPrintWait = 2 * time.Second

func explainPrintFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("no answer within %s: %w", launchctlPrintWait, ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return err
}

func realLaunchd() (wk.Launchd, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return wk.Launchd{}, err
	}
	return wk.Launchd{
		AgentsDir: filepath.Join(home, "Library", "LaunchAgents"),
		Domain:    fmt.Sprintf("gui/%d", os.Getuid()),
		Control: func(args ...string) error {
			out, err := exec.Command("launchctl", args...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		Print: func(target string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), launchctlPrintWait)
			defer cancel()
			out, err := exec.CommandContext(ctx, "launchctl", "print", target).Output()
			return string(out), explainPrintFailure(ctx, err)
		},
	}, nil
}

// These have a NUL byte, which no argument can hold, so only runGC sets them.
const (
	restoreEntry = "restore\x00"
	discardEntry = "discard\x00"
)

func runGC(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	what := strings.Join(args, " ")
	entry := ""
	if len(args) == 2 && args[0] == "restore" {
		what, entry = restoreEntry, args[1]
	}
	if len(args) == 2 && args[0] == "discard" && args[1] != "--expired" {
		what, entry = discardEntry, args[1]
	}
	switch what {
	case "scheduled":
		return fail(stderr, wk.GCScheduled(home, time.Now(), stdout), exitError)
	case "", "--apply", "--json", "set-aside", restoreEntry, discardEntry, "discard --expired", "schedule install", "schedule uninstall":
	default:
		return fail(stderr, fmt.Errorf("unexpected arguments to wk gc: %q", what), exitUsage)
	}
	if _, err := os.Stat(repoDir); what == "schedule uninstall" && errors.Is(err, fs.ErrNotExist) {
		return uninstallGone(home, repoDir, stdout, stderr)
	}
	env, err := wk.OpenForGC(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	switch what {
	case "":
		if err := env.GC(stdout); err != nil {
			return fail(stderr, err, exitError)
		}
		if l, err := launchd(); err == nil {
			env.ScheduleCheck(l, stdout)
		}
		return exitOK
	case "--apply":
		return fail(stderr, env.GCApply(stdout), exitError)
	case "--json":
		return fail(stderr, env.GCJSON(stdout), exitError)
	case "set-aside":
		return fail(stderr, env.ListSetAside(stdout), exitError)
	case restoreEntry:
		return fail(stderr, env.RestoreSetAside(stdout, entry), exitError)
	case discardEntry:
		return fail(stderr, env.DiscardSetAside(stdout, entry), exitError)
	case "discard --expired":
		return fail(stderr, env.DiscardExpired(stdout), exitError)
	}
	l, err := launchd()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if what == "schedule uninstall" {
		return fail(stderr, env.ScheduleUninstall(l, stdout), exitError)
	}
	return fail(stderr, scheduleInstall(env, l, stdout), exitError)
}

func uninstallGone(home, dir string, stdout, stderr io.Writer) int {
	l, err := launchd()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	return fail(stderr, wk.ScheduleUninstallGone(home, dir, l, stdout), exitError)
}

func scheduleInstall(env *wk.Env, l wk.Launchd, out io.Writer) error {
	exe, err := installedExe()
	if err != nil {
		return err
	}
	return env.ScheduleInstall(exe, l, out)
}

var interactive = func() bool {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		info, err := f.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

func runSetup(home, repoDir string, stderr io.Writer) int {
	plan, err := setupPlan(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	acts := setup.Actions{Warm: func(log io.Writer) error {
		env, err := wk.Open(home, plan.Primary, log)
		if err != nil {
			return err
		}
		return env.RefreshTemplate()
	}}
	if runtime.GOOS == "darwin" {
		acts.Schedule = func(log io.Writer) error {
			env, err := wk.Open(home, plan.Primary, log)
			if err != nil {
				return err
			}
			l, err := launchd()
			if err != nil {
				return err
			}
			return scheduleInstall(env, l, log)
		}
	}
	final, err := tea.NewProgram(setup.New(plan, acts), tea.WithAltScreen()).Run()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if final.(setup.Model).Result() == setup.OpenHive {
		return runHive(home, plan.Primary, nil, stderr)
	}
	return exitOK
}

func runSetupYes(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	printOnly, err := parseSetup(args)
	if err != nil {
		return fail(stderr, err, exitUsage)
	}
	repo, err := wk.Resolve(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	path := filepath.Join(home, repo.Name+".toml")
	choices := setup.Defaults(setup.Detect(repo.Primary))
	text := setup.Render(repo.Name, choices)
	if printOnly {
		_, _ = fmt.Fprint(stdout, text)
		return exitOK
	}
	if err := setup.Write(path, text); err != nil {
		return fail(stderr, err, exitError)
	}
	for _, l := range setup.Describe(choices) {
		_, _ = fmt.Fprintln(stderr, "wk setup: "+l)
	}
	_, _ = fmt.Fprintln(stdout, path)
	return exitOK
}

func parseSetup(args []string) (printOnly bool, err error) {
	var yes bool
	for _, a := range args {
		switch a {
		case "--yes":
			yes = true
		case "--print":
			printOnly = true
		default:
			return false, fmt.Errorf("unexpected argument to wk setup: %q", a)
		}
	}
	if !yes && !printOnly {
		return false, fmt.Errorf("wk setup needs --yes or --print; the guided setup is a bare wk")
	}
	return printOnly, nil
}

// runInit is every step that sets a repository up on this Mac, safe to run again on one that is
// already set up. The template comes before the hooks, because the hooks also go into the
// template's settings file. The config's path is the only line on stdout, as with wk setup --yes,
// and only a finished setup prints it.
func runInit(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		return fail(stderr, fmt.Errorf("unexpected arguments to wk init: %q", strings.Join(args, " ")), exitUsage)
	}
	repo, err := wk.Resolve(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	path := filepath.Join(home, repo.Name+".toml")
	if err := setup.RunSteps("init", initSteps(home, path, repo, stderr), stderr); err != nil {
		return exitError
	}
	_, _ = fmt.Fprintln(stdout, path)
	return exitOK
}

func initSteps(home, path string, repo gitx.Repo, log io.Writer) []setup.Step {
	open := sync.OnceValues(func() (*wk.Env, error) { return wk.Open(home, repo.Primary, log) })
	return []setup.Step{
		{Name: wk.StepConfig, Run: func() (string, error) { return setup.KeepOrWrite(path, repo.Name, repo.Primary) }},
		{Name: wk.StepTemplate, Run: func() (string, error) {
			env, err := open()
			if err != nil {
				return "", err
			}
			return "warm at " + env.TemplateDir(), env.RefreshTemplate()
		}},
		{Name: wk.StepHooks, Run: func() (string, error) {
			env, err := open()
			if err != nil {
				return "", err
			}
			exe, err := installedExe()
			if err != nil {
				return "", err
			}
			return oneLine(func(out io.Writer) error { return env.HooksInstall(exe, out) })
		}},
		{Name: wk.StepSchedule, Run: func() (string, error) {
			env, err := open()
			if err != nil {
				return "", err
			}
			l, err := launchd()
			if err != nil {
				return "", err
			}
			return oneLine(func(out io.Writer) error { return scheduleInstall(env, l, out) })
		}},
	}
}

func oneLine(install func(io.Writer) error) (string, error) {
	var out bytes.Buffer
	err := install(&out)
	return strings.ReplaceAll(strings.TrimSpace(out.String()), "\n", "; "), err
}

func setupPlan(home, repoDir string, stderr io.Writer) (setup.Plan, error) {
	repo, err := wk.Resolve(home, repoDir, stderr)
	if err != nil {
		return setup.Plan{}, err
	}
	path := filepath.Join(home, repo.Name+".toml")
	cfg, found, loadErr := config.Load(path)
	plan := setup.Plan{Repo: repo.Name, Primary: repo.Primary, ConfigPath: path, Existing: found, LoadErr: loadErr}
	if !found {
		plan.Found = setup.Detect(repo.Primary)
		return plan, nil
	}
	if loadErr == nil {
		installs := make([]string, len(cfg.Template.PostClone))
		for i, c := range cfg.Template.PostClone {
			installs[i] = strings.Join(c.Run, " ")
		}
		plan.Summary = []setup.Fact{
			{Label: "base", Value: cfg.Workspace.Base},
			{Label: "template", Value: cfg.Template.Path},
			{Label: "clones", Value: orNone(strings.Join(cfg.Template.CloneDirs, ", "))},
			{Label: "copies", Value: orNone(strings.Join(cfg.Template.CopyFiles, ", "))},
			{Label: "installs", Value: orNone(strings.Join(installs, "; "))},
			{Label: "workspaces", Value: cfg.Workspace.Dir},
		}
	}
	return plan, nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

const defaultVizAddr = "127.0.0.1:8787"

func runViz(home, repoDir string, args []string, stderr io.Writer) int {
	addr := defaultVizAddr
	switch {
	case len(args) == 0:
	case len(args) == 2 && args[0] == "--addr" && args[1] != "":
		addr = args[1]
	default:
		return fail(stderr, fmt.Errorf("unexpected arguments to wk viz: %q", strings.Join(args, " ")), exitUsage)
	}
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	_, _ = fmt.Fprintf(stderr, "wk viz: http://%s (Ctrl-C stops it)\n", addr)
	srv := &http.Server{Addr: addr, Handler: viz.Handler(env.GCJSON, env.RemoveDead), ReadHeaderTimeout: 5 * time.Second}
	return fail(stderr, srv.ListenAndServe(), exitError)
}

const hiveEvery = 3 * time.Second

func runHive(home, repoDir string, args []string, stderr io.Writer) int {
	if len(args) != 0 {
		return fail(stderr, fmt.Errorf("unexpected arguments to wk hive: %q", strings.Join(args, " ")), exitUsage)
	}
	env, err := wk.Open(home, repoDir, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	_, err = tea.NewProgram(hive.New(hiveLoader(env), hiveEvery), tea.WithAltScreen()).Run()
	return fail(stderr, err, exitError)
}

func hiveLoader(env *wk.Env) hive.Loader {
	return func() (wk.Report, error) {
		var buf bytes.Buffer
		if err := env.GCJSON(&buf); err != nil {
			return wk.Report{}, err
		}
		var r wk.Report
		err := json.Unmarshal(buf.Bytes(), &r)
		return r, err
	}
}

func fail(stderr io.Writer, err error, code int) int {
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "wk: %v\n", err)
	}
	if code == exitUsage {
		_, _ = fmt.Fprint(stderr, usage)
		return code
	}
	if err == nil {
		return exitOK
	}
	return code
}

func splitRepoFlag(args []string) (string, []string, error) {
	if len(args) >= 2 && args[0] == "--repo" {
		if !filepath.IsAbs(args[1]) {
			return "", nil, fmt.Errorf("--repo %q is relative; wk takes absolute paths only", args[1])
		}
		return args[1], args[2:], nil
	}
	cwd, err := os.Getwd()
	return cwd, args, err
}

func parseNew(args []string) (row string, checkout wk.Checkout, err error) {
	for _, a := range args {
		switch {
		case (a == "--sparse" || a == "--full") && checkout != wk.DefaultCheckout:
			return "", 0, fmt.Errorf("--sparse and --full exclude each other")
		case a == "--sparse":
			checkout = wk.SparseCheckout
		case a == "--full":
			checkout = wk.FullCheckout
		case row == "" && len(a) > 0 && a[0] != '-':
			row = a
		default:
			return "", 0, fmt.Errorf("unexpected argument %q", a)
		}
	}
	if row == "" {
		return "", 0, fmt.Errorf("wk new needs a row")
	}
	return row, checkout, nil
}

func wkHome() (string, error) {
	if h := os.Getenv("WK_HOME"); h != "" {
		if !filepath.IsAbs(h) {
			return "", fmt.Errorf("WK_HOME %q is relative; wk takes absolute paths only", h)
		}
		return h, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".wk"), nil
}
