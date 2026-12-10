# 45. Guard the other git worktree calls with the admin lock

*Opened 2026-12-10 from the close-out of row 42. Row 42 put a lock around the `git worktree add` of `wk new` and of the pool fill. Four other paths in wk can still meet a half-made sibling worktree, or be one. The owner asked for this row on 2026-12-10.*

**Model: Opus 5.5. Lane Q. Waits on nothing. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 45)"` from the main checkout). Files it owns: `internal/wk/template.go`, `internal/wk/template_test.go`, `internal/wk/hook.go`, `internal/wk/hook_test.go`, `internal/wk/pool.go`, `internal/wk/pool_test.go`, `internal/wk/gc.go`, `internal/wk/gc_test.go`, `internal/wk/new.go`, `internal/wk/new_test.go`.**

The tier is Default: each new lock site sits under other locks, and a wrong order is a deadlock that no single-process test shows.

## Orientation

You extend one fix that is already on `main` and released in wk 0.3.2. Read in this order: `CLAUDE.md`, `docs/conventions-go.md`, then `underAdminLock` and `sparseSet` in `internal/wk/new.go`, then the four tests named `...WaitsFor...` in `internal/wk/new_test.go`, then the archived item 42 at `~/Developer/zach-short/archive/wk/passoff/42-stop-two-git-races-from-failing-a-concurrent-wk.md` (its close-out section).

The session rules, in full:

- **Keep `wk hook worktree-create` working when the warm path fails.** Its fallback is a plain `git worktree add`. A lock that cannot be taken must not fail the fallback and must not make it wait without limit. Prove the fallback with `WK_HOOK_FAIL=1`.
- **Print nothing on stdout but the path** in `wk new` and `wk hook worktree-create`. A wait notice goes to stderr.
- **Keep `wk hook subagent-stop` at exit 0.**
- **Never let `gc` force.** Add no `--force` to any `git worktree` call.
- The admin lock is the innermost lock. Take no other lock while it is held, and hold it around the one git call only, never around a checkout, a clone or a command.
- Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory.
- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- Do not edit `~/.wk/*.toml`, `PASSOFF.md` or `HANDOFF.md`. Do not start another session. Commit and push branch `wk/45`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis. Each date is absolute.

## Why this exists

Row 42 removed the failure that a benchmark showed: 3 of 560 concurrent creates. The cause is general. For a moment, a `git worktree add` leaves a sibling admin directory whose `commondir` file is open and empty, and any git call that lists worktrees in that moment dies. wk makes that moment in two more places and reads through it in several. None failed in a benchmark, so this row is prevention. It must cost nothing that a person can see.

## What is fixed

Read these before changing anything; do not relitigate them.

- `underAdminLock` (`internal/wk/new.go`) takes an exclusive `flock` on `<state>/git-admin.lock`. It guards `worktreeAdd` in `createCold`, the add in `startSlot` (`pool.go`), and the first `git sparse-checkout set`.
- The design is a lock, not a retry. Row 42 gives three reasons in its close-out; do not reopen them.
- Calls that make the half-written state and are not guarded: the template add in `template.go` (`worktree add --quiet --detach`), and the hook fallback `plain` in `hook.go`.
- Calls that died on an empty `commondir` in row 42's scratch repository: `git worktree list`, `git worktree move`, `git worktree remove` and `git branch --list`. In wk these are `gitx.Worktrees` and `mainCheckout` (`worktree list --porcelain`), the pool claim in `takeSlot` (`worktree move`), `gc.go` (`worktree prune`, `worktree remove`), and the removes in `pool.go`, `trial.go` and `agent.go`.
- A failed `git worktree add -b` leaves its branch. A failed `--detach` add leaves nothing. A failed list, move or remove changes nothing.
- The hook runs in a process that has no `Env` when the warm path has failed; `plain` uses `h.repo` only. Find how it can reach the state directory before you choose how it takes the lock.
- A `git worktree add` by a person or another tool is outside any wk lock. That is accepted.
- Cost on the fixture (row 42): a burst of 10 at `max_parallel` 10 went from 0.14 s to 0.27 s. On the mini a burst of 10 takes 11.67 s.

## Do these, in order

1. **Map every lock that is held at each unguarded call.** For the template add, the hook fallback, the pool claim and each `gc` call, write which of the template lock, the pool lock, the fill lock, the create slot and the leases lock is held there. Reason: the admin lock must be innermost at every site, and a site that already holds an exclusive lock that excludes every adder needs no second lock.
2. **Guard the two adds** (template, hook fallback). For the hook fallback, a lock that cannot be opened or taken within a short bound lets the add run without it. Test that with `WK_HOOK_FAIL=1` and a held lock.
3. **Decide which readers to guard, and say why for each.** A reader that waits for the admin lock is safe but pays for it on every call; `gitx.Worktrees` runs in many commands. A reader that fails loudly and is retried by its caller on the next gc pass may need nothing. Guard the pool claim's `worktree move`, because its failure costs an agent a worktree. For `gc`, guard or leave, with the reason.
4. **Write a test for each guarded site** in the pattern of `TestNewWaitsForAHalfMadeSibling`: hold the lock, make the half-written sibling, see the call wait, finish the sibling, release.
5. **Show that create time did not move**: the row 42 fixture burst, before and after, both numbers.
6. **Close out** in this file: the lock map, each site's decision, the numbers.

