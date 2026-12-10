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
