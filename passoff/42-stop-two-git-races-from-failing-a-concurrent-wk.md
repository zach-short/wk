# 42. Stop two git races from failing a concurrent wk new

*Opened 2026-12-10 from the row 36 measurement. 3 of 560 concurrent creates on the Mac mini failed on a race inside git, not on a timeout. The owner asked for this row on 2026-12-10.*

**Model: Opus 5.5. Lane P. Waits on nothing. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 42)"` from the main checkout). Files it owns: `internal/wk/new.go`, `internal/wk/new_test.go`, `internal/wk/pool.go`, `internal/gitx/gitx.go`, `internal/gitx/gitx_test.go`.**

The tier is Default: the row has to choose between a retry and a lock, and a retry that is too wide hides a real git error behind a delay, which no gate shows.

## Orientation

You pick up one defect in `wk new`, found by a benchmark, with no fix started. Read in this order: `CLAUDE.md`, `docs/conventions-go.md`, then `internal/wk/new.go` from `takeCreateSlot` to `checkout`, then the row 36 section of `docs/bench/ANALYSIS.md` ("Scenarios C and D again, at several caps").

The session rules, in full:

- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- `wk new` prints nothing on stdout but the path. Progress and any retry notice go to stderr through `e.say`.
- Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory. No test touches a real repository.
- Never let any path force: no `--force` on a `git worktree` command.
- Do not edit `~/.wk/*.toml`, `PASSOFF.md` or `HANDOFF.md`. Do not start another session.
- Commit and push your branch `wk/42`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis.

## Why this exists

wk exists so that many agents can each get a warm worktree at the same moment. A create that fails at random under exactly that load breaks the one promise the tool makes. As of 2026-12-10 the failure is loud (`wk new` exits non-zero and leaves the workspace for inspection), so an agent loses its worktree and a person must clean up. Row 36 also recommends `new.max_parallel = 4` for the mini, and a higher value gives the second race more chances.

## What is fixed

Read these before changing anything; do not relitigate them.

- **Race 1, the config lock.** On a clone where no sparse workspace was made before, the first concurrent creates fail with `could not lock config file .git/config`. The cause is `git sparse-checkout set`, which writes `extensions.worktreeConfig` to the shared config the first time (`checkout` in `internal/wk/new.go`, the `sparse-checkout set --no-cone` call). After one create has written the setting, this race does not occur again. Seen 1 time: `max_parallel` 2, burst of 4, round 1, on the fresh clone.
- **Race 2, the half-made sibling.** `git worktree add` fails with `failed to read .git/worktrees/<other>/commondir` when another `git worktree add` has made the sibling's admin directory but not yet its `commondir` file. The call is `worktreeAdd` in `internal/wk/new.go`. Seen 2 times: `max_parallel` 6, bursts of 10, rounds 5 and 10.
- wk itself has no reference to `worktreeConfig`: git sets it. `gitx.Run` has no retry of any kind.
- `takeCreateSlot` already holds one of `new.max_parallel` file locks for the whole clone and checkout, and `internal/flock` is the house lock (`flock.Take`, `flock.TryTake`). Copy that pattern; add no new lock library.
- `pool.go` runs its own `git worktree add --no-checkout --detach` in the pool fill. It can be the half-made sibling, or meet one.
- The create times that the fix must not hurt are in `docs/bench/SUMMARY.md`, "Scenario C, new.max_parallel by burst size (row 36)": a burst of 10 at `max_parallel` 4 has a median wall of 11.67 s.
- The benchmark's scratch logs were removed from the mini. The exact messages above are the record.

## Do these, in order