## Ask before building

Nothing. If step 1 shows that one site cannot take the admin lock without a lock inversion, do not build that site. Report it: whether to restructure is the owner's call, and the answer may be no.

## Not in scope, whoever asks

- A retry of any git error.
- A lock inside `gitx.Run` for every caller.
- Any `--force` call, added or removed.
- `new.max_parallel` and every `~/.wk` file.
- A release.

## Hand back

The gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Also run each new test at `-count=20`, and `WK_HOOK_FAIL=1 go test -race -count=1 -run Hook ./internal/wk/ ./cmd/wk/`. Then commit, push `wk/45`, and report the branch, the hash, the lock map and each site's decision. The owner sees no change on a good day.

## Close-out (2026-12-10)

Built on branch `wk/45` by Opus 5.5. The admin lock now guards the template's list and add, the pool claim's list and move, and the hook's first list and its fallback add. gc is unchanged. Create time did not move.

### What git 2.56.0 does beside a half-made sibling

Checked in a scratch repository with a sibling whose `commondir` is empty: `git worktree add` (with `--detach` and with `-b`), `git worktree move`, `git worktree list --porcelain` and `git branch -d` exit 128 with `failed to read .git/worktrees/half/commondir: Undefined error: 0`. `git worktree prune` exits 0 and leaves the half-made entry in place. Each failure comes before git changes anything, except the branch that a failed `add -b` has already made (row 42).

### Lock map

The leases lock (`internal/lease`) is taken by no command at any of these sites. "Admin last" means that the admin lock is taken after every lock in the row and released before any of them, so it stays innermost.

