# 46. Guard gitx.Resolve in Open with the admin lock

*Opened 2026-12-10 from the close-out of row 45. Row 45 guarded the `gitx.Resolve` at the start of the WorktreeCreate hook, but every other wk command still resolves its repository through `Open` with no lock, so `wk new` itself can die beside a half-made sibling before it reaches any lock. The owner asked for this row on 2026-12-10.*

**Model: Opus 5.5. Lane Q. Waits on row 45 (branch `wk/45`, commit `fd9dcac`) being on `main`: this row reuses its helpers. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 46)"` from the main checkout). Files it owns: `internal/wk/env.go`, `internal/wk/env_test.go` (new), `internal/wk/hook.go`, `internal/wk/hook_test.go`, `internal/wk/agent.go`, `internal/wk/trim.go`, `cmd/wk/main.go`.**

The tier is Default: `Open` runs in every command, some of them while other locks are held, and a wrong order shows as a five-second stall that no single-process test catches.

## Orientation

You extend row 45, which extended row 42. Read in this order: `CLAUDE.md`, `docs/conventions-go.md`, then in `internal/wk/new.go` `underAdminLock`, `adminLockFile` and `adminWaitNotice`; in `internal/wk/hook.go` `resolveLocked`, `takeAdminLockBounded` and `hookAdminWait`; `Open` in `internal/wk/env.go`; `Resolve` and `mainCheckout` in `internal/gitx/gitx.go`; then the close-out of `~/Developer/zach-short/archive/wk/passoff/45-guard-the-other-git-worktree-calls-with-the.md` (or its archived copy under `~/Developer/zach-short/archive/wk/passoff/` once it is folded).

The session rules, in full:

- **Print nothing on stdout but the path** in `wk new` and `wk hook worktree-create`. A wait notice goes to stderr or the log.
- **Keep `wk hook worktree-create` working when the warm path fails and when the admin lock cannot be taken.** Prove the fallback with `WK_HOOK_FAIL=1`.
- **Keep `wk hook subagent-stop` at exit 0.**
- **Never let `gc` force.** Add no `--force` to any `git worktree` call.
- The admin lock is the innermost lock. Take no other lock while it is held, and hold it around the one git call only.
- Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory. No test may touch a real repository.
- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- Do not edit `~/.wk/*.toml`, `PASSOFF.md` or `HANDOFF.md`. Commit and push branch `wk/46`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis. Each date is absolute.

## Why this exists

A person or an agent who runs `wk new`, `wk gc`, `wk status` or any other command at the moment another wk process is in the middle of a `git worktree add` gets `fatal: failed to read .git/worktrees/<other>/commondir: Undefined error: 0`, and the command does nothing. Nothing is damaged, but an agent that sees a failed `wk new` may give up on its worktree or improvise one. The window is milliseconds and no benchmark has shown it; this row is prevention. A person must see no change on a good day.

## What is fixed

Read these before changing anything; do not relitigate them.

- **The failing call.** `gitx.Resolve` runs `git rev-parse --path-format=absolute --git-common-dir`, then `mainCheckout`, which runs `git worktree list --porcelain`. On git 2.56.0 the list exits 128 beside a sibling whose `commondir` is empty; the `rev-parse` does not. Each failure comes before anything changes (row 45 close-out).
- **The state directory is known before the list.** `Open` sets `State` to `<home>/<repo.Name>`, and `repo.Name` is `filepath.Base(filepath.Dir(common))`, from the `rev-parse` alone. So `Open` can find the admin lock before it lists worktrees. Row 45's hook does exactly this: `rev-parse`, then `resolveLocked(filepath.Join(home, name), cwd, stderr, log)`.
- **The precedent to copy is the bounded wait**, `takeAdminLockBounded`, not the blocking `underAdminLock`. A reader in every command must never hang on a stuck holder: after `hookAdminWait` (5 s) it runs git without the lock and says so in the log. Move the helper where `Open` can use it; do not write a second one.
- **Cost.** A holder keeps the admin lock for one git call: about 13 ms on the fixture, a median of 20 ms (largest 52 ms) in a scratch repository with 20,000 files and 30 worktrees (row 42). A burst of 10 creates can queue 10 of them.
- **Same-process trap.** `flock` locks belong to the open file, so a process that already holds the admin lock and calls `TryTake` on it again does not get it, and would wait the full bound. Row 45 never calls `Open` under the admin lock, but check every caller.
- **Callers of `gitx.Resolve` on `main` at 2026-12-10:** `Open` (`internal/wk/env.go`), `WorktreeCreate` (`hook.go`, already guarded by row 45), `agent.go` (the WorktreeRemove hook and `openHookLogFor`), `trim.go`, `cmd/wk/main.go` (four direct calls, near lines 442, 848, 897 and 948), and `internal/landing/sync.go` (a P2 library that no command imports).
- **The hook calls `Open` after its own guarded `Resolve`.** With this row it resolves twice under the lock. That is two short waits at most; it is accepted unless step 1 finds a cheap way to pass the resolved repository in.