1. **Reproduce each race in a test first.** Use a `testrepo` fixture and many concurrent creates on a fresh repository with `workspace.sparse_exclude` set. A fix with no failing test before it is a guess. If a race does not reproduce in 200 tries, say so in the close-out and build a test that injects the error text instead.
2. **Find what a failed attempt leaves behind.** For each race, read whether the failed `git` call left a branch, an admin directory under `.git/worktrees/` or a workspace directory. A retry is only safe when the second attempt starts from the same state as the first, or cleans exactly what the first one made.
3. **Choose the design and write the reason in the close-out.** The two candidates: (a) retry the one git call a small, bounded number of times, only when stderr matches the exact race message; (b) hold a short exclusive `flock` around the two racing steps only (`git worktree add`, and the first `sparse-checkout set`), with the slow `read-tree` and the clones outside it. A retry must never match a wider error than the two messages, because a real config or worktree error must still fail at once.
4. **Apply the same guard to the pool fill's `git worktree add`** in `pool.go`, because it shares the admin directory with `wk new`.
5. **Show that create time did not move.** Run the package benchmarks or a timed burst of 10 in a fixture before and after, and give both numbers. Do not run `docs/bench/run.sh` against a real repository.
6. **Close out** in this file: what reproduced, what a failed attempt leaves, the design and why, the before and after numbers.

## Ask before building

Nothing. If step 2 shows that a failed attempt cannot be cleaned without a force, stop and report: that would be the owner's call, and the answer may be no.

## Not in scope, whoever asks

- Any change to `new.max_parallel`, its default or any `~/.wk` file.
- A retry of git errors in general, or a retry inside `gitx.Run` for every caller.
- The `wk hook worktree-create` fallback path, unless step 1 shows the same race there; then report it and do not fix it here.
- The `min_free_mb` finding and the scenario D rerun from row 36.
- A release. Merged is not shipped, and the release is a separate step.

## Hand back

The gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Also run the new race test 20 times (`go test -race -count=20 -run <name> ./internal/wk/`) and give the result. Then commit, push `wk/42`, and report the branch and the hash. The owner sees no change on a good day; the proof is the test and the count of failed creates in a later benchmark run.

## Close-out (2026-12-10)

Built on the MacBook with git 2.56.0 (Homebrew), in worktree `wk-42` on branch `wk/42`.

### What reproduced

- **Race 2 reproduced.** Bursts of 10 sparse `wk new` calls on `testrepo` fixtures, each fixture warmed by one full create, failed with `fatal: failed to read .git/worktrees/<other>/commondir: Undefined error: 0`: 3 of 300 creates at `max_parallel` 10, then 18 of 2,000 (200 fresh fixtures, one burst of 10 each). The errno 0 says that git read an empty file: the sibling had opened `commondir` and not yet written it. A sibling with no `commondir` at all does not fail, because git then falls back to the admin directory itself.
- **Race 1 did not reproduce.** 200 fresh fixtures with a burst of 4 and 200 with a burst of 10 (2,800 creates, each burst the first sparse checkout of its repository) gave no `could not lock config file`. 40 rounds of 8 concurrent `git sparse-checkout set` in bare git gave none either. The likely reason: git 2.56 waits about 1.2 s for `.git/config.lock` before it fails (`git config x.y 1` with the lock held exits after 1.21 s), so a second writer fails only when the first holds the lock longer than that. The mini was under heavy memory pressure in row 36, or its git is older. The test for race 1 therefore holds `.git/config.lock` itself.

### What a failed attempt leaves

Read in a scratch repository with a sibling admin directory whose `commondir` was empty.

- **`git worktree add -b <branch>` (wk new):** exit 128, no workspace directory, no admin directory, but **the branch is left**. git makes the branch before it lists the worktrees. A second attempt then fails with `a branch named '<branch>' already exists`. A retry would have to delete that branch first.
- **`git worktree add --detach` (pool fill):** exit 128 and nothing left. A second attempt after the sibling finished succeeded.
- **`git sparse-checkout set` with the shared config locked:** exit 1 with `could not lock config file`, `failed to set extensions.worktreeConfig setting`. The admin directory holds no `config.worktree` and no `info/sparse-checkout`, and the shared config is unchanged. A second attempt succeeded.

No case needs a force to clean.

### The design: a lock, not a retry

`underAdminLock` in `internal/wk/new.go` holds an exclusive `flock` on `<state>/git-admin.lock` around the `git worktree add` of `wk new`, the `git worktree add` of the pool fill (`startSlot` in `pool.go`), and `git sparse-checkout set` while `extensions.worktreeConfig` is not yet on. A later sparse checkout reads that setting first and takes no lock, because git then writes only the worktree's own `config.worktree`. The slow `read-tree` and every clone stay outside the lock. The lock is the innermost one: it is taken under the create slot and the shared template lock, and nothing else is taken while it is held. A waiter says `waiting: another wk process is writing the shared git directory` on stderr.