| Site | Locks held at the call | Decision |
|---|---|---|
| Template add, `placeTemplate` (`template.go`) | template exclusive; plus one create slot when a create refreshes it, or the fill lock and one create slot when a pool fill does | Guarded, admin last |
| Template list, `findWorktree` (`template.go`) | the same | Guarded, admin last |
| Hook first list, `gitx.Resolve` in `WorktreeCreate` (`hook.go`) | none | Guarded with a bound |
| Hook fallback add, `plain` (`hook.go`) | none (the warm path has released all of its locks) | Guarded with a bound |
| Pool claim list, `slots` from `takeSlot` (`pool.go`) | pool exclusive | Guarded, admin last |
| Pool claim move, `takeSlot` (`pool.go`) | pool exclusive | Guarded, admin last |
| Pool prune list and status list, `slots` (`pool.go`) | fill and pool exclusive; none for status | Guarded, as a side effect of the claim list |
| Pool slot remove, `removeSlot` (`pool.go`) | fill and pool exclusive | Left |
| gc list, `judgeAll` and `rejudge` (`gc.go`) | none | Left |
| gc prune, `prune` (`gc.go`) | template exclusive | Left |
| gc remove and `branch -d`, `removeOne` (`gc.go`) | none | Left |
| Trial remove (`trial.go`), WorktreeRemove hook remove (`agent.go`) | trial lock; none | Left (not this row's files) |

No site needed a lock inversion. Nothing takes the pool, fill, template or create-slot lock while it holds the admin lock, and the admin lock is never nested in itself.

### Each decision

- **Template add.** Template exclusive keeps out the adds of `wk new` and of the fill and the first sparse set, which all hold it shared, but not the hook fallback, a claim move or a gc list. So the add takes the admin lock. A refresh is rare, so the wait costs nothing that a person sees.
- **Template list.** The list right before the add dies on the same sibling, so guarding the add alone protects nothing: the refresh fails one call earlier. The list takes the lock on its own, and the lock is released between the list and the add.
- **Hook first list.** `gitx.Resolve` runs `git worktree list` before the hook knows the repository, and before the fallback exists. Its failure gives the session no worktree. The hook now reads the repository name with `rev-parse --git-common-dir` (which does not list worktrees), opens its log, and runs `Resolve` under the admin lock of `~/.wk/<repo>`, the directory that `Open` uses.
- **Hook fallback add.** It takes the admin lock by polling `flock.TryTake` for at most `hookAdminWait` (5 s). A holder keeps the lock for one git call, so a longer wait means a stuck holder. A lock that cannot be opened, or that is still held after the bound, lets the add run without it, with a line in `hook.log`. The wait notice goes to stderr. Stdout still holds only the path.
- **Pool claim list and move.** The brief named the move. The list in `slots` runs right before it under the same pool lock and dies on the same sibling, so it is guarded too. Without both, a claim beside a half-made sibling fails and the create falls through to the template (in the test without the fix, the template add then died as well). The wait is one other process's add at most.
- **Pool prune list and status list.** They share `slots` with the claim, so they wait too. Both are rare and nobody waits on them.
- **Pool slot remove, trial remove, WorktreeRemove hook remove.** Left. A `worktree remove` deletes a whole directory, which can take seconds in a real workspace; under the admin lock it would hold every `wk new` for that time, against the rule that the lock covers one short git call. A failure changes nothing, and the next fill or trial run tries again.
- **gc list.** Left. It runs in every pass; a failure fails that pass loudly, changes nothing, and the next launchd pass tries again.
- **gc prune.** Left. It does not die on a half-made sibling and does not remove one (git's own `locked` file covers an add in progress). `TestGCPruneLeavesAHalfMadeSiblingAlone` fails if a later git changes that.
- **gc remove and `branch -d`.** Left, for the reason of the other removes. A refused remove prints a kept line and the next pass tries again; a refused `branch -d` leaves an orphan branch that `applyBranches` judges on the next pass.

### Tests

Each holds the admin lock, makes the half-made sibling, sees the call wait, finishes the sibling and lets the lock go (`raceHeld`, now also `raceHeldAt` for a caller with no Env).

- `TestTemplateRefreshWaitsForAHalfMadeSibling` (`template_test.go`, new file)
- `TestPoolClaimWaitsForAHalfMadeSibling` (`pool_test.go`)
- `TestHookFallbackWaitsForAHalfMadeSibling` (`hook_test.go`): the whole hook with `WK_HOOK_FAIL=1`; it waits at `Resolve`.
- `TestHookPlainAddWaitsForAHalfMadeSibling` (`hook_test.go`): the fallback add alone.
- `TestHookFallbackAddsWhenTheLockStaysHeld` (`hook_test.go`): `WK_HOOK_FAIL=1`, the lock never released, the bound at 200 ms; the worktree is made.
- `TestHookFallbackAddsWhenTheLockCannotBeOpened` (`hook_test.go`): `WK_HOOK_FAIL=1`, the lock path is a directory; the worktree is made.
- `TestGCPruneLeavesAHalfMadeSiblingAlone` (`gc_test.go`): backs the decision to leave prune.

With `underAdminLock` and the hook's lock turned into no-ops, the first four fail with `failed to read .git/worktrees/half/commondir: Undefined error: 0`. With the fix, `go test -race -count=20` on all seven gave 140 passes of 140.

### Create time

A burst of 10 sparse `wk new` calls on a `testrepo` fixture, timed from the first start to the last return, 20 fixtures and 3 bursts an arm (60 bursts); and a burst of 10 pool claims at `max_parallel` 10, 20 fixtures and 2 bursts (40 bursts). Before is an export of `main` at `c960c88`; after is this branch. Two runs an arm, load average 3 to 7. No arm had a failed create.

| Burst | before: median wall | after: median wall |
|---|---|---|
| 10 creates, `max_parallel` 4 | 0.370 s, 0.341 s | 0.332 s, 0.338 s |
| 10 creates, `max_parallel` 10 | 0.295 s, 0.277 s | 0.274 s, 0.270 s |
| 10 pool claims | 0.319 s, 0.296 s | 0.308 s, 0.280 s |

The differences are inside the noise between runs. The plain `wk new` path takes no new lock; the claim takes the admin lock twice but holds the pool lock already, so the claims were serialized before.

### Gate

The whole gate line was green in the worktree on 2026-12-10 (`0 issues.`, `internal/wk` 81.2 s). `WK_HOOK_FAIL=1 go test -race -count=1 -run Hook ./internal/wk/ ./cmd/wk/` fails two tests, `TestHookMakesAWarmWorktreeFromTheSessionsHead` and `TestHookWarmLineNamesAPoolSlot`, on this branch and on `main` alike: they assert a warm create, which `WK_HOOK_FAIL` turns off. Every other hook test passes under it.

### Not done, for the owner

- `gitx.Resolve` (its `mainCheckout` list) runs at the start of every wk command through `Open`, so `wk new` itself can still die on a half-made sibling before it reaches any lock. It fails before it changes anything, and the caller sees the error. Guarding it means a lock in `gitx` or in `cmd/wk`, outside this row's files.
- The removes left above delete directories outside the lock. A half-deleted admin directory may fail another process's list in the same way. Not seen in any benchmark.
- On the mini: the next benchmark run shows the count of failed creates and the burst-of-10 wall against 11.67 s.
