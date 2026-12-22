# Architecture and directory map

This file answers: how is wk built, where does state live, and what belongs in each directory?

## Architecture

- One binary. `cmd/wk/main.go` parses the arguments and dispatches in `run()`
  (`cmd/wk/main.go:79-140`); every command opens a `wk.Env` (`internal/wk/env.go`) and works
  through it.
- There is no daemon, no socket and no lease. Those are P2 and later, and are not built
  (`docs/incomplete/landing-layer/PLAN.md` section 4).
  (Superseded 2026-10-17: the kill test of 2026-10-16, `docs/incomplete/integration/KILL-TEST.md`,
  decided files, so no phase builds a resident daemon or a socket. Leases go in
  `~/.wk/<repo>/leases.json` under an exclusive `flock` on `leases.lock`, and the hook reads that
  file itself. The landing loop is a detached `wk land --loop` worker. `internal/lease` is on
  `main`, imported by no command; `internal/daemon` keeps `SaveJSON`, `LoadJSON` and `Spawn` for
  that work, and its unused `Server` and `Client` are deleted after P3 lands.)
- State lives in three places: the config at `$WK_HOME/<repo>.toml` (default `~/.wk`,
  `internal/config/config.go:1`), logs under `$WK_HOME/<repo>/`, and marker files in each
  worktree's private git directory (`internal/wk/template.go:15`, `internal/wk/pool.go:21`,
  `internal/wk/agent.go:16`).
- Every path in the config is relative to the main checkout and must stay inside it; an
  unknown key is an error (`internal/config/config.go:221-222`, `internal/config/config.go:137`).
- Git is run as a subprocess through `internal/gitx`; there is no git library.

## Project status

wk is phase P1 of the landing layer. Its one live user on 2026-10-16 was ezhomesteading, whose
Claude Code hooks and launchd gc agent run the installed binary. The first text said "P2 to P4 are
designed, not built" (`docs/incomplete/landing-layer/PLAN.md` section 4).
(Superseded 2026-10-17: they are planned in `docs/incomplete/landing-layer/PLAN-P2-P4.md` and
`docs/incomplete/integration/PLAN.md`, and seven of their libraries are on `main` with their tests,
imported by no command: `internal/lease`, `internal/board` and `internal/daemon` (P2),
`internal/changeset` and `internal/landing` (P3), `internal/gate` and `internal/batch` (P4).
Board rows 3, 4 and 5 wire them.)

## Directory map

| Path | Belongs here | Does not |
|---|---|---|
| `cmd/wk/` | Argument parsing, dispatch, the usage text | Logic another command needs; that goes in `internal/wk/` |
| `internal/wk/` | Workspaces, template, pool, gc and its report, hooks, launchd schedule | Terminal or web drawing |
| `internal/config/` | Reading and checking `$WK_HOME/<repo>.toml` | Defaults scattered elsewhere |
| `internal/gitx/` | Running git and finding the repository | Decisions about worktrees |
| `internal/clone/` | `clonefile(2)` copies; a refusal on non-darwin | A byte-copy fallback |
| `internal/flock/` | `flock(2)` shared and exclusive locks | |
| `internal/procs/` | Which processes have a working directory or an open file inside a path (`lsof`) | |
| `internal/disk/` | The disk claims `wk run` takes (`$WK_HOME/disk.toml`, state in `$WK_HOME/disk/`), APFS sizes, the run register, and `wk disk plan` and `apply` | Deleting anything outside the five kinds in `artifact.go`; removing a worktree |
| `internal/settings/` | Adding and removing wk's entries in a Claude Code settings file | Writes to `~/.claude/settings.json` |
| `internal/setup/` | The guided setup a bare `wk` opens | |
| `internal/hive/`, `internal/viz/`, `internal/theme/` | The terminal view, the web page, and the colors they share | Anything that removes a worktree |
| `internal/testrepo/` | Throwaway test repositories and git isolation | Production code |
| `internal/lease/` | P2: the lease store and `Judge`, which decides each edit against the leases | Disk or git; the caller saves the store |
| `internal/board/` | P2: one row's "Files it owns" cell, parsed into lease paths plus what it could not read | Reading the board file or running git |
| `internal/daemon/` | `SaveJSON`, `LoadJSON` and `Spawn`; a unix-socket `Server` and `Client` that nothing calls | A resident process; the kill test decided files |
| `internal/changeset/` | P3: a workspace's tree through a private index, its base, and the queue file | A commit in the workspace |
| `internal/landing/` | P3: predicting a merge, the compare-and-swap of the landing ref, `wk sync`, the fast-forward and push of `main` | A ref write without the old value |
| `internal/gate/` | P4: running the configured gates, the paths a failing gate prints, the wait for free memory | Batch or blame decisions |
| `internal/batch/` | P4: which changesets form a batch, how a red batch shrinks, which changeset a red gate blames | Git or any write |
| `docs/conventions-go.md` | The Go code standard | |
| `docs/incomplete/landing-layer/` | The design and plans for P1 to P4 | Closed efforts |
| `docs/incomplete/integration/` | The lifecycle plan, the kill test and the owner's decision record | |
| `passoff/` | One prompt file per board item, `<n>-<slug>.md` | |

(Rows `internal/lease/` to `internal/batch/` and `docs/incomplete/integration/` added 2026-10-17.
No command imports the seven packages yet; board rows 3, 4 and 5 wire them. `internal/slot/`
also exists and has no row here.)

## Where work is written down

- `HANDOFF.md` says what is true: environment, settled decisions, a one-line log. Search it for the topic at hand.
- `PASSOFF.md` says what is next, one row per item; each item's prompt is its own file in `passoff/`.

(Checked at the clone of 2026-12-07: `HANDOFF.md`, `PASSOFF.md` and `docs/AGENT-PRACTICES.md` are
not tracked in this repository. They may live outside it, in a local file or the owner's library.)
