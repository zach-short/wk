# 37. Find where wk gc --apply spends 35 seconds, and cut it

> **`SETTLED AS NO`, 2026-12-08. Do not propose this again without new evidence.**

## Why this is settled as no

The owner answered question 1 on 2026-12-08: this is not worth a row. The reason on record is the benchmark's own reading: 34.85 s for 16 workspaces with six removals is acceptable for a pass that a launchd agent runs in the background (`docs/bench/ANALYSIS.md`, scenario E). The cost of the change is in the removal path, where a cut that skips a check deletes work, so the row needed a Deep review for a gain nobody waits on.

What would reopen it: a measured case where a person or an agent waits on the pass, for example `wk new` held behind the template lock during a gc pass for a time that matters. One fact is banked for that day: each removal takes a new survey of every worktree, and the survey reads `lsof` (`rejudge`, `internal/wk/gc.go:527`).

*Opened 2026-12-07 from the row 19 benchmark. In scenario E, `wk gc --apply` took a median of 34.85 s for 16 workspaces with six removals, and the dry run took 5.78 s. The owner asked on 2026-12-07 for a board row for each speed finding that had none.*

**Model: Opus 5.5 builds, then one independent Fable 5.2 review of the removal path only. Lane Q. Waits on the owner's answer to question 1 below. Work in a plain worktree outside the repository, as rows 31 and 32 did. Files it owns: `internal/wk/gc.go`, `internal/wk/gc_branches.go`, `internal/wk/gc_test.go`, `internal/gitx/gitx.go`, `internal/gitx/gitx_test.go`.**

The tier is Default for the build, because it has to find where the time goes. The removal path gets a Deep review because a speed change there that skips a check deletes work, passes every test that does not cover it, and is found only when someone misses a file.

## Orientation

Read `HANDOFF.md` (the invariants on gc), then `internal/wk/gc.go` in full, then scenario E in `docs/bench/ANALYSIS.md` and `docs/bench/METHOD.md`, then the close-outs of `passoff/31-*.md` and `passoff/32-*.md`. The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`. Never point a test or a manual `wk gc --apply` at a real repository; use `internal/testrepo` fixtures and a scratch `WK_HOME`. Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain`. Never write under `~/.wk` or `~/Library/LaunchAgents`. No comment that says what code does. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line. Never push.

## Why this exists

One launchd agent now runs gc for every scheduled repository (2026-12-07, `HANDOFF.md` log), and ezhomesteading's config asks for a pass every 15 minutes. The pass takes the template lock to prune and runs git in the main checkout, so a slow pass is time in which an agent's `wk new` can wait. A person who runs `wk gc --apply` by hand waits for all of it. The benchmark called the time acceptable for an hourly job and slow for a command a person waits on, so this row is worth doing only if the time is in a place that is cheap to cut.

## What is fixed

Read these before changing anything, and do not relitigate them.

- gc never forces. It runs `git worktree remove` without `--force` (`internal/wk/gc.go:433`) and deletes a branch only when the base already holds it (`gc.go:445`).
- gc judges each candidate again at removal (`removeOne` calls `rejudge`, `gc.go:419`), and `deleteHeld` checks every held file once more right before the delete (`gc.go:460`). These second checks are the design. A faster pass keeps every one of them.
- The time is in the removals: 5.78 s to judge 16 worktrees and 34.85 s to judge them and remove six, so about 29 s for six removals, near 5 s each. The bench did not split that further (`ANALYSIS.md`, scenario E).
- Candidates for the 5 s, none of them measured: `git worktree remove` deleting a workspace's files one by one (a sparse workspace is 205.6 MiB of checked-out files plus `node_modules`), the full second judgment for each removal (`rejudge` takes a new survey of every worktree each time, `gc.go:527`, and the survey reads `lsof`), and the stored-blob read for each held file (`storedAs` in `internal/gitx/gitx.go`).
- The bench ran on the mini with wk 0.1.11. The held-file rule of rows 31 and 32 was in that build.
- 48 of 48 verdicts were right in scenario E (`docs/bench/data/E-verdicts.csv`). The same 48 must be right after the change.

## Do these, in order

1. Measure first, in a fixture or a scratch clone with a scratch `WK_HOME`: time each phase of one `--apply` pass over 16 workspaces with six removable (the judgment, each re-judge, each `deleteHeld`, each `git worktree remove`, each branch delete, the branch pass). Write the split into this file's close-out. Without the split, any change is a guess.
2. If `git worktree remove` itself holds most of the time, stop and report. Its file deletion is git's own work, and the only faster route is to delete the directory another way, which is question 2 below.
3. If the repeated judgment holds the time, cut only the work that is repeated without need. A re-judge needs a fresh answer for the one worktree it is about to remove; it does not need a fresh survey of every other worktree. Keep the re-judge's answer as fresh as it is on 2026-12-07 for the worktree that is removed: its dirty state, its processes, its branch and its held files are all read again at removal.
4. Add a test for each cut that fails when the second check is removed with it. Rows 31 and 32 proved each fix by reverting it in place, and the same proof applies here.
5. Rerun scenario E's 48 verdicts through `docs/bench/run.sh` with a branch binary built by `go build -o` to a scratch path, and compare the removable list of a dry run in ezhomesteading against `main`'s, as row 32 did.
6. Hand the diff of the removal path to a Fable 5.2 reviewer in its own worktree, with the code and without your conclusion.

## Ask before building

Both are the owner's calls, and either answer may be no.

1. **Owner's call.** Is this worth a row? The benchmark's own reading was that 35 s is acceptable for a background job. A no closes the row as `SETTLED AS NO`.
2. **Owner's call.** If the time is inside `git worktree remove`, may gc remove a workspace another way (for example rename the directory aside, run `git worktree prune`, and delete the directory after)? That gives up git's own refusal of a worktree with changes, which the code names as the second guard behind the re-check (`gc.go:431-432`). The safe answer is no.

## Not in scope, whoever asks

`--force`, in any form. A removal that runs in parallel across worktrees. A change to any gc verdict or window. The open findings N1 to N15 of rows 31 and 32. A release tag. The launchd schedule.

## Hand back

The gate must be green with and without `WK_SLOT_HELD=heavy` in the environment:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l cmd internal)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Commit on your branch. The reply gives the time split before and after, the 48 verdicts, the result of the dry-run compare, and the reviewer's findings.