## Do these, in order

1. **Map every caller of `Open` and of `gitx.Resolve`**, and for each write which locks are held at the call (template, pool, fill, create slot, trial, landing, admin). Reason: the admin lock must stay innermost, and a caller that holds the admin lock would stall for the full bound.
2. **Guard the `Resolve` in `Open`** with the bounded admin lock, through the row 45 helper. The wait notice goes to the Env's log, which `Open` is given; never to stdout.
3. **Decide each direct `gitx.Resolve` caller** in `agent.go`, `trim.go` and `cmd/wk/main.go`: guard it through the same helper, or leave it, with the reason. The WorktreeRemove hook and `openHookLogFor` must keep the hooks' exit rules. Leave `internal/landing/sync.go` alone.
4. **Write a test for each guarded site** in the pattern of `TestNewWaitsForAHalfMadeSibling` (`raceHeld`, `raceHeldAt` and `halfMadeSibling` in `internal/wk/new_test.go`): hold the lock, make the half-written sibling, see the call wait, finish the sibling, release. Add one test that `Open` still returns with the lock held past a shortened bound, and one with a lock file that cannot be opened. Show that each wait test fails with the lock turned off.
5. **Show that create time did not move**: a burst of 10 sparse `wk new` calls on a `testrepo` fixture at `max_parallel` 4 and 10, and a burst of 10 pool claims, before and after, two runs an arm, the way row 45's close-out did. Row 45's scratch harness is not committed; write your own and do not commit it.
6. **Close out** in this file: the caller map, each decision, the numbers.

## Ask before building

Nothing. If step 1 finds a caller of `Open` that runs while the admin lock is held, do not guard that path by working around it. Report it: whether to restructure is the owner's call, and the answer may be no.

## Not in scope, whoever asks

- A lock inside `gitx.Run` or `gitx.Resolve` for every caller. `gitx` knows nothing of the wk state directory, and it stays that way.
- A retry of any git error.
- A blocking, unbounded wait in `Open`.
- `internal/landing/sync.go` and the other P2 libraries.
- Any `--force` call, added or removed; `new.max_parallel` and every `~/.wk` file; a release.

## Hand back

The gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Also run each new test at `-race -count=20`, and `WK_HOOK_FAIL=1 go test -race -count=1 -run Hook ./internal/wk/ ./cmd/wk/`. Under that variable, `TestHookMakesAWarmWorktreeFromTheSessionsHead` and `TestHookWarmLineNamesAPoolSlot` fail on `main` too, because they assert a warm create; every other hook test must pass. Then commit, push `wk/46`, and report the branch, the hash, the caller map and each decision. The owner sees no change on a good day.

## Close-out (2026-12-10)

Built on branch `wk/46` by Opus 5.5. Every command now runs the `git worktree list` of its first resolve under the admin lock, taken shared and with the row 45 bound. A command that meets another wk process in the middle of a `git worktree add` waits for that one git call and then goes on. It no longer dies on `failed to read .git/worktrees/<other>/commondir`.

### Caller map

No caller of `Open` or of the guarded resolve holds the admin lock, so no site needed a lock inversion and none waits on its own lock. The admin lock stays innermost: nothing takes another lock while it holds it.

