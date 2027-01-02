# wk

wk makes warm git workspaces for parallel agents. A workspace is a git worktree whose dependency trees, such as `node_modules`, are already in place. wk does not install them again. It copies them from a template worktree with copy-on-write clones, so a new workspace costs almost no disk and little time. wk also judges which worktrees are finished and removes them.

wk is the first phase (P1) of a planned layer over git in four phases: cheap workspaces, path leases, landing changes on the server side, and one gate run per batch. Only P1 is built. The design and the build plan live in the ezhomesteading repository, under `docs/incomplete/landing-layer/`.

![The wk hive: one hexagon per worktree, colored by verdict](docs/images/wk-hive.png)

The hive is the page `wk viz` serves. Each hexagon is one worktree, and the center is the base branch. The [hive section](#see-the-hive) explains each state.

What changed recently: the hive page has a plain legend and no top bar, and it can remove one dead worktree at a time. `wk setup --yes` writes a repository's config with no terminal, for an agent. `wk gc` also deletes an orphan branch once the base holds it (see [Remove finished workspaces](#remove-finished-workspaces)).

## Requirements

wk needs Go 1.24 or later to build and git to run. `wk new` needs macOS on APFS, because the copy-on-write step uses `clonefile(2)`. On any other system the clone step fails with an error that says so, since a byte copy of `node_modules` would cost the disk that wk exists to save. The `gc schedule` command writes a launchd agent, so it is macOS only as well. `wk gc` finds busy worktrees with `lsof`.

## Install

With Homebrew:

```bash
brew install zach-short/tap/wk
```

The formula downloads a prebuilt binary for the Mac's chip (arm64 or amd64) from the GitHub release, so it needs no Go. `wk version` prints the installed release. To move to a newer release:

```bash
brew update && brew upgrade wk
```

When wk writes its hooks or its launchd agent, it records Homebrew's stable link, `$(brew --prefix)/opt/wk/bin/wk`, and not the versioned path under `Cellar`. An upgrade moves that link to the new version, so every repository's hooks and gc agent run the new release at once, with no reinstall. Run `wk hooks install` again in a repository only when a release changes which hooks or permission rules wk writes. It is safe at any time, and it reports "unchanged" when nothing differs.

If wk was installed with `go install` before, remove `~/go/bin/wk` after the Homebrew install. `~/go/bin` usually comes before the Homebrew directory on `PATH`, so the old binary hides the release (Homebrew warns that it is shadowed). Then run `wk hooks install` and `wk gc schedule install` in each repository that uses wk, so that the hooks and the agent point at the Homebrew link. Until then they call the deleted binary and every worktree request fails. This loop does it for every repository with a config in `~/.wk`, when each lives at `~/Developer/<owner>/<repo>`:

```bash
for f in ~/.wk/*.toml; do r=$(basename "$f" .toml); case "$r" in *.slots|machine) continue;; esac; d=$(ls -d ~/Developer/*/"$r" 2>/dev/null | head -1); [ -n "$d" ] || continue; echo "== $r"; (cd "$d" && wk hooks install && wk gc schedule install); done
```

This check prints nothing when no hook or agent still names the old path:

```bash
grep -l "go/bin/wk" ~/Developer/*/*/.claude/settings.local.json ~/Library/LaunchAgents/com.github.zach-short.wk.gc*.plist
```

One launchd agent, `com.github.zach-short.wk.gc`, cleans every scheduled repository, and names wk itself as its program. macOS lists it once in Login Items, under the developer who signed the release. Release binaries are signed with a Developer ID certificate, so the code requirement that launchd infers for the agent holds across a `brew upgrade`. (wk 0.1.x made one agent per repository and started it through `/bin/sh`, because its releases were ad-hoc signed and launchd refused them after an upgrade with `last exit code = 78: EX_CONFIG`.) After an upgrade from 0.1.x, run the loop above once: each `wk gc schedule install` removes that repository's old agent. A wk built from source is not signed this way, so after you replace it, run `wk gc schedule install` again.

From source:

```bash
git clone https://github.com/zach-short/wk.git
cd wk
go install ./cmd/wk
```

`go install github.com/zach-short/wk/cmd/wk@latest` does the same without a checkout. Use one install method, not both: a source build in `~/go/bin` hides a Homebrew install on `PATH`, and `wk version` prints `dev` for it. The scheduled cleanup and the Claude Code hooks run the installed binary at its absolute path, so install it this way and not with `go run`, and reinstall from the branch whose hooks are installed: a binary built from an older commit has no `hook` command, and every worktree request then fails.

## Set up a repository

```bash
wk init
```

Run this inside a repository, once on each Mac, and again when a repository comes back after it was removed. `wk init` takes the repository from the current directory or `--repo`, asks nothing and runs four steps in this order, which are also commands of their own:

```bash
wk setup --yes
wk template refresh
wk hooks install
wk gc schedule install
```

The one difference is the first step: where `wk setup --yes` refuses a config that exists, `wk init` keeps it and runs the other three, so a second run is safe where git ignores `.claude/settings.local.json`. Where it does not, the hooks leave the template with a changed path, and the next template refresh refuses it. A config that does not load stops the command and is left as it is. Each step reports its result in one line on stderr, below any progress of the template build. The first step that fails stops the command with exit 1 and a line that names it, and the later steps do not run. The config's path is the only line on stdout, and it is printed when all four steps succeed. `wk hooks install` reads the slots file to write its permission twins (see "Install order" below), so run `wk init` again after you add or change that file.

### Add only what is missing

```bash
wk register
wk register --apply
```

`wk register` prints the steps of `wk init` that the repository still lacks, by the names `config`, `template`, `hooks` and `schedule`, or says that nothing is missing. It changes nothing. A step is missing when: there is no config file; the template was never built or its folder or marker is gone (a stale template is not missing); the main checkout or the template lacks a hook; or the repository is not in the schedule, or the agent is not installed, not loaded, or loaded for another `WK_HOME`. It does not compare the permission twins of the slots file. `wk register --apply` runs only the missing steps, as `wk init` does.

`wk register` does not read the gc agent's last exit code. When the agent exits 78 (EX_CONFIG), or its plist has other content, such as an old program path or interval, it still prints `nothing is missing`. Run `wk gc schedule install` to load it again. A template built before the config existed counts as present, so `wk register --apply` does not rebuild it. `wk new` then prints `skip clone of <folder>: the template has none` and makes a workspace that is not warm. Run `wk template refresh` to rebuild the template.

### Guided setup

Run `wk` with no arguments inside a repository, in a terminal. The first time, it opens a guided setup. It reads the repository for package manifests, lockfiles, `.env` files and local branches, then asks which to use. It looks at file names only, so a `.env` file is listed and never opened. After the review step it writes the config to `~/.wk/<repo>.toml`. Two last choices are to build the template at once and, on macOS, to install the scheduled cleanup.

Setup never overwrites a config, because a config can hold hand-written notes. Once the file exists, a bare `wk` opens a home screen that shows the settings in use and offers to open the hive. Piped or run without a terminal, a bare `wk` prints the usage text.

An agent without a terminal runs `wk setup --yes` instead. It writes `~/.wk/<repo>.toml` with every choice the guided setup starts on: each clone directory, each untracked `.env` file, `.claude/settings.local.json` when present, the first install found, and a base of `main` (else `master`, else the checked-out branch). It prints the path of the file on stdout and each choice on stderr, refuses with exit 1 when the file exists, and builds no template and installs no hook or schedule. `wk setup --print` writes nothing and prints the config on stdout. Read the result back with `wk config show`.

## Check every repository

```bash
wk doctor
```

`wk doctor` runs from any directory and prints one row for each `<repo>.toml` in `~/.wk`: the name, the path of the main checkout, whether that folder exists, whether the four hooks are installed, whether the repository is scheduled, the last refresh of the template, the last hook call, and whether a slots file exists. Only a scheduled repository has a known path, because the schedule is what records it. Below the table there is one line for each repository that needs action, with the command that fixes it. A repository with no hook call or no slots file needs none.

Use `wk doctor --coverage` to see more than the configured repositories. It adds two columns, whether the repository has a config and the number of linked worktrees. It also lists:

- state directories with a Git administration lock file, template record, hook log or schedule but no project configuration. These entries need review and produce exit code 1. A lock file can outlive a task. Its presence does not prove a checkout is active or safe to remove;
- other state that wk has written in `~/.wk/<repo>/`, including the template state of each main checkout and the record of each main checkout that a command or a hook opened. Two repositories with the same folder name share one state folder and get one row each.

Repositories that left no such record remain invisible. Both modes exclude the shared machine and disk configurations.

With `--coverage`, a row also needs action when:

- its checkout is unknown, or the folder is gone, or git cannot list its worktrees;
- it is not scheduled and has linked worktrees (the fix is `wk --repo <path> gc schedule install`);
- it is scheduled and configured, and it has no hooks or no template.

A repository that only these records show, with a known checkout that has no linked worktrees, needs none. A repository that plain `wk doctor` reports as needing action also needs it with `--coverage`.

The command only reads. It names a fix and never runs it. The exit code is 0 when no listed repository needs action and 1 when any does, so a scheduled check can use it. `wk doctor --json` prints the same fields, with `null` for a value wk cannot tell; `--coverage --json` adds `configured` and `linked_worktrees`.

## Make a workspace

```bash
cd "$(wk new 12)"
```

`wk new <row>` creates the workspace for row 12 and prints its absolute path on stdout. Progress and timings go to stderr, so the command substitution above captures only the path. A row is a positive integer of up to nine digits. By default it gives the directory `.claude/worktrees/wk-12` inside the main checkout and the branch `wk/12`, both cut from the base branch. The command refuses to run if that directory or branch already exists.

The shape of the checkout follows `workspace.sparse`. A sparse checkout leaves out the entries of `workspace.sparse_exclude`: a directory excludes everything under it, and an entry with a glob character, such as `docs/incomplete/**/*.png`, is a pattern, so a repository can leave out its screenshots and keep its markdown. `wk new <row> --sparse` and `wk new <row> --full` override the default. A full workspace has every file, also when the main checkout is sparse.

When the pool holds a ready slot of the right shape (see below), `wk new` moves it into place, puts it on the new branch and returns. Otherwise it works from the template. Before it makes anything, it compares the template with the base branch. If the file named by `template.refresh_on` has changed since the template was built, or the template is missing, wk refreshes the template first. If only the base's commit moved, and `template.follow_base` is on, the refresh is light: a checkout, the copies and the post-clone commands, with no build. wk gives up after two refreshes, so a lockfile that changes every minute cannot hold the command forever.

Then wk adds the worktree without a checkout. It checks out the tree and clones every directory in `template.clone_dirs` at the same time, copies the files in `template.copy_files`, and runs the `template.post_clone` commands, unless the workspace sits at the template's own commit, where they would only rewrite what was cloned. At most `new.max_parallel` workspaces clone at once and the rest wait their turn: APFS runs concurrent clones and file writes on one volume one after another, so more at once only makes each of them finish late. If any step fails, the workspace stays on disk for inspection and the error says where.

## The pool

`pool.size` full and `pool.sparse_size` sparse workspaces can be made ahead under `pool.dir`, so the first agents of a burst start in under a second. A marker in each slot's private git directory records its state, its checkout shape and the template it was cloned from. A claim moves the slot to the workspace's path with `git worktree move` and attaches the branch; after every claim, a background `wk pool fill` makes a replacement, with its output in `~/.wk/<repo>/pool.log`. A slot whose template or shape no longer matches is never claimed, and the next fill removes it, as it removes ready slots beyond the pool size. A slot that is on a branch or has changes is not removed. A slot on a branch is not claimed either. A deletion that is not staged does not count as a change. A staged change counts, a staged submodule pointer included, whatever the submodule's `ignore` setting is. Before it removes a slot, the fill applies the protections of `wk gc` (see [Remove finished workspaces](#remove-finished-workspaces)). It keeps a slot that holds an ignored file the removal would lose, has a submodule initialized, files in a submodule's folder or submodule data in its git directory, or cannot be checked, and it sets aside the folders gc would. It also keeps a slot when it cannot get the removal lock or `git worktree remove` fails, and then moves the folders back. `pool.log` says why. A kept slot has the state `kept`: it is never claimed and does not count toward the pool size, so the fill makes a replacement, and each later fill checks it again and removes it when nothing in it needs to be kept. A claim gives every file in the slot to the new workspace, so it also keeps a slot, and takes another one or the template, when the slot holds a change that the fill did not leave: an edited, added, deleted or staged file, an ignored file that is not a cache, or an edited copy. The marker records what the copies and the `post_clone` commands left. A claim also keeps a slot when it would overwrite a file in a cache folder at a path the base has since added. A claim of a directory that exists now is refused, and the slot stays ready. When a fill stopped before a slot had a git index, the next fill writes the index of the slot's commit to see what was added; if the slot has no `.gitignore` yet, an ignored file, a cache included, counts as a change and keeps the slot. A slot whose HEAD is no longer the commit it was made at, or whose HEAD cannot be read, is the exception: it is neither claimed nor removed, so a commit made in it is not lost. `pool.log` or the output of `wk new` names it, and a fill makes a replacement. To give it up, first put its commit on a branch, then run `git worktree remove` on it. `wk pool status` lists the slots. Both sizes default to 0.

A slot that wk was stopped while making, by a shutdown, a crash or a kill of the process group, is never claimed. The next fill removes it unless the removal test keeps it, for example because it holds an ignored file that is not a known cache. Such a slot can then stay for good, though nothing was put in it, because each later fill checks it again. To remove it by hand, first run `git -C <path> status --ignored`, since `git worktree remove` deletes ignored files without asking. Then run `git worktree remove <path>` without `--force`.

A pool claim can replace an ignored symbolic link in a slot. The link's target is not touched. Two configurations keep slots in place. With `follow_base = false`, an ignored file that a `post_clone` command writes, and that is not a copied file or a cache, keeps finished slots. A `template.clone_dirs` folder that holds a tracked file keeps every outdated slot, because git then lists the ignored files in it one by one. Check such a slot by hand, as above, then remove it with `git worktree remove`.

## The template

The template is a detached worktree at the base branch's commit, under `template.path`. It is detached because git does not allow a second checkout of a branch that the main checkout already holds. wk writes a marker file in the template's private git directory. It will not take over a directory that is not a template, and `wk gc` never removes one.

`wk template refresh` rebuilds it by hand. A refresh moves the template to the base commit, copies the files, runs `post_clone`, then runs the `template.build` commands with the variables from `[gates.env]` set. A lock file serializes the work. `wk new` takes it shared, so many workspaces can clone at once, and a refresh takes it exclusive, so no clone reads a tree while it is being written. `wk gc --apply` takes it exclusive only to clear the entry of a worktree whose folder is gone, the one step that could race a new workspace.

`git worktree prune` deletes the private git directory of a worktree whose folder is not at its recorded path. `wk gc --apply` does the same, but keeps one whose detached HEAD holds commits that no branch, tag or other shared reference has. It locks such an entry with `git worktree lock` for a moment while it clears the others. If a pass stops there, the next one removes the lock. If you moved a worktree folder by hand, that directory can hold the only copy of a commit made in one of its submodules. Run `git worktree repair <new path>` before any prune.

## The Claude Code hooks

`wk hooks install` adds four hooks to `.claude/settings.local.json` in the main checkout and in the template, and the two entries of the lease hook while leases are on (see "Path leases" below), with the permission twins of the gates the `PreToolUse` hook wraps (see "Permission twins" below). It keeps every other key in the file in its order, refuses a file that is not a JSON object, and changes nothing when the entries are already there. It never writes `~/.claude/settings.json` or a tracked settings file. `wk hooks uninstall` removes only wk's entries and twins.

- `WorktreeCreate` runs `wk hook worktree-create`. Every worktree Claude Code makes, for a session, a desktop-app worktree session or a subagent with `isolation: "worktree"`, then comes from wk, named as Claude Code names its own (`.claude/worktrees/<name>` on `worktree-<name>`) and starting from the HEAD of the session that asked. Claude Code has no fallback when this hook fails, so wk falls back to a plain `git worktree add` whenever the warm path fails, and exits non-zero only when git cannot make a worktree either. When a create stopped after git added the worktree and before it wrote the files, the next call for that name checks the files out. If that fails, the hook exits non-zero and names the directory, because a commit there would delete every file. Setting `WK_HOOK_FAIL=1` in the hook's command makes the warm path fail on purpose, to prove the fallback.
- `SubagentStop` runs `wk hook subagent-stop`, which marks a stopped subagent's own worktree for `wk gc`. It marks nothing unless the worktree at the subagent's working directory is named for that subagent, and it always exits 0, because a failing stop hook would keep the subagent running.
- `WorktreeRemove` runs `wk hook worktree-remove`. Claude Code sends it when the owner discards a worktree, and also without a prompt when it finds no changed or untracked files, as when an unnamed session exits. The worktree stays, and wk says why and exits with an error, when it has an initialized submodule (or has had one, so its git directory holds submodule data), with or without changes. It also stays when it has no changed or untracked files and holds an ignored file that the removal would lose (the test `wk gc` uses, below), or that test fails. Otherwise wk removes it with `--force` and keeps its branch unless the base already holds it. A worktree with changed or untracked files is removed without that test: it loses its unknown ignored files, including ones in a partly ignored folder with an ambiguous cache name, such as `build/data.bin` when `build/.gitkeep` is tracked. Before it removes the worktree, wk sets aside the same folders `wk gc` does (see [Remove finished workspaces](#remove-finished-workspaces)), also when the worktree has changes. When the repository config cannot be read, wk does not know `template.clone_dirs`: it still removes a worktree with changed or untracked files, and it deletes with it a folder that only `template.clone_dirs` names. If wk cannot set a folder aside, the worktree stays. It does not set aside a folder inside an untracked nested repository, so the hook deletes it with that repository. Git lists nothing in the folder of a submodule that was never initialized, so `wk gc --apply` and the hook delete a file written there. `wk pool fill` and the landing worker check that folder and keep the slot or trial. When the submodule is not initialized, the hook also does not see a staged submodule pointer set to `ignore = all`, so it removes a worktree whose only change is that pointer, and the pointer is lost.
- `PreToolUse`, on the `Bash` tool only, runs `wk hook pre-tool-use || true`, which routes gate commands through `wk run --slot` (see "Cap heavy gates" below). Its timeout is 5 seconds, and it goes after any other tool's `Bash` hook, such as a commit guard. A binary older than this hook prints its usage and exits 2, and exit 2 from a `PreToolUse` hook blocks the call, so the `|| true` turns an old binary into no answer and every `Bash` call runs unchanged. For Codex and the Antigravity CLI, put `wk hook pre-tool-use codex || true` or `wk hook pre-tool-use gemini || true` in that agent's own `hooks.json`; `wk hooks install` does not write those files. The guard needs Claude Code to run the command through a shell, which it does for a hook command with no `args`.

Claude Code never removes a hook-made worktree by itself, so `wk gc` is what cleans up after agents. Every call of these four is logged in `~/.wk/<repo>/hook.log`.

## Cap heavy gates

Each type check, lint or test run peaks near 1 GiB, and a web build near 2 GiB or more, so many agents that start their gates together can exhaust a machine with little memory. On the 64 GiB machine measured on 2026-11-22, six web builds started together lowered free memory by at most 21,319 MB and never pressed it, and two heavy places made the six take twice as long (`docs/bench/ANALYSIS.md`, scenario D). Set the capacities for the machine at hand. `wk run --slot <class>` makes them take turns. It holds one of the class's places while its command runs, and waits in arrival order while every place is held. The places are lock files under one directory, so the cap holds across every workspace and every repository on the machine.

```bash
wk run --slot heavy --trim web/.next/cache -- bun run build
wk run --slot check -- bunx tsc --noEmit
wk slots
```

`wk run` passes the command's input, output, signals and exit status through unchanged, and prints nothing when a place is free at once. When it has to wait, it prints one line as the wait starts, naming each holder, and one as the command starts. A command killed by `SIGINT`, `SIGTERM`, `SIGHUP` or `SIGKILL` makes `wk run` die of the same signal, so a shell script stops as it would have; any other signal gives 128 plus its number. A command that is not found gives 127, one that cannot be run gives 126, and a bad `wk run` argument list exits 2 with the usage text. Each `--trim` path, relative to the git top level, is removed after the command ends with any status, while the place is still held. `--keep` skips the trim, and it never runs in the main checkout, the template or a pool slot. A `wk run` inside another one (`WK_SLOT_HELD` is set) takes no place, so a build that starts a type check cannot deadlock against itself. Every slotted run appends one line to `runs.log` in the slots directory. When the run started its command, the line also has `cpu=<seconds>s`, the user and system CPU time, and `rss=<MiB>`, the peak memory of the largest single process. `rss` is not the sum of the processes that ran at one time.

Both figures come from what the kernel reports when the command ends. They cover the command and every descendant that it waited for. A process that its parent did not wait for still counts, when the parent ends after it. They do not cover a process that outlives the command, a child of a parent that ignores `SIGCHLD`, or work done in a daemon or a build server that was already running, in a container or in a virtual machine. A low figure on a long run therefore does not prove that the run was idle.

`wk run --receipt <file>` writes one JSON object to `<file>` when the run ends, so a script can read what happened without parsing `runs.log` or stderr:

| Key | Value |
|---|---|
| `class` | The `--slot` name asked for, or `""` without `--slot` |
| `held` | `true` when this run held a place; `false` when unslotted, nested, cached or never given a place |
| `started` | `true` when the command was started |
| `cached` | `true` when the gate cache answered, so the command did not run |
| `wait_seconds` | Time spent waiting for a place, for disk space or for another run of the same command |
| `blocked_seconds` | That wait divided by reason, or `{}`; the reasons are below |
| `run_seconds` | Time the command ran, or 0 |
| `exit` | The exit status of `wk run`; 128 plus the number for a death by signal |
| `signal` | `"SIGTERM"` and the like when `runs.log` would name a signal, else `null` |
| `cpu_seconds` | CPU time of the command, or `null` when no command was started |
| `max_rss_mb` | Peak memory of its largest process in MiB, or `null` when no command was started |

A relative `<file>` is relative to the working directory. A regular file already there is removed when the run begins, so a receipt that exists belongs to this run. A bad argument list writes nothing, and neither does a `wk run` that is killed with `SIGKILL`. If the receipt cannot be written, `wk run` prints one line on stderr and keeps its exit status.

Each part of a wait is counted under the first rule that refused the run, and `runs.log` has the same figures as `blocked=disk:12.0s,place:3.4s`:

| Reason | Meaning |
|---|---|
| `place` | Every place of the class was in use |
| `checkout` | This checkout already held a place, or had an earlier run waiting, under `one_per_checkout` |
| `queue` | A place was free, but an earlier run was still waiting |
| `cpu` | A place was free, but the CPU rule refused the run |
| `memory` | A place was free, but memory was under `slots.min_free_mb`, or under pressure with `cpu.conf` |
| `disk` | A place was free, but the run's disk claim did not fit |
| `same-run` | An identical cached command was running on the same files |

`wk slots` lists each class with its capacity, the holder of each place, the waiters in queue order and the last five runs, then the count and the newest line of `missed.log` and `errors.log` from the last 24 hours. `wk slots --json` prints the same as one JSON document. It reads the places without taking one. A run that waits for an identical cached run is listed after the queue with `(same-run)`, and has `"blocked_by": "same-run"` in the JSON. It is not in the queue, so it does not count in `new_run`.

Each class in that document also has `new_run`, which answers for a new run from a checkout that holds no place: `{"starts_now": true}`, or `{"starts_now": false, "blocked_by": "cpu"}`. `blocked_by` is `place` (every place is held), `queue` (earlier waiters come first), `cpu` (see "The CPU rule"), `memory` (`slots.min_free_mb`, or memory pressure under `cpu.conf`) or `disk` (`disk.toml`), and names the first rule in admission order that refuses. It is the same code that admits a run. It claims no place, ticket or disk space, keeps no CPU reading and creates no file; its disk reading drops the claims of dead runs, as `wk disk status` does. A CPU reading takes `wk slots` one second when no fresh one is kept. `wk slots` waits for the lock of each class and of the disk ledger, which a run holds for one pass, so a stopped process that holds one also stops the query. The answer is true for the instant it was read.

### How the places performed

```bash
wk stats --since 2026-10-17 --until 2026-10-26
wk stats --json
```

`wk stats` reads wk's own logs and reports how the places and the warm creates performed between two local dates, both days included. Without `--since` or `--until` that side of the range is open. It reads `runs.log`, `missed.log` and `errors.log` in the slots directory, and `hook.log` of every repository under `WK_HOME`. A run's start is its end minus its run time, and it was queued its wait before that. The report has these parts:

- For each class: the runs, the nonzero exits (a signal such as `SIGTERM` counts as one), and the total, median and 90th percentile of the waits and the run times.
- For each class: the total CPU hours, and the mean cores, which is the CPU time divided by the run time. Both cover only the runs whose line has `cpu=`. A line without it, such as one from an older wk, is unknown and does not count as zero. In `--json` this is `cpu`, with `runs` (how many carry it), `total_hours` and `mean_cores`; the last two are `null` when no run carries it.
- For each command in each class, grouped by the subdirectory of the worktree (`backend`, `packages/core`, or `.` for the top level) and the command with its whitespace collapsed: the same figures, ranked by total wait.
- For each class, what the runs waited for, from `blocked=`. Lines from a wk before this field count as "no reason recorded".
- The overlap of the waits: the agent time spent waiting, the wall-clock time in which at least one run waited, and the most runs queued at once.
- The waits over 10 minutes, their count and total, and the commands that held the class's places while one of them went on, ranked by the time held inside those waits. Overlapping waits are merged first, so a run is counted once for the time it held a place.
- Repeats: a command issued again in the same directory within 10 minutes of the previous run of it ending, with how many followed a nonzero exit.
- Gate cache hits (see "Skip a gate that already passed"): their count, the run time of the passes they stood in for, and the commands they were for. A hit ran nothing, so it is left out of the classes and the repeats above. The wait a hit saved is not counted, because it depends on who held the places at that time.
- `missed.log` lines counted by reason, and the hook's deadline misses in `errors.log` with the lowest and highest latency.
- For each repository, the warm creates from a pool slot, from the template, and unattributed: count, total, median and 90th percentile. Since 2026-10-26 the hook ends each warm line with its source, `<time> warm <path> in <seconds>s from pool` or `from template`, and stats counts the create there, whatever other creates were open. A warm line the hook wrote before then ends at the seconds, and stats reads it as before: it is matched to its `WorktreeCreate` line by the worktree's name, and the create is from the pool when a `claim pool slot` line comes between the two, and from the template when a `worktree add --no-checkout` line does. Those lines name no create, so when another create was open at any time between the two lines, the old warm create is unattributed. An old warm line with neither source line, both, or no `WorktreeCreate` line is unattributed too. In the logs from before 2026-10-26 most creates of a fan-out overlap, so there the unattributed group can be the largest. Unattributed creates are pool or template creates whose source the log cannot separate, so a pool or template count of none does not mean that none happened: the text then says "none attributed".

The text shows the head of each ranking; `wk stats --json` prints every row as one JSON document. A `runs.log` line that cannot be read is counted as unreadable and left out. The subdirectory comes from the path, since the worktree may be gone: the part after `.claude/worktrees/<name>/`, else the part after a directory named like a repository with a config in `WK_HOME`, else the longest subdirectory seen in those paths that ends it (a landing trial copy under `/tmp`).

### The hook

`wk hook pre-tool-use` sees every `Bash` call before it runs. When the command holds a gate spelling of the repository's slots file, the hook returns the command with `<wk> run --slot <class> [--trim <path>]... -- ` inserted before that gate, and changes no other byte:

```
cd web && bunx tsc --noEmit && bun run lint && bun run build
cd web && /Users/me/go/bin/wk run --slot check -- bunx tsc --noEmit && /Users/me/go/bin/wk run --slot check -- bun run lint && /Users/me/go/bin/wk run --slot heavy --trim web/.next/cache -- bun run build
```

It parses the command as bash, with `mvdan.cc/sh/v3`, and rewrites a gate in any statement position: after `&&`, `||`, `;`, `|` or `&`, and inside `( )`, `{ }`, `if`, `while`, `until`, `for` and `case`. It leaves a gate alone inside a word (`$( )`, backticks, `<( )`, the string of `bash -c`), inside a function body and after `time`, and it leaves the whole command alone when it does not parse or already holds `wk run`. In a pipeline only the first gate gets a place, because two gates could wait for each other. A call of a shell function that the command declares, a gate after an assignment of `HOME` or `WK_HOME`, and a shell that reads its commands from a here document or a pipe also stay as they are. Options before the subcommand do not hide a gate: `go -C backend test ./...` gets the place of `go test`. Each spelling it leaves alone goes to `missed.log` with the reason, so the list of spellings can grow from evidence. A rewritten call also gets a `Bash` timeout of 600,000 ms, Claude Code's maximum, so a gate that waits for a place is not moved to the background after the default two minutes.

The hook always exits 0. It returns nothing when there is no slots file, when nothing matches, or when its own deadline (`hook.timeout_ms`) has passed, and it logs its own failures to `errors.log`. The one exception is `hook.fail_open = false` with a slots file it cannot use: it then refuses every `Bash` call with a JSON deny, still with exit 0, until the file is fixed.

### The two config files

Both files are optional. Without `~/.wk/machine.toml`, `wk run` runs every command unslotted with one line on stderr. Without `~/.wk/<repo>.slots.toml`, the hook rewrites nothing.

`~/.wk/machine.toml` holds the classes for the whole machine:

```toml
[slots]
dir = "/Users/me/.wk/slots"
order = "fifo"
max_wait_seconds = 0
min_free_mb = 0

[slots.heavy]
capacity = 1

[slots.check]
capacity = 2
```

`~/.wk/<repo>.slots.toml` holds one repository's gate spellings. It is a file of its own, and not a table in `~/.wk/<repo>.toml`, because a binary older than this feature never reads it: an unknown table in the repository's config would make that binary refuse the whole file and fail every worktree request.

```toml
[hook]
fail_open = true
timeout_ms = 200

[[slots.match]]
spelling = "bun run build"
class = "heavy"
trim_after = ["web/.next/cache"]

[[slots.match]]
spelling = "bunx tsc"
class = "check"
```

The dials, with the values ezhomesteading uses:

| Dial | File | Value | What it does |
|---|---|---|---|
| `slots.dir` | machine | `<WK_HOME>/slots`, written out as an absolute path | Where the places, the queue and the logs live |
| `slots.order` | machine | `fifo` | `fifo` admits in arrival order; `any` takes no ticket, and any waiter may take a free place |
| `slots.max_wait_seconds` | machine | 0, no limit | Above 0, a wait of that length ends with exit 75 |
| `slots.min_free_mb` | machine | 0, off | Above 0, a waiter also waits until free, inactive and speculative memory (`vm_stat`) reaches it. It is read when a run asks for a place and not while runs hold one, so it delays a start and does not bound a peak; see "The memory floor" |
| `slots.<class>.reserve_mb` | machine | 0, off | One run's peak memory, as an estimate. Under `slots.min_free_mb`, each holder of the class that started less than 60 s ago counts against free memory by this much |
| `slots.heavy.capacity` | machine | 1 | Runs of class `heavy` at once |
| `slots.check.capacity` | machine | 2 | Runs of class `check` at once |
| `slots.match`, class `heavy` | slots file | `next build`, `bun run build`, `bun run e2e`, `playwright test`, `go run ./cmd/lintgate`, `bunx next build`, `bunx playwright test` | The spellings that take a heavy place |
| `slots.match`, class `check` | slots file | `tsc`, `bunx tsc`, `eslint`, `bun run lint`, `vitest`, `bun run test`, `go test`, `bunx eslint`, `bunx vitest` | The spellings that take a check place |
| `trim_after` | slots file | `["web/.next/cache"]` on `next build`, `bun run build` and `bunx next build` only | The `--trim` paths the hook writes |
| `hook.fail_open` | slots file | `true` | `false` refuses every `Bash` call while the slots file is broken |
| `hook.timeout_ms` | slots file | 200 | The hook's own deadline; past it the hook returns nothing |
| `cache` | slots file, on a `[[slots.match]]` entry | `false` | `true` lets `wk run` skip the gate on a tree it passed on (see "Skip a gate that already passed") |
| `cache.ttl_hours` | slots file | 24 | How long a stored pass counts |
| `cache.env` | slots file | `[]` | Variables, past `PATH`, whose values are part of the cache key |

No class name or spelling is built into wk. An unknown key in either file is an error, so a typo never drops a gate in silence. A spelling may be listed once only, a class name may hold only letters, digits, `-` and `_`, and a `trim_after` path must be relative and hold no `..`, `cache.ttl_hours` must be above 0, and each `cache.env` entry must be a variable name.

### One place per checkout

`$WK_HOME/checkout-limits.conf` is optional. It raises a class's capacity and lets one checkout hold at most one of its places. It is TOML, under another extension on purpose:

```toml
[slots.swift]
capacity = 2
one_per_checkout = true
```

For a listed class, `capacity` replaces the one in `machine.toml`. It must be that number or more, the class must exist in `machine.toml`, and `one_per_checkout` must be `true`. Keep the `machine.toml` capacity at the number that is safe without this limit. **An older wk ignores the file and uses the `machine.toml` capacity.** Such a binary also does not know the limit, so its run can take a place while a newer run from the same checkout holds one, within the `machine.toml` capacity only. It also does not look at the added places.

A checkout is the git worktree root of the directory `wk run` starts in, or that directory itself outside git. wk knows it by the folder's device and inode, so every path to one folder is one checkout. Each linked worktree is a checkout of its own.

A run counts every holder of the class, also one on a place above the current capacity, admitted under an earlier file. A waiting run reads `machine.toml` and `checkout-limits.conf` again on each pass, and keeps the last pair it read if `machine.toml` is then unreadable or no longer has its class. So while the limit is in force, no run joins its own checkout's holder. Removing or breaking the file ends the limit, but holders still count against the `machine.toml` capacity.

A run whose checkout already holds a place, or has an earlier run waiting, waits and says so. It keeps its place in the queue, and runs from other checkouts pass it while it cannot take a place. A holder that is killed frees its place. Under `order = "any"` there is no queue, so the only rule is the one place per checkout. A waiting run from an older wk counts as any other waiter. It cannot take the added places, so a newer run behind it can wait while one of them is free. In the other direction, an older waiter counts every earlier waiter as ahead of it, so a newer run that waits for its checkout can make an older run from another checkout wait while a place is free. Both waits end when a holder ends. To avoid them, upgrade every wk on the machine before you add the file.

Save the file by rename: write a new file beside it, then move that over it. A file saved in place can be read half-written, and a waiting run then drops the limit for that pass. With no file, or for a class it does not list, the capacity is the `machine.toml` one and there is no checkout rule; holders on places above that capacity still count, so after you lower a capacity a new run also waits for them. If the limits file cannot be read, is a symlink to a missing file, or breaks a rule above, no part of it applies: `wk run` says so, writes a line to `errors.log` and uses the `machine.toml` capacity. `wk slots` shows the capacity in force, the limit and each held place, also one above the capacity, and `wk slots --json` gives `one_per_checkout` for each class and `limits_error` for a rejected file.

### The memory floor

`slots.min_free_mb` is read once, when a waiter asks for a place. Nothing reads memory while a run holds its place, and wk never stops or pauses a run. So runs admitted within a few seconds of each other all pass the same reading, before any of them has taken memory, and then grow together. On 2026-12-10, on a Mac mini with about 34 GB held by another process, six web builds at heavy capacity 3 started at 13,074 MB free, over a floor of 8,192 MB, and took free memory to 5,013 MB. One web build took about 2,700 to 2,950 MB and reached its peak about 30 s into a 36 s run (`docs/bench/ANALYSIS.md`, `docs/bench/data/D-capacity-samples.csv`).

`reserve_mb` on a class closes that gap. A waiter needs free memory less `reserve_mb` for each holder of its class that started less than 60 s ago to stay at or over the floor. After 60 s a holder's growth is already in the `vm_stat` reading. With `reserve_mb = 3000` the case above admits two builds and holds the third, and heavy 2 kept free memory at 8,280 MB or more in the same run. With no holder the reserve is 0, so a reserve larger than the room over the floor makes the class run one build at a time and never makes it wait for nothing. On a quiet machine the reserve costs no wait: at 27,031 MB free, two young holders still leave 21,031 MB over a floor of 8,192. An estimate that is too low lets the floor be passed by less than before. One that is too high makes builds wait while memory would have held. Without `slots.min_free_mb` the reserve does nothing. The wait line names it:

```
wk run: waiting for a heavy place: 13074 MB free less a 6000 MB reserve for 2 heavy runs under 60 s old, under slots.min_free_mb 8192
```

A wk older than this key refuses the whole `machine.toml` when it meets `reserve_mb`, and then runs every `wk run --slot` unslotted, with `unknown keys: slots.heavy.reserve_mb` on stderr. The command still runs, but every cap on that machine is gone. Upgrade wk on every machine that reads the file before you add the key.

### The CPU rule

Places limit each class alone. `$WK_HOME/cpu.conf` adds one limit across all classes, on the cores that are busy on the whole Mac, so that it also counts work outside wk. It is TOML, under this extension for the same reason as `checkout-limits.conf`. With no file there is no rule.

```toml
max_busy_cores = 13   # required, above 0: cores that may be busy, this run included
niceness = 10         # optional, 0 to 19: the priority the command starts at

[slots.check]
cores = 2             # optional per class, above 0: cores one run is expected to use; 1 when absent
```

A waiter takes a place only when `max(cores busy now, cores held by every class) + its own cores` is at or under `max_busy_cores`. Cores held is the sum of `cores` over every place held in any class, so a run that started a moment ago counts before it is busy. Other classes are read from their place files without a lock: a record counts while its `wk run` or its command is alive. The CPU rule never refuses a run of a class with no place held, so work outside wk cannot stop every run. The arrival order still applies: a class with `n` free places looks at its first `n` waiters only, with this rule or without it, so `n` waiters that cannot start for their own reasons hold up the ones behind them. Waiters among those `n` may start out of arrival order, as under `slots.min_free_mb`: each needs room for its own cores only. The rule is read after the place and order checks and before memory and disk.

`cores busy now` is the share of time the processors were not idle, times their number. `iostat` measures it over one second. One reading serves every waiting run, and a new one is taken when it is 2 s old. The load average is not used. It counts threads that are ready to run, and on a Mac with 15 cores it has read above 100 while about 10 cores were busy.

The same file makes wk hold new runs while the kernel reports memory pressure (`kern.memorystatus_vm_pressure_level` above 1). A run still starts when no wk run holds a place in any class.

A reading comes too late for runs that start together, so give each class that uses several cores its `cores`. With the default of 1, eight runs of four threads each that arrived together all started under `max_busy_cores = 13` on a Mac with 15 cores. With `cores = 4`, three ran at a time.

The limit is not exact. Runs of two classes are admitted under different locks, so two can pass at the same instant and go over `max_busy_cores` together. A class with nothing running starts one run whatever the CPU does.

```
wk run: waiting for a check place: 13.6 cores busy now, 12 held by wk runs, 2 more for this run would pass max_busy_cores 13 (cpu.conf)
wk run: waiting for a check place: places are free; 2 earlier runs ahead of this run
```

`niceness` applies to a run that holds a place. The command and everything it starts have it from the first instruction. wk never raises a priority.

A waiting run reads `cpu.conf` again on each pass in which a place is free for it. If the file has an unknown key, names a class that `machine.toml` lacks or has a bad value, no part of it applies: `wk run` says so once and writes a line to `errors.log`, and `wk slots` shows it (`cpu_error` in JSON). If the CPU reading fails, only the CPU limit is off. If the places of another class cannot be read, the run is admitted.

`wk slots` shows the whole Mac at that moment, and `wk slots --json` gives it as `machine`: `cores`, `busy_cores`, `memory_pressure` and `free_mb`. Each is `null` when the reading failed. A CPU reading takes a second, so `busy_cores` is also `null` without `cpu.conf`, unless a run recorded a reading in the last 2 s. A program that places work, such as an assignment harness, can read this and each class's `new_run` instead of the load average.

### What a run owns

`wk run` follows the processes its command starts. One belongs to the run when it was seen as a child of one that already did, or when it lost its parent and carries the run's mark in `WK_RUN_TREE`. The mark alone claims nothing that still has a parent, so a worker that a server started for the run stays the server's. It counts as the run's only when the server also gave it up to macOS as an orphan with the run's environment. The first way looks 0.1 s after the start and then each second. An orphan that no look saw and that shows no mark is missed, with what runs under it: it keeps running, `--reap` does not end it and nothing names it. macOS hides the environment of its own programs, such as `sh` and `sleep`, and a program can overwrite its own. A process that a debugger has attached to is not taken as a child, because macOS shows the debugger as its parent.

| The run | What wk does with processes still there |
|---|---|
| Cancelled: `wk run` got `SIGINT`, `SIGTERM`, `SIGHUP` or `SIGQUIT`, and the command did not exit 0 | Sends each `SIGTERM`, then `SIGKILL` after 3 s or on a second signal. A process in a session of its own is left and named: a daemon opens one, and others can use it |
| Run with `--reap` | The same after any end, sessions of their own included |
| Any other | Nothing. It names them on stderr |

wk signals only processes that belong to the run by these rules. Each signal follows a reading that shows the same process number with the same start time. `runs.log` gets `ended=<n>` and `left=<n>`, and the receipt `processes_ended` and `processes_left`.

A slot place stays taken while its command runs, also when its `wk run` was killed and could not end it. `wk slots` says so for that place.

`wk stop <pid>` ends one run, named by the pid that `wk slots` shows. It works for a run that holds a place or waits for one. It refuses a run of another checkout unless `--any-checkout` is given. When the `wk run` is gone and only its command runs, `wk stop` ends the command and what it started, and names what it leaves in a session of its own. A run with no slot class has no record, so `wk stop` does not know it. Send `SIGTERM` to its `wk run` to end it. `wk stop` also ends a run that waits for an identical cached run (`same-run`). The run it waits for goes on, and the stopped run records no pass.

### Skip a gate that already passed

`wk run` can skip a gate that already passed on the same tree. This is off by default. A `[[slots.match]]` entry turns it on with `cache = true`:

```toml
[[slots.match]]
spelling = "bun run lint"
class = "check"
cache = true

[cache]
ttl_hours = 24
env = ["NODE_ENV"]
```

`wk run` finds the repository of its directory, reads its slots file and takes the longest spelling that the command starts with, as the hook does. When that entry has `cache = true` and is of the run's `--slot` class, the run is cached. The permission twins do not change, because the rewritten command is the same.

The key of a cached run is a SHA-256 of these parts: the tree that `git add --all` would commit, which holds every change and every untracked file that is not ignored, also in a folder that the sparse patterns leave out and under a skip-worktree or assume-unchanged mark; the absolute directory; the exact argv; `PATH`; and each variable that `cache.env` names, set or not. An ignored file (`.env`, `node_modules`, a build output) is not part of the key, so a gate that reads one can pass from the cache after that file changed. Add such a value to `cache.env` when it comes from a variable, and leave `cache` off on a gate that reads ignored files that change. A checkout that holds another repository with files in it, as a submodule or a nested clone, does not use the cache, and the run says so. A run that got a signal is never stored. The tree is written through a private index, `wk-cache-index` in the workspace's own git directory, under a lock, so the real index never changes and two gates of one workspace can hash at once. Each hash starts from a copy of the real index. On 2027-01-01 that took 20 to 50 ms more than an index that was kept from the last run, 0.13 s in a checkout of 30,000 small files. Untracked files go into the object database as blobs, as `git add` does.

Only a pass is stored, as `~/.wk/<repo>/gate-cache/<key>.json`, and only when the tree after the run is still the tree before it. A pass on a tree that changed while the gate ran proves nothing about either tree. An entry counts for `cache.ttl_hours` (24 by default), and each new pass removes the entries older than that. A failure always runs again.

A hit starts nothing and takes no place. It exits 0, prints one line on stderr and writes a `runs.log` line with `cached=1` and the stored run time as `saved=`:

```text
wk run: cached pass from 2026-12-06T21:14:26-05:00 (ran 12.3s); set WK_RUN_NO_CACHE=1 to run it
```

The gate's own output is not stored or replayed. To run the gate anyway, set `WK_RUN_NO_CACHE=1` in its environment. A gate of the landing worker (`WK_RUN_SAY_START` set) is never cached. A failure to hash the tree or to store a pass prints one line, goes to `errors.log`, and the run goes on uncached, so the cache can never turn a gate red or green.

A binary older than this feature refuses a slots file with `cache` in it as an unknown key, and with `fail_open = true` its hook then rewrites nothing. Install a release with the cache before you add the key.

To measure it, note the date you turn it on, then compare `wk stats --since <date>` with the same number of days before it. The baseline of 2026-12-06, over 2026-11-11 to 2026-12-06 (4,793 runs): 963 runs passed again after a pass of the same command in the same directory within 10 minutes, for 1.95 h of run time and 0.24 h of wait. That is the most the cache could have saved, because a repeat on a changed tree is a miss. The "gate cache" part of `wk stats` gives the hits and the run time they saved.

When two processes start the same cached run on the same files at once, the second one waits for the first instead of starting. It prints one line, and then takes the first one's pass by the same key and rules as any hit. It reads its files again before it takes the pass. When the first run fails, is stopped or changes the files, each run that waited starts its own command and does not wait a second time. A wait like this ends after 10 minutes. The run then joins the queue as a new arrival, so it can lose time when the first run fails. `WK_RUN_NO_CACHE=1`, `WK_RUN_SAY_START` and a run inside another run never wait like this.

### Fail open

A gate must never turn red or green because of wk. Every failure of the machinery therefore runs the command unslotted, with one line on stderr that starts `wk run: running unslotted:` and one line in `errors.log`: a broken machine file, an unknown class, a slots directory wk cannot write, or any error in the queue. The hook fails open the same way. An error, a panic, a slow `git` or a broken slots file with `fail_open = true` leaves the command as the agent wrote it. The `|| true` in the settings entry covers the last case, a binary that has no `pre-tool-use` verb at all.

### Permission twins

Claude Code matches its permission rules against the command the hook returns, so `Bash(bun *)` does not cover `/Users/me/go/bin/wk run --slot heavy -- bun run build`. A wrapped gate would lose its allow rule, and a deny rule would stop refusing it with no sign. So `wk hooks install` writes a wrapped twin of every `Bash` allow, ask and deny rule that covers a spelling, into the original's own list. A rule with an option before the subcommand, such as `Bash(go -C *)`, covers a spelling too. It reads the rules from `~/.claude/settings.json`, the tracked `.claude/settings.json` of the main checkout and the file it writes, and writes twins only into that local file. `Bash(bun *)` gains one twin for each prefix the hook can put before a `bun` gate:

```
Bash(/Users/me/go/bin/wk run --slot heavy --trim web/.next/cache -- bun *)
Bash(/Users/me/go/bin/wk run --slot heavy -- bun *)
Bash(/Users/me/go/bin/wk run --slot check -- bun *)
```

A twin allows exactly what its original allows, because `wk run` runs the words after `--` and nothing else. The twins come from the files as they are at install time, so run `wk hooks install` again after you change the slots file or a permission rule: until then, a new spelling is wrapped without its twins. A twin whose original rule is gone is removed at the next install, and `wk hooks uninstall` removes every rule that starts with `Bash(<absolute path>/wk run --slot `. A settings source that is not valid JSON stops the install before the file is changed.

Two limits are known. A rule that starts with `VAR=value` words, such as `Bash(GOTOOLCHAIN=local go test *)`, gets no twin, because the hook puts its prefix after those words; no gate rule had that shape on 2026-10-16. And wk owns every rule of the twin shape in the local file. A rule in that shape that wk did not compute, written by hand or by the permission prompt's option to stop asking about a wrapped command, is removed at the next `wk hooks install` with no message. Put such a rule in `~/.claude/settings.json` or the tracked `.claude/settings.json`, which wk never writes.

### Install order

Once the `PreToolUse` hook is installed, the installed wk must always be built from a commit that has `wk run` and `wk hook pre-tool-use`. A binary from an older commit has neither: the `|| true` keeps every `Bash` call running, but nothing is slotted, every `Bash` call still starts one wk process, and any command that calls `wk run` itself fails with exit 2. So the order is: install or upgrade the binary, write the two config files, then run `wk hooks install`, which reads the slots file to write the twins. In ezhomesteading the binary with this feature is installed by board row 214, not by the commit that adds it.

## Share the disk

A slot limits how many builds run at once. It does not limit how much they leave behind, and a check of free space by hand does not either: ten jobs that read 40 GB free at the same moment all start. With `~/.wk/disk.toml` in place, `wk run` claims disk space before the command starts, in one ledger under one lock, and waits in the same queue while the volume cannot hold every claim. Without that file nothing changes.

```toml
path = "/System/Volumes/Data"      # any path on the volume to watch; default: WK_HOME
floor_mb = 12288                   # no claim may take free space under this
resume_mb = 20480                  # no effect in this wk; wk 0.8.0 and older need it
outside_mb = 10240                 # what programs outside wk may write meanwhile
default_mb = 1024                  # the claim of a class with no entry below
quiet_minutes = 60                 # cleanup leaves anything newer alone
protect = ["/Users/me/work/approved"]   # cleanup never touches these

[classes.heavy]
reserve_mb = 3072

[classes.xcode-phone]
reserve_mb = 6144
set_aside = true                   # kept free for this class while none of its jobs run

[go_cache]
max_mb = 2048                      # trim each private GOCACHE to this after the job
default_max_mb = 30000             # optional: trim the cache no job names to this, on the gc schedule

[scratch]                          # optional: an external drive for output that can be made again
path = "/Volumes/scratch"
volume_uuid = "..."                # from: wk disk volume /Volumes/scratch
```

The space left for a new job is the free space, less every live claim, `outside_mb`, and what the `set_aside` classes have not claimed yet. A job starts when its own claim fits in that space above `floor_mb`. The answer is for that job only: one job that does not fit does not stop a smaller one. A `set_aside` class ignores `outside_mb` and its own set-aside, and still stops at `floor_mb`. In the example a heavy job needs 31 GiB free while no other job runs, and the phone build needs 18.

`resume_mb` has no effect. wk 0.8.0 and older used it: after they refused a job of ordinary size they shut the gate for every ordinary job until that much was left. wk still refuses a file in which `resume_mb` is under `floor_mb` plus the largest ordinary claim, because those versions refuse it and then run without any claim. They may run beside this one on the same folder. The `held` file they write there has no effect on this version, and in `wk disk --json` the field `held` is always `false`.

A claim counts in full until its job ends, because wk cannot tell how much of it the job has written. It ends when the job ends. If `wk run` is killed and its command lives on, the claim stays until the command ends too. Both are matched by process id and start time, so a new process with an old id keeps nothing alive. A process that outlives both is not counted. wk never pauses or stops a running job: a job that writes more than it claimed is held only by `outside_mb` and the floor. On a disk with no space left to write a claim, jobs wait.

A `wk run` inside another one draws on the outer claim first and asks the gate for the rest. The only inner job of an outer one starts even when the gate refuses, because the outer job waits for it.

`go_cache.max_mb` acts on a cache that a job names. `go_cache.default_max_mb` acts on the cache Go uses when nothing names one: `$GOCACHE` of the gc job, else `~/Library/Caches/go-build`. A place set with `go env -w` is not read. `wk gc scheduled` trims it, so it needs `wk gc schedule install` or `wk init` once. Entries used in the last 4 hours stay, so the cache can be larger than the limit after a busy day. wk 0.8.0 and older refuse a file with this key and then run without any claim, so add it after every wk on the machine is new.

Two things can make a job wait long. A large job can be passed by smaller ones: a waiting job holds no disk space, so as long as running jobs keep the space under its claim, it waits, with no time limit unless `slots.max_wait_seconds` is set. wk does not stop the small jobs to make room for it. In the default `fifo` order, a waiting job also keeps one place of its class, so later jobs of the class wait behind it unless another place is free. A job with a `--disk` size larger than the volume is refused with exit 75.

```bash
wk disk                                    # free space, claims, and whether a new job starts
wk disk check --class heavy                # exit 0: would start now; exit 75: would wait
wk run --slot heavy --disk 6000 -- make    # a job that needs more than its class
wk disk hold --pid 4711 --need 8000        # claim for a job that wk did not start
```

A supervisor that has its own number for free space should call `wk disk check` in its place, so that the numbers are in one file.

### Clean up build output

`wk disk plan` is a dry run. It finds five kinds of output by their content: a Next.js build, its cache, a Go build cache, Xcode intermediates and `node_modules`. It says for each one why it can go or why it stays. `wk disk apply <plan>` carries out that plan, or with `--only 1,4` a part of it.

```bash
wk disk own ~/work/night/lane-3 --owner lane-3 --caches   # register; idle caches may go
wk disk done ~/work/night/lane-3 --owner lane-3           # finished: idle build output may go
wk disk plan ~/work/night
wk disk apply 20261222-130805-2a6afdb3
```

Everything outside those five kinds stays, and so do built apps and archives. A build that was renamed to save it stays too, because wk goes by the name as well as the content. A piece of the five kinds stays too when any of these is true:

- No registered run owns it, or its run is active and did not allow caches to go.
- Its owner or `protect` keeps it.
- A process has a file or its working directory in the project around it, or a live claim points there.
- It holds something its tool did not write there: an unknown name at its top, a checkout, a built app, a patch, a database or a signing key.
- Git tracks a file in it, or git does not ignore it. A Next.js build or `node_modules` outside every repository also stays.
- A symlink in the run points to it (wk does not see a link from elsewhere on the disk), another volume is mounted in it, or a part of it cannot be read.
- Something in it changed in the last `quiet_minutes`, or an hour more for a Go cache, which can be in use with an hour-old mark.

A registration belongs to the folder and not to its path, so a new worktree at the same path starts without an owner. `wk disk own` again adds to the `--keep` list and never shortens it. A path in `protect` that is not there stops the cleanup with an error.

`apply` checks all of this again for each piece, and keeps a piece that changed after the plan. It writes the step to a journal, renames the piece beside itself, looks once more for a process that opened it, and only then deletes. After an interruption, run the same `apply` again to finish it. `wk disk` names any unfinished one.

Sizes come from APFS. `private` is what a delete gives back at once. `allocated` is what `du` prints, and it counts the shared blocks of a cloned file once for every clone. The plan prints an estimate, and `apply` prints the private bytes it removed next to the change in free space, which other programs move too.

### An external drive

`wk run --scratch` checks that the volume with that UUID is mounted at `scratch.path`, before the wait and again right before the command starts, and gives the command its path as `WK_SCRATCH`. Before the wait, it also creates, reads back and removes a small file in `scratch.path`, from a second `wk` process with a limit of 5 seconds, and it does this again after a wait. A signal during that test ends `wk run` at once, and the command does not start. The volume check alone is not enough: macOS can report the volume and then hold or refuse every open until the app has permission for removable volumes. When the drive is missing, when an ordinary folder has its name, or when the test file fails or takes too long, the command does not start and `wk run` exits 75. It never uses the internal disk instead. The message gives the reason, such as a full or read-only drive. For a permission error or a timeout, allow the app that started `wk` under System Settings > Privacy & Security > Files and Folders (Removable Volumes). macOS may be showing a prompt for it. A test that was killed can leave a `.wk-probe-<digits>` file; the next test that succeeds removes those older than an hour. `wk disk` runs the same test and reports `MISSING` or `UNUSABLE`; `wk disk check` answers only for disk space and does not test the drive. Any other fault of the ledger prints one line and runs the command without a claim. wk does not watch the drive while the command runs. If it is unplugged then, the command gets the write errors.

### Go back

Delete `~/.wk/disk.toml` and `wk run` admits by slots alone, from the next job on. The ledger, the plans and the journals are in `~/.wk/disk/` and nothing else reads them. wk 0.3.5 and older ignore the file.

## Path leases

Two agents in two worktrees can edit the same file, and the clash shows only when the branches land. Path leases stop the second edit when it is made. Each workspace claims a board row, takes a lease on the paths in that row's "Files it owns" cell, and a `PreToolUse` hook refuses every edit to a path that another workspace leases. Leases are off until `leases.enabled = true` is in the repository's config.

### The claim

```bash
wk claim 12             # lease the paths of row 12's "Files it owns" cell
wk claim --none         # claim no path, for a session that reads and does not edit
wk lease add web/x.ts   # lease one more path; a trailing / leases a directory
wk release              # drop the claim and every lease
wk status               # every claim, its row and its leases
```

Every session runs `wk claim <row>` or `wk claim --none` in its workspace before its first edit. With leases on, the hook refuses any edit from a workspace that has not claimed. `wk claim` reads the board named by `leases.board` in the main checkout and finds the row's cell by the column header "Files it owns". Each backtick token becomes a lease: an exact path, a directory (a trailing `/`, `/**` or `/**/*`), or a glob with `*`, `?` or `**`, which is expanded against the files git tracks in the workspace. A square bracket is part of the name, so `app/[slug]/` and `app/[...rest]/page.tsx` are ordinary paths. Every token it cannot read (prose, a path starting with `~` or `/`, a path with `..`, a glob that matches nothing) is printed as `unread:`, and only what it read is leased, so a cell written as prose leases nothing and says so. A claim is refused when one of its paths overlaps a lease another workspace holds, and the refusal names that workspace's row and directory. Running the same claim again succeeds and prints the claim it found. A workspace holds one claim at a time, so a second row needs `wk release` first. A lease has no time limit; it ends with `wk release`, or when its worktree is removed.

The leases live in `~/.wk/<repo>/leases.json`. Each change takes an exclusive lock on `~/.wk/<repo>/leases.lock`, rewrites the file and renames it into place, so a crash leaves the old file or the new one. Readers take no lock. The file records the repository's git directory, and wk refuses a store that belongs to another repository with the same name.

### The hook

`wk hooks install` adds two `PreToolUse` entries while `leases.enabled` is true, and removes them when it is false. Both run `wk hook lease --repo <main checkout>` with a timeout of 5 seconds.

- The first matches `Edit|Write|MultiEdit|NotebookEdit` and carries `"onFailure": "block"`, so Claude Code (2.1.295 or later) refuses the edit when the hook cannot run at all: a missing binary, a crash or a timeout.
- The second matches `Bash` and ends in `|| true`, without `onFailure`, so a missing or older binary leaves `Bash` free and the binary can always be installed again.

The hook refuses an edit, with a reason that says what to do next, when the workspace has not claimed, when another workspace leases the path, when the path is in `leases.single_writer` and this workspace does not lease it, and when the path is in another worktree of the repository than the session's own. A session whose directory is in no worktree of the repository may write into none of them. A path outside every worktree of the repository is allowed. The hook reads `leases.json` itself and runs no git. It reads each path as the kernel does: it follows every symbolic link, a dangling one included, before it applies a `..` that comes after it, and refuses a path with a link loop or a link it cannot read. So `/tmp/x` and `/private/tmp/x` are one path on macOS, and a link into another worktree is judged where it leads. Each path is also judged with its last component not followed, because `rm`, `mv`, `ln` and `git rm` act on a link itself: the parent is read through links first, with each `..` applied after the link before it, and only the last component is kept as written. For the edit tools a third spelling is judged, the path with each `..` removed by text first, as a tool that cleans its path before it writes would. In `Bash`, git cleans its pathspecs by text, so a `git rm` or `git mv` operand with a `..`, or a `git rm` operand with pathspec magic (a leading `:`), is refused; the other programs tested on 2026-10-17 (`cp`, `install`, `rsync`, `tee`, `touch`, `ln`, `dd`, `truncate`, `mv`, `tar`, `python`, `perl` and `sed`) write where the kernel resolves. Any spelling refusing refuses the call. A `cd` to a directory with a `..` is followed both ways too, to the directory a logical `cd` reaches and to the one the kernel reaches through links. On a volume that ignores letter case, as APFS does by default, the hook compares paths in lower case, so its messages name them in lower case, and it refuses a path with a non-ASCII character below the worktree, whose other Unicode spellings it cannot compare. It measured 20 ms or less over 20 runs on 2026-10-17. Each refusal is a line in `~/.wk/<repo>/hook.log`.

The guard fails closed. With leases on, a config file wk cannot read, a store wk cannot read, input it cannot parse, or a failure inside the hook refuses the edit, because an edit that passes by mistake is a silent clash, and a refusal costs one message. The hook always exits 0 and refuses by printing Claude Code's deny on standard output, so a non-zero exit never blocks a call by accident.

A worktree not made by `wk new` or by the `WorktreeCreate` hook has no `.claude/settings.local.json`, so the guard is absent in it. Add `.claude/settings.local.json` to `template.copy_files` so that `wk new` copies the hook into each workspace. A workspace keeps the settings it was made with: one made before `leases.enabled = true` has no lease hook, and one made before leases were turned off keeps it and logs an allow line for each call. After turning leases on or off, run `wk hooks install`, which writes the main checkout's and the template's file only, then copy the main checkout's `.claude/settings.local.json` into each existing workspace, or remove and make each workspace again.

### Bash coverage is partial

The `Bash` entry walks the command's words and refuses the write spellings it recognises when they reach a leased path: the `>` redirections, `rm`, `touch`, `tee`, `mv`, `cp`, `sed -i`, `git mv`, `git rm`, the git commands that rewrite the whole worktree, and more. A command it cannot read is refused whole: any `$`, backtick, parenthesis, brace, bracket, `*`, `?`, backslash or non-ASCII byte, a subshell, a shell function, a `case`, an `xargs` with a writing verb, `patch`, `find -exec`, or a shell reading standard input. A command with no write target the walk recognises is allowed without reading the store, and so is a single `wk` command with no operator or redirection, so `wk claim` is never locked out. `wk run` is the exception: the walk reads the command after its `--`, and the file of `--receipt`, by the same rules.

The walk is a list of known spellings, so a program it does not know writes unseen: `make`, `go fmt`, `go generate`, `npm install`, `curl -o`, `unzip`, `mkdir -p`, `chown`, a script run by name (`./script.sh`, `python3 f.py`), `perl -e` and `ruby -e` programs without parentheses, and wrappers outside its table such as `flock`, `watch` or `npx`. An alias or function from the shell profile is not seen either. The `Edit`, `Write`, `MultiEdit` and `NotebookEdit` entries name their file, so they have no unknown spelling; each edit is judged at the path as written and cleaned by text, and at its kernel path, as above.

The known over-refusals each cost one message. A command with `$` or a glob anywhere is refused even when it writes nothing leased; a `cd` makes a later relative target count in both directories; a whole-tree git command such as `git pull` or `git merge` is refused while any other workspace holds a lease; a write through a symbolic link that sits in a directory another workspace leases is refused, even when the write lands somewhere free; and a `git rm` or `git mv` operand with a `..`, or a `git rm` operand starting with `:`, is refused even when it names a free file.

### The ledger files

In a repository whose `leases.single_writer` lists `HANDOFF.md` and `PASSOFF.md`, the lead session writes them from the main checkout under a lease of its own: `wk claim --none` there once, then `wk lease add HANDOFF.md PASSOFF.md` before it writes. While the lead holds them, another workspace's edit to either file is refused, and the lead's `wk release` frees them. A builder in a worktree cannot write the main checkout's copy in any case, because the hook refuses an edit into another worktree than the session's own.

## Land work through the queue

In a repository with `landing.enabled = true`, an agent lands its work with `wk submit` and never runs `git commit`, `git merge` or `git push` in a workspace. The landing commits are written by wk, each with the message `row <n>: <message>` in lowercase, the author from `git config`, and no trailer.

```bash
wk submit -m "add the page"          # the working tree becomes a changeset; prints its id
wk submit -m "add the page" --row 12 # the row prefix; without --row it comes from wk claim
wk submit -m "..." --review "audit 2" # the review a repository with require_review asks for
wk sync                              # move the workspace to the landing tip, work carried across
wk land                              # the landing tip against main, and what blocks a fast-forward
wk land --apply --expect <hash>      # fast-forward main to the landing ref and push it
wk status                            # every claim, then every changeset with its state
wk status --json                     # the same facts as one JSON object, for a program
```

`wk status --json` prints one object:

- `leases`: `enabled`, and each claim with its `root`, `row`, `claimed_at` and `leases`.
- `landing`: `enabled`, `ff_main`, `push` and the names of the `gates`, from the effective config.
- `ref`: the landing ref's `name` and `tip`, the `base` branch and its `base_commit`, the `note` `wk status` prints, `base_behind` (why the base is behind the landing ref, empty when it is not) and `remote`. `remote` has the remote's `name`, the `commit` of its tracking branch, `behind` (true when a push did not go through) and the `note`.
- `changesets`: in queue order, each with `id`, `state`, `workspace`, `message`, `commit`, `reason`, `gate`, `paths` and `on_base`. `on_base` is true only when the state is `landed`, `commit` is a full commit id, the base branch holds it and the submitted tree differs from its base's tree, so an empty submit is false.
- `pending`: the number of changesets still to land.
- `gate_run`: the last gate run or the one in flight (`state`, `batch`, `tree`, `at`, `worker_running`, `gates`, `error`), or `null`.

The plain `wk status` text does not change.

`wk submit` writes the workspace's working tree as a git tree through a private index, so tracked edits, deletions and untracked files that are not ignored are in and the workspace's own index is untouched; each included path is listed on stderr first. The changeset's base is the merge base of the workspace's HEAD and the landing tip. The changeset is appended to `~/.wk/<repo>/queue.jsonl` as `submitted`, its id is the only line on stdout, and the landing worker is started. `wk submit` refuses the main checkout, which is reserved for landing.

The worker is `wk land --loop`, a process that runs to completion: it takes `~/.wk/<repo>/landing.lock`, so one worker runs at a time, and exits when no changeset is left to land. Each pass puts the landing ref (`landing.ref`, by default `refs/heads/wk/landing`) where it can land, creating it at `main` when it is missing and moving it to `main` when `main` moved ahead of it, then takes every submitted changeset in queue order: it predicts the merge of the changeset's tree onto the tip with `git merge-tree`, and on a clean result writes the commit with `commit-tree` and moves the ref with `update-ref <ref> <new> <old>`, so a ref that moved under it is refused and predicted again on the next pass. A conflict marks the changeset `refused` with the conflicting paths. Before each swap the worker appends a `landing` line with the predicted tree, and a changeset whose tree is already the tip's tree is marked `landed` without a new commit, so a worker killed between the swap and its last line never writes the same commit twice. When `main` and the landing ref each hold a commit the other does not, the worker stops and `wk status` says what to do. A landed workspace's leases are released. The worker's log is `~/.wk/<repo>/landing.log`.

`wk sync` moves the workspace's branch to the landing tip and carries its uncommitted work across; on a conflict git's markers stay in the working tree, the paths are printed, and nothing is committed. A branch that carries commits of its own is folded first: the branch is moved back to its merge base with the tip, so the commits become uncommitted work in the tree, and they stay in the branch's reflog. The merge starts from the files on disk. When a file's staged version is not on disk, because the file is back at its `HEAD` version or gone, `wk sync` changes nothing and names the file. When the file on disk has a third version, sync carries that one and drops the staged one.

Without gates, nothing moves `main` by itself: the worker lands onto the landing ref only, and `wk status` says so. `wk land` prints the landing tip, `main`, and the dirty paths in the main checkout that a fast-forward would overwrite. `wk land --apply --expect <hash>` runs the fast-forward in the main checkout while the landing ref still holds `<hash>`, refuses a stale hash and any blocker, and then pushes `main` to `landing.remote` when `landing.push` is true.

The worker also runs on a timer, so a changeset submitted while no worker could start is landed later. Save this as `~/Library/LaunchAgents/com.github.zach-short.wk.landing.<repo>.plist`, with the paths filled in, and load it with `launchctl bootstrap gui/$(id -u) <plist>`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.github.zach-short.wk.landing.REPO</string>
	<key>ProgramArguments</key>
	<array>
		<string>/opt/homebrew/opt/wk/bin/wk</string>
		<string>--repo</string>
		<string>/Users/USER/Projects/REPO</string>
		<string>land</string>
		<string>--loop</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>WorkingDirectory</key>
	<string>/</string>
	<key>StartInterval</key>
	<integer>60</integer>
	<key>RunAtLoad</key>
	<false/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>/Users/USER/.wk/REPO/landing.log</string>
	<key>StandardErrorPath</key>
	<string>/Users/USER/.wk/REPO/landing.log</string>
</dict>
</plist>
```

## Gate each batch before it lands

With a `[[gates.run]]` list in the config, the worker gates before it lands. It takes up to `gates.batch_max` submitted changesets in queue order, once there are that many or the newest has been quiet for `gates.batch_idle_seconds`, predicts each one on top of the one before it, and runs the gates once over the final tree. On green it lands the batch in order, one compare-and-swap per changeset, then fast-forwards `main` to the landing ref when `landing.ff_main` is true and pushes it when `landing.push` is true. Each landed commit carries the tree the prediction made, and the final one is the tree the gates saw. A changeset that conflicts with the landing tip is refused as before; one that conflicts only with an earlier changeset of its batch waits for the next batch, because that earlier one may still fail.

The gates run in the trial, one workspace at `gates.trial_dir` with a detached HEAD, made by wk on first use and reused for every batch. It carries a `wk-trial` marker in its private git directory, so `wk gc` leaves it alone. For each batch the worker writes the final tree into it with `git read-tree -u --reset` and holds `~/.wk/<repo>/trial.lock` from that read to the last gate, because a build that type-checks the working tree must never see a tree half written. Each gate runs in its `dir` under the trial with `[gates.env]` added and every `gates.fresh_caches` variable pointed at a new empty directory for that run, so a cache keyed to another checkout cannot report on this tree. Before each gate the worker waits while free memory (`vm_stat`: free, inactive and speculative pages) is under `gates.min_free_mb`, and logs when it starts and stops waiting. Where `~/.wk/<repo>.slots.toml` has a spelling that matches a gate's command, the gate runs through `wk run --slot`, so the machine-wide caps of "Cap heavy gates" hold for the trial too.

A gate is `pass`, `fail` or `skip`. A gate whose `needs_env` names a variable unset in the environment the gate runs with (the worker's own, with `[gates.env]` over it) is `skip` with the reason, and a skip never counts as a pass: a run needs at least one `pass` and no `fail` to be green. A run in which every gate skipped lands nothing, and the worker stops and says why. A gate that cannot start at all, a missing binary or directory, is not blamed on any changeset; the worker stops with the error and the changesets stay submitted. A gate routed through `wk run --slot` is read the same way when `wk run` never ran its command: it exits 75 when the slot wait ran past `slots.max_wait_seconds`, and 126 or 127 when it cannot run or find the command, and in each case the gate's output is `wk run`'s own lines alone (or the line `/bin/sh` prints when the `wk` binary itself is gone). A slotted command that exits 75, 126 or 127 by itself prints output of its own, as `bun run` does for a package script that names a missing command, so it is a `fail` like any red gate: it is blamed, and the queue keeps moving. A stop for exit 75 clears by itself: the next worker, started by the timer or the next submit, gates the batch again once a slot place is free. A stop for 126 or 127 needs a person, because each worker meets the same error until the command is fixed. The landing log names a start error as one, with the gate's output, and never prints a `fail` line for it.

A gate with `timeout_seconds` (0, the default, is no limit) runs in a process group of its own, and the whole group is killed when the time runs out, children included; the gate is then a `fail` with the reason `timed out after <n>s`, blamed or bisected like any red gate. For a gate routed through `wk run --slot` the time counts from the start of the slot wait. A gate whose time ran out while `wk run` was still waiting for a place is a start error, not a `fail`: its command never ran, the time went to another workspace's run, and the next worker gates the batch again. The worker sets `WK_RUN_SAY_START` for a slotted gate, so `wk run` writes `wk run: starting <command>` just before the command starts, whether it took a place at once, after a wait, or ran the command unslotted; the command itself never sees the variable. A gate that timed out before that line is a start error, even when the line is missing because `wk run` never got as far as saying anything. After it the command ran, so a timeout is a `fail` like any other and is blamed or bisected, even when the command's own output holds a line that looks like `wk run`'s waiting line. The landing log shows the last 20 lines of the gate's output, and the failed record's reason ends with `(wk run took a <class> place after <duration>)` when the gate waited, so it says how much of the time the wait took however much the command printed. A killed `wk run` frees its place, because its places are locks the process holds.

The trial's dependencies are made once, when the trial is made. When a batch's tree changes the file `template.refresh_on` names, the worker runs the `template.post_clone` commands in the trial before the first gate, still under `trial.lock`, and records the file's new version beside the marker. When the batch changes that file, a post-clone command that fails is a red gate named `post_clone` whose path is the file, so blame finds the changeset that changed it. When the batch leaves the file as the landing tip has it, a failure (a registry that is down, say) says nothing about the batch and is a start error. Either way the next batch runs the commands again. A worker stopped while it made the trial leaves `~/.wk/<repo>/trial.making` naming it, and the next worker removes that unfinished trial with `git worktree remove --force` and makes it again. It first applies the tests of a pool slot's removal, and keeps the trial when it is on a branch, has a commit the base does not hold, a changed, untracked or staged path, submodule data or an ignored file the removal would lose. The worker then stops with the reason until a person removes the trial. This also happens when a `template.post_clone` command left such a file before the worker stopped. Such a trial can stay for good, though nothing was put in it, and landing stops at each batch until a person removes it. To remove it, first run `git -C <trial> status --ignored` in the folder at `gates.trial_dir`, and save any commit the base lacks on a branch, since `git worktree remove` deletes ignored files without asking. Then run `git worktree remove <trial>` without `--force`. A create of the trial that fails after its directory exists leaves the record too, and its error says so after the usual "left for inspection": the next worker, which the landing timer starts within a minute, removes the directory or stops as above, so copy anything needed out of it at once. A directory that someone else puts at `gates.trial_dir` in the moment between the worker's look and its create is refused with `it appeared after the worker looked, so it is not the trial`, and the record is removed, so the next worker refuses it too and never removes it. Without that record, an unmarked directory at `gates.trial_dir` is never taken over.

On red, the worker works out which changeset broke the batch. First it reads the paths the failing gate printed (`go build`, `go vet` diagnostics, including a type error after `vet: `, `gofmt -l`, `golangci-lint`, `tsc`, eslint and madge), joins the gate's `dir` onto them, and matches them against each changeset's own changes (`git diff-tree -r --name-only <base> <tree>`). That match is a first guess only, because a type check can name an innocent file that calls a symbol another changeset removed. When exactly one changeset matches, the worker gates the batch again without it, and marks it `failed` only when that run is green; the rest then land. Otherwise it bisects: the batch is split in two in queue order, the first half is gated on the landing tip as a batch of its own and lands if green, and the second half is predicted afresh on whatever landed and gated in turn; a red half is split again. A red batch of one is `failed` with the gate's name, its reason and the paths it named, which may be none. The worker never lands a tree that no green gate run saw as the final tree of its batch.

`gates.batch_max` is 1 by default: a serial gate, then land. Batching only pays when the gate is busy, that is when landings per hour times the hours one gate run takes passes 0.5. `wk status` warns when more than two batches are waiting.

```bash
wk status    # every changeset (gated, failed with the gate and the paths, landed), the last
             # gate run or the batch in flight, and why main is behind the landing ref
```

The last gate run is kept in `~/.wk/<repo>/gates.json`. A `gated` line in the queue means the batch went green and the land is in progress; a worker that stops before it lands gates that changeset again, from its submitted tree, before anything lands.

This is only cheaper if sessions stop running the gates themselves. The worker cannot see or stop a gate that a session runs in its own workspace, so with the batch gate in place a session's pass-off prompt should say: submit, and let the worker gate. Every gate a session still runs is paid twice.

## Remove finished workspaces

`wk gc` prints one line for every worktree except the main checkout, with a verdict and every reason behind it. It changes nothing. `wk gc --apply` removes the worktrees judged removable.

```bash
wk gc
```

![Output of wk gc: one line per worktree with its verdict](docs/images/wk-gc.png)

A worktree is removable only when all of these hold: it is not locked; no process has its working directory inside it; nothing in it has changed for `gc.quiet_minutes` (60 by default); every commit on it is already in the base branch, either as an ancestor or because merging it would change nothing; it has no changed or staged paths, a staged submodule pointer included whatever the submodule's `ignore` setting is; and it has no ignored file that the removal would lose. A kept worktree lists every test it failed, not only the first. The other verdicts are `kept, run /land-worktrees` for a worktree whose commits the base holds but whose tree has changes, `skip` for a template, a pool slot or a land-worktrees trial, and `prunable` for an entry whose directory is gone. The `/land-worktrees` skill is outside this repository.

Each git command `wk gc` runs to read a repository has a limit of one minute. When one passes it, wk ends that git process, keeps the worktree or branch it was reading about, says which command did not answer, and goes on to the others. `wk gc --apply` then exits non-zero. When the unanswered command is one wk needs to open or list the repository, such as `git worktree list`, nothing in that repository can be judged, and a scheduled run goes on to the next repository. The limit also ends every process that git command started. `wk gc restore` reads with the same limit. Removals and other writes have no limit.

One kind of changed path does not keep a worktree. An `/audit` agent writes its finding files in its own worktree, and the lead copies them into the main checkout and commits them on the base, so the agent's untracked copies stay behind. Since 2026-11-21, when every changed path is an untracked file that the base commit holds at the same path, as a regular file (mode `100644` or `100755`) with the same bytes, gc does not count those files as changes. A symbolic link, a directory, a file whose bytes differ, a path the base does not have, and any tracked edit still keep the worktree, and one such path keeps all the others with it. The verdict says how many files there are, for example `3 untracked files the base already holds are deleted with it`, and `--json` gives the count as `held`.

Git does not count an ignored file as a change, but `git worktree remove` deletes it, so gc keeps a worktree with an ignored file it cannot account for, and names up to three of them. An ignored file does not keep the worktree when it is the same as the file at the same path in the main checkout (the same bytes, or a symbolic link with the same target, reached without a symlinked directory), when it is a file that wk copied in and it is still unchanged from that copy, when it is in a `template.clone_dirs` entry, or when it is a known cache. Known cache directories, at any depth: `node_modules`, `.pnpm-store`, `Pods`, `.venv`, `venv`, `dist`, `build`, `target`, `.build`, `DerivedData`, `.next`, `.nuxt`, `.output`, `.svelte-kit`, `.astro`, `.angular`, `.expo`, `.cache`, `.turbo`, `.parcel-cache`, `.vite`, `.gradle`, `__pycache__`, `.pytest_cache`, `.mypy_cache`, `.ruff_cache`, `.tox`, `coverage`, `.nyc_output`, `.open-next`, `.swc`, `test-results` and `playwright-report`. The names `build`, `dist`, `target`, `coverage`, `venv`, `.cache` and `.output` can also hold data. When a cache or `template.clone_dirs` folder also holds a tracked file, git lists the ignored files in it one by one, and each must pass the tests above by itself, so `test-results/report.json` keeps the worktree when `test-results/.gitkeep` is tracked. An ignored folder or symbolic link with one of these names does not keep the worktree, also when `template.clone_dirs` lists it, but wk sets it aside and does not delete it (below). Any other cache directory or `template.clone_dirs` folder is deleted only when git ignores the folder itself. Git can also list a folder as ignored only because every file in it is ignored, as with `test-results/.env` under a `.env` rule, or `node_modules/` under `node_modules/*`. Such a folder, or a symbolic link, does not keep the worktree either, but wk sets it aside, so a file such as `test-results/.env` or `build/.env` is then in the set-aside folder for 14 days. The same applies to a `.venv` or `.pytest_cache` that only its own `.gitignore` covers. If git cannot say which folders it ignores, wk sets all of them aside. Known cache files: `.DS_Store`, `*.pyc`, `*.tsbuildinfo`, `.eslintcache` and `next-env.d.ts`. gc does not look inside a cache. wk records a hash of each file it copies, in the worktree's private git directory. In a pool slot, the hash is of the file as the post-clone commands left it. A copied file such as `.env` keeps the worktree once it differs from both that copy and the main checkout's. A worktree with no record is judged by the main checkout's file alone. `wk pool fill` runs this test on a slot before it removes it, and also keeps a slot that is on a branch, has a HEAD other than the commit it was made at, or has changed paths. A staged change counts there, a staged deletion and a staged submodule pointer included. A deletion that is not staged and an unchanged copy that is not staged do not count.

Some work does not show in `git status`, and `git worktree remove` deletes it. gc keeps a worktree, and `wk pool fill` keeps a slot, with any of these, and says which:

- an edited file marked `assume-unchanged` or `skip-worktree`
- a reference under `refs/worktree`, `refs/bisect` or `refs/rewritten`, which only that worktree has
- the saved changes of a merge (`MERGE_AUTOSTASH`), or another reference at the top of its git directory whose commit `HEAD` does not contain
- a merge, rebase, cherry-pick, revert or bisect that is not finished
- a setting in its own `config.worktree`, other than those of a sparse checkout
- a git repository inside a folder of tracked files

The `WorktreeRemove` hook makes the same checks, except the one for an unfinished operation, because `git status` shows it. None of these checks finds a commit that only the worktree's reflog or `ORIG_HEAD` names, or a repository inside a known cache folder. Look for those by hand before a removal when one may apply. When a worktree's folder is already gone, `wk gc --apply` clears its entry, which also deletes the references that only that worktree had. It keeps the entry when its detached HEAD is the only reference to a commit.

wk cannot know that a folder it sets aside holds only a cache, so a removal must be reversible. Just before `wk gc --apply`, the dashboard's removal of a dead worktree, the `WorktreeRemove` hook, `wk pool fill` or the landing worker (for an interrupted gate trial) removes a worktree, wk renames each such folder into `~/.wk/<repo>/set-aside/<id>/`, next to a `record.json` that holds its original path and the time. A symbolic link is moved as a link, and its target is not touched. wk marks the record finished only after git removed the worktree. `wk gc` and `wk gc --apply` list each entry with its path and either its deletion date or why it is kept. `wk gc --apply` deletes a finished entry that is more than 14 days old and prints its path; `wk gc` alone moves and deletes nothing. wk never deletes an entry whose removal did not finish (for example, wk was killed), or that has no record or a record it cannot read. That includes the record of a folder set aside for a `template.clone_dirs` entry that the config no longer lists, unless it has a known cache name. If the rename fails, for example because `~/.wk` is on a different volume from the worktree, wk keeps the worktree and copies nothing. It also keeps the worktree when the state directory is inside it. If the removal fails after the rename, wk moves the folder back, or says where it is; if wk is killed before that, the folder stays in `set-aside` and the list shows it. Only one of these removals runs in a repository at a time: each takes the lock `wk-removal.lock` in the git directory, checks the worktree again, and keeps the worktree if it cannot get the lock in one minute. Expiry takes the same lock. An interrupted gate trial that fails the tests of a pool slot's removal is kept, and the worker says why; its HEAD may be any commit the base holds.

`wk gc set-aside` lists the repository's entries, one line each: the entry name, the state, the deletion date and the original path. The states are `finished`, `expired` (the next `wk gc --apply` deletes it), `unfinished` (never deleted), `missing` (the folder is no longer in the entry; the date is `never` when the removal did not finish) and `unreadable` (the record cannot be used; the line gives the reason in place of the path).

```bash
wk gc restore <entry>
```

This moves one folder back to its original path, and makes the parent directories when they are gone. `<entry>` is a name from the list, not a path. It takes the removal lock, so no removal runs at the same time. It restores an unfinished entry too. It never overwrites: when anything is at the original path, a symbolic link or an empty directory included, it refuses. It also refuses an original path inside a git directory, also when a symbolic link or another letter case such as `.GIT` leads there, or inside `~/.wk/<repo>`. The original path need not be in a worktree that still exists. When a restore fails, the entry stays. A directory that a restore makes where a removed worktree was stops a new worktree at that path until you move it.

Subagent worktrees, named `agent-a` and 16 hex digits as Claude Code names them, follow two other windows. One that carries the stop marker is removable when it is clean and has been quiet for `gc.stopped_quiet_minutes` (15), whether or not the base holds its commits, because its branch stays. A later pass deletes that branch once the base holds it. One without the marker waits `gc.unmarked_agent_quiet_hours` (24), because a running subagent leaves no process in its worktree between tool calls.

`--apply` judges each candidate again at the moment of removal, because a session may have moved in since the pass began. Before the removal it checks each held file again (a regular file, the same hash as the same base blob). If any one fails, the worktree is kept and nothing is deleted. Otherwise it deletes the held files one at a time, never recursively. Then it runs `git worktree remove` without `--force`, so git refuses a worktree with tracked changes or untracked files as a second guard. If git refuses after the held files are deleted, those files are still on the base, so nothing is lost. It deletes the branch with the worktree only when the branch is an ancestor of the base. A branch that landed by squash merge or cherry-pick is kept. The dry run `wk gc` deletes nothing.

After the worktrees, gc judges every orphan branch: a local branch that no worktree has checked out and whose name gc owns. gc owns a name that `hook.branch` gives (`worktree-{name}`), a name that `workspace.branch` gives with a number for the row (`wk/{row}`), and a name that a `gc.branch_patterns` glob matches. It never judges the base branch, the branch of `landing.ref`, or a branch that any worktree has checked out, locked worktrees, the template and pool slots included. An orphan is removable when it is an ancestor of the base and its ref has not moved for `gc.quiet_minutes`, because a pool claim writes its branch a moment before the slot checks it out. A kept orphan line gives the number of commits the base does not hold. The dry run prints one line for each orphan, under the worktree lines, and prints nothing when there is none. `--apply` judges each removable orphan again and deletes it with `git branch -d`, never `-D`, so git's refusal is a second guard. Git reads "merged" against the main checkout's HEAD, so it refuses every deletion while the main checkout has another branch than the base checked out; gc then prints the branch as kept.

A subagent that renames its branch, as `/delegate` does with names such as `row-65-build`, leaves a name no template gives. Add a glob for it to `gc.branch_patterns`, such as `["row-*"]`, to let gc delete those branches once they land. The default is no pattern, because gc should not delete a branch the owner made by hand.

`wk gc --json` prints the same verdicts as one JSON document for other tools.

```bash
wk gc schedule install
wk gc schedule uninstall
```

All repositories share one launchd job, so `install` and `uninstall` leave the job as it is and report an error when the loaded job belongs to a `WK_HOME` other than the one in use.

`install` adds the repository to `com.github.zach-short.wk.gc`, the one launchd agent, by writing its path to `~/.wk/<repo>/scheduled`. The agent runs `wk gc scheduled`, which runs `gc --apply` in each repository added this way, one after another. Its interval is the shortest `gc.apply_interval_minutes` (60 by default) among them. Each repository's log is `~/.wk/<repo>/gc.log`, and a failure of the run itself is in `~/.wk/gc.log`. One repository's failure does not stop the others. `uninstall` takes the repository out, and deletes the agent with the last one.

A scheduled repository whose folder is gone is not cleaned, and the agent prints `<repo>: skipped, <path> is gone` for it on each pass. A folder can be missing for a short time, because an external volume is not mounted or a clone is in progress, so the agent does not forget the repository at once. The first pass that finds the folder gone writes the time to `~/.wk/<repo>/gone`. A pass at least 7 days after that one deletes `~/.wk/<repo>/scheduled` and the `gone` record, and prints one line that names the repository and says that `wk --repo <path> init` (or `wk gc schedule install`) schedules it again. The config `~/.wk/<repo>.toml` and the rest of the state folder stay. The 7 days are measured between two passes, so a Mac that was off for longer than that only starts the count on its first pass. A pass that finds the folder again deletes the `gone` record, and the count starts over at the next absence. Only a folder that does not exist counts as gone: any other error from the file system, such as a permission error, lets gc run and report its failure, and the count does not change. A gone repository does not set the agent's interval. When the agent forgets the last scheduled repository, it stays loaded, because it cannot unload itself during its own run; its later passes do nothing, and `wk gc schedule uninstall` in any checkout deletes it. To take out a removed repository at once, run `wk --repo <path> gc schedule uninstall` with the path it had: wk finds it by that path in `~/.wk/*/scheduled`.

The dry run `wk gc` reads the agent with `launchctl print` and, when it is loaded and its last exit code is not 0, prints a line such as `gc agent com.github.zach-short.wk.gc: last exit code 78: EX_CONFIG, so scheduled gc is not running; fix: wk gc schedule install`. A missing agent prints nothing.

`wk gc schedule install` and `uninstall` first ask `launchctl print` about the loaded job. They exit 1, and do not change a launchd job, a plist or the schedule, when that job belongs to another `WK_HOME`, or when `launchctl print` fails for a reason other than "the job is not loaded" (exit code 113), such as no answer within 2 seconds. The command can still have written this repository's state folder before it refuses, and `wk init` keeps the steps that ran before `schedule`. An error from either command also says which schedule records and plists it wrote or removed, and which jobs it unloaded, before it stopped.

## See the hive

`wk hive` draws every worktree as a cell in the terminal, colored by verdict, and reads the verdicts again every 3 seconds. The arrow keys select a cell and `q` quits. `wk viz` serves the same view as a web page on `127.0.0.1:8787`, or on the address given with `--addr host:port`. The page reads the live verdicts on load and again every 5 seconds. The terminal view only reads. The web page can remove one dead worktree at a time, with a confirm step: a worktree that gc judges removable, or one whose folder is gone (pruned). It judges the worktree again before it acts, never forces, and answers only to requests from this machine.

```bash
wk viz
```

The hive has one hexagon per worktree, with the base branch at the center. A bee in each hexagon shows the state, and its movement and color say the same thing:

| State | Verdict | Meaning |
|---|---|---|
| working now | `kept` with a live session | A session or a recent edit is using it. Leave it alone. |
| kept | `kept` | It has work, or it was made recently. wk keeps it. |
| run /land-worktrees | `kept, run /land-worktrees` | Its commits already reached main, but it has changes to sort. Run `/land-worktrees`. |
| removable | `removable` | Its work is on main, and it is clean and idle. Safe to remove. |
| skipped | `skip` | The wk template. wk never removes it. |
| prunable | `prunable` | Git still lists it, but its folder is gone. Clearing the entry is safe. |

Select a hexagon to see why it has its state. A removable or prunable worktree has a button that removes it, or clears a pruned entry. The button runs the same check as `wk gc --apply`, for that one worktree only.

## Configuration

The config for a repository is `$WK_HOME/<repo>.toml`. `WK_HOME` defaults to `~/.wk`, and the repository is the one that holds `--repo <absolute dir>`, or the current directory. Every path in the file is relative to the main checkout and must stay inside it. wk rejects an unknown key, so a typo never silently keeps a default. A missing file is not an error: wk uses the defaults and says so on stderr.

```toml
[template]
path = ".claude/worktrees/wk-template"
refresh_on = "bun.lock"            # rebuild the template when this file changes on the base
follow_base = true                 # a light refresh when only the base's commit moved
clone_dirs = ["node_modules"]      # cloned copy-on-write into each workspace
copy_files = [".env"]              # copied into each workspace, never printed

[[template.post_clone]]
dir = "."
run = ["bun", "install", "--frozen-lockfile"]

[[template.build]]                 # runs in the template after a full refresh
dir = "."
run = ["bun", "run", "build"]

[gates]
trial_dir = ".claude/worktrees/wk-trial"  # the trial workspace; see "Gate each batch before it lands"
batch_max = 1                      # changesets per gate run
batch_idle_seconds = 120           # quiet before a batch under batch_max forms
min_free_mb = 2048                 # gating pauses while free memory is under this; 0 turns it off
fresh_caches = ["GOCACHE", "GOLANGCI_LINT_CACHE"]  # a new empty directory each per gate run

[gates.env]                        # extra environment for the build commands and the gates
CI = "1"

[[gates.run]]                      # none means no gate and no fast-forward of main
name = "vet"
dir = "backend"
run = ["go", "vet", "./..."]
needs_env = []                     # a variable named here and unset, [gates.env] included, makes the gate skip
timeout_seconds = 0                # kill the gate and its children after this long, and fail it; 0 is no limit

[workspace]
dir = ".claude/worktrees/wk-{row}"
branch = "wk/{row}"
base = "main"
sparse = false
sparse_exclude = []                # directories, or patterns such as "docs/**/*.png"

[hook]
dir = ".claude/worktrees/{name}"
branch = "worktree-{name}"

[gc]
quiet_minutes = 60
stopped_quiet_minutes = 15
unmarked_agent_quiet_hours = 24
apply_interval_minutes = 60
branch_patterns = []               # globs for more orphan branches gc may delete, such as "row-*"

[new]
max_parallel = 2

[pool]
size = 0
sparse_size = 0
dir = ".claude/worktrees/wk-pool-{slot}"

[leases]
enabled = false                    # true turns the guard on; see "Path leases"
board = "PASSOFF.md"               # the board wk claim reads, in the main checkout
single_writer = []                 # paths an edit may touch only under its own lease
bash_guard = true                  # walk Bash commands for writes

[landing]
enabled = false                    # true lets wk submit and the worker run; see "Land work through the queue"
ref = "refs/heads/wk/landing"      # the ref the worker moves by compare-and-swap
remote = "origin"                  # where wk land --apply pushes main
push = true                        # push main after the fast-forward
require_review = false             # refuse to land a changeset submitted without --review
ff_main = true                     # fast-forward main after a green batch; needs [[gates.run]]
```

Both `workspace.dir` and `workspace.branch` must contain `{row}`, both `hook` paths `{name}`, and `pool.dir` `{slot}`. The values shown, except `refresh_on`, `copy_files`, the commands, `[gates.env]` and the `[[gates.run]]` entry, are the defaults. `gates.trial_dir` must be a relative path other than the main checkout itself, `gates.batch_max` at least 1, and each `[[gates.run]]` needs a `name` no other gate has, a non-empty `run`, `needs_env` entries that are variable names, and a `timeout_seconds` that is not negative. `wk config show` prints the effective config as TOML, with the file it read and whether that file was found. Each `gc.branch_patterns` entry must be a non-empty glob that `path.Match` accepts, where `*` does not match `/`. The `gc` windows, the interval and `new.max_parallel` must be at least 1, because a quiet window of zero could let `wk gc` remove a worktree that a session made a second ago. A config written for an earlier wk may also hold `max_seconds_cold`, `max_mb_per_workspace`, `burst_size` or `burst_max_seconds` under `[new]`. wk never enforced them, and it now ignores their values, so such a file loads as before. `wk config show` names the ones it finds in one line on stderr, and you can delete them.

## Disk use

`du` counts a cloned directory at its full size, because it adds up file sizes and cannot see that APFS shares the blocks. Only `df` shows the real cost of a workspace. In ezhomesteading on 2026-11-22, a sparse workspace without the screenshots under `docs/incomplete` cost 205.6 MiB by `df` and a full one 636.2 MiB, nearly all of it git's checkout. A plain `git worktree add` with its own `bun install` cost 635.2 MiB, the same as a full workspace, because bun already clones `node_modules` from its cache (`docs/bench/ANALYSIS.md`, scenario B). The 2 to 2.7 GB once given for worktrees made before wk was a `du` figure that included their build output under `web/.next` (`docs/incomplete/landing-layer/DESIGN.md`, section 1.2).

## Measured

On 2026-11-22, against a scratch clone of ezhomesteading, on an Apple M5 Pro with 64 GiB, with wk 0.1.11. The method, the raw CSVs and the script that reruns every scenario are in `docs/bench/`, and `docs/bench/ANALYSIS.md` has all six scenarios, including the places where wk did not help. The numbers hold for that machine only.

A workspace was ready in a median of 0.10 s from a pool slot and 1.58 s from a warm template, against 2.44 s for `git worktree add` with the manual setup. The first type check and build took the same time either way, because the config clones no build cache.

![Time to a workspace and its first gates](docs/bench/A-time-to-first-gate.svg)

The disk saving is the sparse checkout: 205.6 MiB per sparse workspace against 635.2 MiB for a plain worktree. A full wk workspace costs the same as a plain one.

![Disk per workspace](docs/bench/B-disk-per-workspace.svg)

Ten workspaces asked for at once were all ready after a median of 10.20 s with a pool of 4, 13.03 s without one, and 15.23 s the plain way.

![Ten workspaces at once](docs/bench/C-burst-timeline.svg)

Six web builds started together finished in 57.0 to 61.1 s the plain way, and in 119.6 to 122.5 s through `wk run --slot heavy` with 2 places. Free memory never went below 27,031 MB, so on this 64 GiB machine the cap doubled the wall time and protected nothing that was at risk. Whether it protects a machine with less memory was not measured.

![Memory during six builds at once](docs/bench/D-memory-during-builds.svg)

## Development

```bash
go build ./...
go test ./...
```

The tests build throwaway git repositories, stub launchd, never fork a pool fill or write a real settings file, and run their refusal cases from an empty directory, so no test touches a real repository or loads an agent into your session.

## Release

A release is a signed build of a tag on `main`, made on the owner's Mac. The version is the tag without its `v`:

```bash
scripts/publish.sh 1.2.3
```

The script stops unless `main` is clean and equals `origin/main`. It runs the gates, tags, runs `scripts/release.sh` (signed darwin arm64 and amd64 binaries, `checksums.txt`, the GitHub release and `Formula/wk.rb` in [zach-short/homebrew-tap](https://github.com/zach-short/homebrew-tap)), upgrades this Mac's wk and checks its version. Other Macs get the release with `brew update && brew upgrade wk`. If it fails after the tag, correct the cause and run it again with the same version.

## Provenance

Several ideas come from Anthropic's article "Redesigning source control at Anthropic" (https://www.anthropic.com/engineering/redesigning-source-control). Most of them belong to the phases after P1:

- Merges happen away from the client. Here the planned daemon predicts and prepares every merge with `git merge-tree --write-tree`, and no workspace runs `git merge`.
- A reference moves by compare-and-swap, separately from creating the change. Here that is `git update-ref <ref> <new> <old>`, git's own compare-and-swap, and the tree is written long before the reference moves.
- No global repository lock. Predictions run at the same time and only the reference update is serialized; leases are per path, not per repository.
- The unit of work is a changeset in a write-ahead log, not a commit on a branch. Here it is a tree hash with a base and a message, appended to a JSONL queue, and the commit is made only when it lands.
- Sparse and optional checkouts. Here that is the sparse default and its patterns, and a single trial workspace that gates for every changeset in place of each workspace gating itself.

This tool departs from the article in one place on purpose. The article tests after the merge; this tool runs the gates before a change lands, once per batch, because a machine with 16 GB of memory cannot afford to find a red main branch afterwards and because the repository's own rule is that the gates are green before a change is done. The planned daemon then writes the landing commits itself, with a message the tool writes and no attribution line.

These ideas are local, not from the article:

- APFS directory clones (`clonefile(2)`) for `node_modules` and build caches, measured at about 4.3 s for the 96,147 files of ezhomesteading's root `node_modules`.
- The warm pool, which moves a finished workspace into place with `git worktree move`, and the stop marker that lets gc remove a finished subagent's worktree within minutes.
- Path leases seeded from a board row's "Files it owns" cell and enforced by a Claude Code `PreToolUse` hook, with an insert-only rule for the two ledger files (planned for P2).
- The owner's two commands, a dry run and an apply, inherited from the `/land-worktrees` skill, which also contributed the absorption test, the trial worktree and the four-way sort of dirty files.
