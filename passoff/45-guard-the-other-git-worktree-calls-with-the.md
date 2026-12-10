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