| Caller | Locks held at the call | Decision |
|---|---|---|
| `Open`, from every command in `cmd/wk/main.go` (`new`, `template refresh`, `pool`, `gc`, `status`, `viz`, `hive`, `land`, `hooks`, `schedule` and the others) | none | Guarded, shared, bounded |
| `Open` in setup's warm and schedule actions and in `initSteps` (`main.go`) | none | Guarded, shared, bounded |
| `Open` in `gcOne` (`schedule.go`, the launchd pass) | none | Guarded, shared, bounded |
| `Open` in the WorktreeCreate hook (`hook.go`) | none | Replaced by `openRepo`: the hook passes the repository it has already resolved |
| `Open` in the WorktreeRemove hook (`agent.go`) | none | Replaced by `openRepo`, for the same reason |
| `gitx.Resolve` at the start of WorktreeCreate (`hook.go`) | none | Guarded since row 45; now through the shared helper |
| `gitx.Resolve` at the start of WorktreeRemove (`agent.go`) | none | Guarded, shared, bounded |
| `gitx.Resolve` in `openHookLogFor` (`agent.go`, SubagentStop) | none | Removed: it needs the name only, which `rev-parse` gives |
| `gitx.Resolve` in `TrimAllowed` (`trim.go`) | the gate slot of `wk run` | Left |
| `gitx.Resolve` in `runConfigShow`, `runSetupYes`, `runInit`, `setupPlan` (`main.go`) | none | Guarded through `wk.Resolve` |
| `gitx.Resolve` in `internal/landing/sync.go` | none (no command imports it) | Left, as the brief says |

### Each decision

