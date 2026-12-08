# 35. Find why the pool arm's gates slowed over five runs

> **`DONE - 2026-12-07`: landed on `main`. The slowdown is not real; no fix row was opened.**

*Opened 2026-12-07 from the row 19 benchmark. In scenario A the gates in a pool workspace got slower in each of five runs, and the cause was not found. The owner asked on 2026-12-07 for a board row for each speed finding that had none.*

**Model: Opus 5.5. Lane P, after row 34. Waits on row 34 (it owns the same bench files) and on the owner saying the mini is quiet. Run on the Mac mini (`ssh mini` from the MacBook). Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 35)"` from the main checkout). Files it owns: `docs/bench/run.sh`, `docs/bench/chart.py`, `docs/bench/ANALYSIS.md`, `docs/bench/SUMMARY.md`, `docs/bench/data/A-pool.csv` (new).**

The tier is Default: the row has to find a cause, and a wrong cause would read as right until someone reran the benchmark.

## Orientation

Read `HANDOFF.md`, then scenario A in `docs/bench/METHOD.md` and `docs/bench/ANALYSIS.md`, then `docs/bench/data/A.csv`, then `internal/wk/pool.go`. The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`. Never edit `~/.wk/*.toml` or a hook entry in a `.claude/settings.local.json`. The benchmark runs against a fresh `git clone --no-hardlinks` of ezhomesteading under a scratch `WK_HOME`, never against the live checkout. No number is typed into a chart or the text by hand. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line.

## Why this exists

The pool is the fastest way to a workspace: 0.10 s against 1.58 s from the template. If a pool workspace then runs its gates slower, the pool costs more time than it saves, because one slow build loses more than every create in a burst gains. Five runs are too few to say that this happens, so the first job is to learn whether the effect is real.

## What is fixed

Read these before changing anything, and do not relitigate them.

- The pool arm's first `tsc` took 6.85, 6.64, 8.45, 8.46 and 12.54 s in runs 1 to 5, and its first build took 39.09, 42.14, 47.45, 47.00 and 59.98 s (`docs/bench/data/A.csv`, rows `wk_pool`).
- The other arms did not slow in the same rounds. In run 5 the plain build took 39.53 s and the template build 39.51 s (`A.csv`).
- The 1-minute load at the start of the five pool runs was 3.48, 3.39, 3.48, 3.77 and 4.00. The plain and template arms started run 4 at 3.85 and 4.00 and did not slow as much, so load alone does not explain it.
- The background fill had ended before the gates started: `pool.log` showed each fill done within 2 s of its claim (`ANALYSIS.md`, scenario A).
- A pool workspace is a sparse slot (`pool.sparse_size = 4`) that a claim renames and moves to the wanted commit. A template workspace is a fresh clone. That difference is the first place to look: the slot's age, its index and stat cache after the rename, and whether its `node_modules` still shares blocks with the template.
- Nothing here names a cause. Every item above is a measurement.

## Do these, in order

1. Rerun the pool arm and the template arm of scenario A interleaved, 12 rounds each, with the pool refilled before every pool run as `METHOD.md` describes. Write `docs/bench/data/A-pool.csv` with the columns of `A.csv` plus the slot's age in seconds at the claim. Twelve rounds is the number that separates a trend from noise here; fewer repeats the first result's weakness.
2. If the pool arm does not slow over 12 rounds, write that in `ANALYSIS.md`, replace the open finding with the result, and stop. That is a complete outcome.
3. If it slows, change one thing at a time and rerun 6 rounds for each: run the arm order reversed, run `git status` once in the pool workspace before the gates, claim a slot made seconds ago against one made an hour ago, and compare `du` against `df` for a pool workspace and a template workspace. Each one tests a single cause, so keep them separate.
4. Write the cause with the run that shows it. If the cause is in wk (for example a claim that leaves the index stale), describe the smallest fix and open a board row for it. Do not make the fix in this row.

## Ask before building

1. Answered 2026-12-07: the mini can run the tests with one or two other sessions active. The question was: when is the mini quiet? Each run records its load either way, and row 19 ran on a shared machine by your answer "start now, record the load".

## Not in scope, whoever asks

A change to Go code. A change to `pool.sparse_size` or any other value in `~/.wk/*.toml`. The other scenarios. A fix for the cause, which is a later row.

## Hand back

The gate must be green, although this row should change no Go:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l cmd internal)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

`docs/bench/run.sh` must regenerate `A-pool.csv`. Commit on your branch. The reply says whether the slowdown is real, the cause if one was found, and the number of the fix row if one was opened.

## Close-out, 2026-12-07

Built and run by Opus 5.5 on branch `wk/35`. Not merged to `main`.

What changed: `run.sh --scenario A-pool` runs the template and pool arms of scenario A interleaved, template first, 12 rounds, the pool filled to 4 before every pool run. It writes `data/A-pool.csv` with the columns of `A.csv` plus `slot_age_s`, and the `flag` column carries `fill_wait=<s>`. `chart.py` draws `A-pool-by-round.svg` and the row 35 tables in `SUMMARY.md`, with a least-squares slope and a Spearman rho (one-sided permutation p, 20000 shuffles, fixed seed) for each arm and for the per-round difference. The six older charts are byte-identical. `METHOD.md` has the method and the rule for "the pool arm slows", written before the run. `ANALYSIS.md` replaces the open finding with the result.

Run: the Mac mini, wk 0.2.0 from Homebrew, a fresh scratch clone of ezhomesteading at `a65247385`, 2026-12-07 from 20:23 to 20:50 EST. The 1-minute load at the start of a run was 2.46 to 3.91; no run was marked `load_high`. Every pool run claimed a slot; no step exited non-zero. The scratch clone, the bench `WK_HOME` and the scratch wk checkout were removed from the mini afterwards.

Result: the slowdown is not real. Median first build over 12 rounds: pool 31.66 s (31.55 to 32.94), template 31.71 s (31.43 to 32.86). Pool minus template per round: -0.52 to 0.15 s, median 0.01 s. Pool build slope -0.070 s per round, rho -0.72, p 0.996; difference p 0.957. The rule did not hold, so step 3 did not run. Slot age at the claim was 5.9 to 21.1 s and the refill ended 2.10 to 2.11 s after each claim, before the gates. Row 34's five pool builds (32.64, 31.73, 35.69, 33.77, 33.67 s) also do not rise in order.

Cause of row 19's numbers: not in wk. No line of `internal/wk/pool.go` or `new.go` changed between v0.1.11 and v0.2.0. Row 19's own CSV shows 255.2 MiB written to the disk during its fifth pool `tsc` (against -1.5 to 5.8 MiB in the four before), which points at another process on a machine that then ran a game client and several sessions. Row 19 recorded nothing that names the process. No fix row is needed.

Not done or not checked: step 3, by the rule. The template arm's ready time rose 50 ms over 12 rounds (1.47 to 1.52 s, rho 0.93); its cause was not looked for. `wk_commit` is empty in the CSV because the mini has no Go toolchain; tag `v0.2.0` is `68e47b8`.