Why the lock:

1. A retry of the `wk new` add is not a retry of one call. The failed add leaves its branch, so the second attempt must first delete a ref, and must be sure that the ref is the one it made and not a concurrent `wk new` of the same row.
2. A retry matches stderr text. The text of race 1 never appeared on this machine, and both texts can change with the git version. A lock does not depend on what git prints, so a real config or worktree error still fails at once, with nothing in between.
3. The two calls are short. With the lock they run one at a time, and the cost is their own run time, not a delay chosen by guess.

What the lock does not cover: a `git worktree add` that wk does not run (a person, or another tool), the template refresh's own `git worktree add` (`template.go`), the plain fallback of `wk hook worktree-create` (`hook.go`, `plain`), and git calls that only list worktrees. The last group can meet a half-made sibling too: in the same scratch repository, `git worktree list`, `git worktree move`, `git worktree remove` and `git branch --list` each died on the empty `commondir`. In wk that means the pool claim (`slots` and `worktree move` in `takeSlot`) and `wk gc`. None of these failed in a benchmark. They are findings for a later row, not fixed here.

### Tests

`internal/wk/new_test.go`. Each test holds the admin lock as a concurrent wk process would, puts the shared git directory in the half-written state, waits until the call under test says it is waiting, then finishes the state and lets the lock go.

- `TestNewWaitsForAHalfMadeSibling`: `wk new` beside a sibling with an empty `commondir`.
- `TestPoolSlotWaitsForAHalfMadeSibling`: the pool fill's add beside the same sibling.
- `TestSparseCheckoutWaitsForTheSharedConfig`: the first sparse checkout while `.git/config.lock` is held.
- `TestLaterSparseCheckoutDoesNotWaitForTheAdminLock`: once `extensions.worktreeConfig` is on, a sparse checkout does not wait for a held admin lock.

Without the fix, the first three fail with the exact messages: `failed to read .git/worktrees/half/commondir: Undefined error: 0` (twice) and `could not lock config file .../.git/config: File exists`. With the fix all four pass, and `go test -race -count=20` on them gave 80 passes of 80.

### Create time

A burst of 10 sparse creates on a `testrepo` fixture, timed from the first start to the last return, with test binaries built from the code before and after the fix and run in turn (20 fixtures, 3 bursts each, 60 bursts an arm, load average about 3.7):

| max_parallel | before: median wall | after: median wall | before: median create | after: median create |
|---|---|---|---|---|
| 4 | 0.286 s, 0.288 s | 0.326 s, 0.366 s | 0.189 s, 0.191 s | 0.193 s, 0.206 s |
| 10 | 0.140 s, 0.132 s | 0.268 s, 0.267 s | 0.135 s, 0.128 s | 0.215 s, 0.212 s |

(Two runs per arm. One before run at 10 had 3 `commondir` failures; no after run had a failure.) A first version that also locked every sparse checkout cost more (0.481 s at 4, 0.297 s at 10), so the sparse lock was narrowed to the first one.

The fixture makes the cost look large, because a fixture create takes about 0.13 s and the locked add is a tenth of it. The cost is the sum of the locked calls when every create queues at once: 10 adds of about 13 ms each in the fixture. In a scratch repository with 20,000 files, 2,000 branches and 30 worktrees, `git worktree add --no-checkout -b` took a median of 20 ms (largest 52 ms) and a later `git sparse-checkout set` 7 ms. So a burst of 10 can lose at most about 0.2 s, against the 11.67 s median wall of a burst of 10 at `max_parallel` 4 on the mini (`docs/bench/SUMMARY.md`), and less when the creates do not all reach the add at the same moment. At `max_parallel` 4 they do not. The proof on the mini is the next benchmark run: the count of failed creates, and the burst-of-10 wall against 11.67 s.

### Gate

The whole gate line was green in the worktree on 2026-12-10 (`0 issues.` from golangci-lint, `internal/wk` 69.6 s).
