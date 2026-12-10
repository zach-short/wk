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