- **One helper.** `takeAdminLockBounded` and its bound moved from `hook.go` to `env.go`. The bound is now `adminWaitBound` (5 s). The helper takes the lock mode and two report functions, so the hook keeps its `wk hook:` notice on stderr and its notes in `hook.log`, and a command writes `wk: waiting: ...` to its log (stderr). No line goes to stdout. `resolveLocked` is gone; the hook calls the same `resolveGuarded` as `Open`.
- **The lock is held for the list alone.** `resolveGuarded` reads the common directory with `git rev-parse --git-common-dir` before the lock (it does not read the siblings), takes the lock, runs `git worktree list --porcelain` through `gitx.Worktrees`, and lets the lock go. It builds the same `gitx.Repo` that `gitx.Resolve` builds; `TestResolveMatchesGitx` checks that from the main checkout and from a subdirectory of a linked worktree. The first version held the lock around the whole of `gitx.Resolve`, a second `rev-parse` included, and a burst of 10 pool claims with their refills was 0.2 s slower (see the numbers). `gitx` is unchanged.
- **Shared, not exclusive.** A resolve only reads. With the exclusive lock, a burst of 10 `wk new` calls ran their 10 resolves one at a time and was 0.2 s slower in both runs. Shared, readers run together and wait only for a writer, which holds the lock exclusive as before (`underAdminLock` and the hook's fallback add). The hook's first list, exclusive in row 45, is shared now too. macOS `flock` gives a waiting writer no priority over new readers; the readers are one per command and hold the lock for one list, so a writer waits for at most the readers already in flight.
- **Poll step 5 ms.** The bounded wait polls with `TryTake`. At row 45's 20 ms a reader that missed a writer's release by 1 ms slept 20 ms; with 5 ms the burst of 10 at `max_parallel` 10 came back inside the noise. 1,000 polls in the 5 s bound cost nothing measurable.
- **No state directory, no lock.** When `~/.wk/<repo>` does not exist, no wk process can hold its lock, because every holder opened the lock file in it. The list then runs without the lock and nothing is made, so `wk setup --print` and `wk config show` on a repository that wk has never seen leave no directory behind. `TestOpenIsQuietOnAGoodDay` covers this.
- **The hook resolves once.** `create` called `Open` on the repository it had just resolved, which would have resolved a second time under the lock. It calls `openRepo` with the resolved repository instead. The WorktreeRemove hook does the same.
- **WorktreeRemove hook.** Guarded. A failed resolve there tells the owner that the worktree they discarded is not a worktree. The wait notice goes to `hook.log`: this hook has no stderr of its own in `wk.WorktreeRemove`, and its exit rules are unchanged. To know where its log is before the resolve, it now opens `hook.log` first, from the name. A refused input therefore makes `~/.wk/<repo>/hook.log` if it did not exist; the hook only runs where `wk hooks install` has run, which makes that directory.
- **`openHookLogFor` (SubagentStop).** It needed the repository's name only. It now gets the name from `rev-parse`, takes no lock and cannot die on a half-made sibling. Before, that death sent the SubagentStop line nowhere. The hook still exits 0.
- **`TrimAllowed` left.** Any error there already answers false, the safe answer: the trim is skipped, which costs only disk. A guard would add a wait to `wk run`, which runs every gate.
- **`config show`, `setup --yes`, `setup --print`, `init`, bare `wk`.** Guarded through the new exported `wk.Resolve(home, dir, log)`, with the notice on stderr. Their stdout is unchanged. `setupPlan` takes stderr for this.

### Not done, for the owner

- `isWorktree` in the WorktreeCreate hook and `worktreeAt` in the WorktreeRemove hook run their own `git worktree list` with no lock. In the create hook a failed list reads as "not a worktree" and the create goes on; in the remove hook it refuses the remove. Both are row 45's unguarded readers, not resolves, and outside this row's brief.
- The removes that row 45 left (`git worktree remove`) still run outside the lock.

### Tests

New in `env_test.go`:

- `TestOpenWaitsForAHalfMadeSibling`, `TestResolveWaitsForAHalfMadeSibling`, `TestWorktreeRemoveWaitsForAHalfMadeSibling`: hold the lock, make the half-made sibling, see the call wait, finish the sibling, let the lock go (`raceHeldAt`; the remove test mirrors `hook.log` into the buffer it watches).
- `TestOpenReturnsWhenTheLockStaysHeld`: the bound at 200 ms; `Open` returns and says it ran without the lock.
- `TestOpenReturnsWhenTheLockCannotBeOpened`: the lock path is a directory; `Open` returns and says the lock was not taken.
- `TestSubagentStopLogsBesideAHalfMadeSibling`: the SubagentStop line reaches `hook.log` beside a half-made sibling.
- `TestOpenIsQuietOnAGoodDay`, `TestResolveMatchesGitx`, `TestOpenDoesNotWaitForAnotherReader`.

With the lock taken out of `resolveGuarded`, the three wait tests fail with `git worktree list --porcelain: fatal: failed to read .git/worktrees/half/commondir: Undefined error: 0`. With `openHookLogFor` back on `gitx.Resolve`, the SubagentStop test fails because `hook.log` is never written. With the fix, all nine at `go test -race -count=20` gave 180 passes of 180. `hook_test.go` only follows the rename of the bound.

### Create time

A burst of 10 sparse `wk new` calls on a fixture in the shape of `testrepo` (template with a fake install, `copy_files`, `sparse_exclude`), timed from the first start to the last return; 20 fixtures and 3 bursts an arm (60 bursts). A burst of 10 pool claims at `max_parallel` 10 with `pool.sparse_size` 10, the pool filled before each burst; 20 fixtures and 2 bursts (40 bursts). Before is a build of `main` at `4dbb055`; after is this branch. The binaries are not in a `go-build` path, so each claim starts its detached `wk pool fill`, as an installed wk does. Other sessions shared the Mac (load average 3 to 9), so the harness alternates the two binaries fixture by fixture. Two runs an arm. No burst had a failed create, and no `pool.log` had a `commondir` line.

| Burst | before: median wall | after: median wall |
|---|---|---|
| 10 creates, `max_parallel` 4 | 0.834 s, 0.610 s | 0.824 s, 0.629 s |
| 10 creates, `max_parallel` 10 | 0.679 s, 0.522 s | 0.678 s, 0.540 s |
| 10 pool claims, refill on | 0.565 s, 0.571 s | 0.633 s, 0.640 s |

The creates did not move: the differences are inside the noise between runs. The pool claims moved by 0.07 s a burst, about 7 ms a claim, in both runs. Claims run one at a time under the pool lock, and each takes the admin lock exclusive for its list and its move (row 45). Each claim starts a refill process, whose first resolve now holds the lock shared, so a claim's move waits for the refill resolves in flight. That wait is the guard: before, the move and those lists ran beside each other. With the refill off (binaries in a `go-build` path) the claim burst moved by 0.03 s (0.553 s, 0.561 s before; 0.588 s, 0.587 s after).

How the design got here, each measured the same way:

| Version | 10 creates, `max_parallel` 10 | 10 pool claims, refill on |
|---|---|---|
| Exclusive lock around all of `gitx.Resolve`, 20 ms poll | +0.19 s, +0.24 s | not run |
| Shared lock around all of `gitx.Resolve`, 5 ms poll | -0.01 s, +0.01 s | +0.21 s, +0.20 s |
| Shared lock around the list alone, 5 ms poll (this branch) | 0.00 s, +0.02 s | +0.07 s, +0.07 s |

The scratch harness is not committed.

### Gate

The whole gate line was green in the worktree on 2026-12-10 (`0 issues.`, `internal/wk` 175.6 s). The nine new tests at `go test -race -count=20` gave 180 passes of 180. `WK_HOOK_FAIL=1 go test -race -count=1 -run Hook ./internal/wk/ ./cmd/wk/` fails only `TestHookMakesAWarmWorktreeFromTheSessionsHead` and `TestHookWarmLineNamesAPoolSlot`, as on `main`; every other hook test passes under it.
