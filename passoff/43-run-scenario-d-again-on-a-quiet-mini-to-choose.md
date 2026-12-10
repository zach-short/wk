# 43. Run scenario D again on a quiet mini to choose its heavy capacity

*Opened 2026-12-10 from the row 36 measurement. Scenario D gave no heavy capacity for the Mac mini, because another session's model server held about 34 GB while it ran. The owner asked for this row on 2026-12-10.*

**Model: Sonnet 5.5. Lane P. Waits on nothing; the preflight in step 2 decides whether the run starts. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 43)"` from the main checkout). The measurement runs on the mini over `ssh mini`. Files it owns: `docs/bench/run.sh`, `docs/bench/METHOD.md`, `docs/bench/ANALYSIS.md`, `docs/bench/SUMMARY.md`, `docs/bench/D-capacity.svg`, `docs/bench/data/D-capacity.csv`, `docs/bench/data/D-capacity-samples.csv`.**

The tier is Mechanical: the script, the stop rule and the reading rule exist, and `chart.py` computes the recommended value from the CSV. A wrong run shows in the `flag` column and in the preflight numbers that the write-up must give.

## Orientation

You run one existing benchmark scenario again and write up its result. Read in this order: `CLAUDE.md`, then the row 36 section of `docs/bench/METHOD.md` ("Row 36: new.max_parallel and the heavy capacity on both Macs"), then the row 36 section of `docs/bench/ANALYSIS.md`, then `docs/bench/run.sh` from `set_heavy` to the end of the D-capacity scenario.

The session rules, in full:

- Report only. Change no code default and no `~/.wk/*.toml` on either Mac. `run.sh` copies the live `machine.toml` into a scratch `WK_HOME` and changes only that copy.
- Never point the benchmark at a real checkout. It runs against a fresh `git clone --no-hardlinks` of `~/Developer/dan-short/ezhomesteading` on the mini, under `BENCH_DIR=/private/tmp/wk-bench-43`.
- Never start more than six builds in one run. Do not weaken the stop rule.
- Remove the scratch clone, the scratch `WK_HOME` and every bench workspace on the mini when the run ends, and confirm it with `ls`.
- Do not kill or stop any process on the mini that you did not start.
- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- Do not edit `PASSOFF.md` or `HANDOFF.md`. Do not start another session. Commit and push branch `wk/43`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis. Each date is absolute.

## Why this exists

The heavy slot capacity decides how many web builds run at the same time on the mini. On 2026-12-06 it was raised from 2 to 6 from one measurement (row 19) at one capacity. The owner wants the value that a comparison supports, so that builds are neither queued without reason nor allowed to push the machine into swap.

## What is fixed

Read these before changing anything; do not relitigate them.

- The mini's live `~/.wk/machine.toml` has heavy 6, check 8 and `min_free_mb = 8192` (read on 2026-12-08). wk on the mini is 0.3.2.
- The reading rule is in `METHOD.md` and does not change: an arm is safe when no run of it was stopped, its lowest `memory_pressure` free percent was 25 or more, and its largest swap growth was under 1 GiB. The recommended capacity is the smallest safe capacity whose median wall is within 10 percent of the lowest median wall among the safe arms, the plain arm included.
- The stop rule on the mini is row 19's: swap used over 4 GiB, or the `memory_pressure` free percent under 15. It reads swap used, not growth, so a run that starts with swap over the limit is stopped at its first sample. That is what spoiled most of the row 36 runs.
- The row 36 data: plain was stopped after about 27 s, heavy 2 finished one run in 109.2 s, heavy 3 was stopped. Those rows stay in the CSV history through git; the new run replaces the files.
- `METHOD.md` planned capacities 1, 2, 3, 4 and 6. Row 36 ran 2, 3, 4 and 6. This row runs all five, which is the script's default `D_CAPS`.
- The command, from `METHOD.md`: `zsh -lc "BENCH_DIR=/private/tmp/wk-bench-43 BENCH_DATA=<out> sh docs/bench/run.sh --scenario D-capacity --fresh"`.

## Do these, in order

1. **Add a preflight to `run.sh` for D-capacity.** Before the first run it reads swap used, the `memory_pressure` free percent and the largest resident process. It refuses to start, with one clear line on stderr, when swap used is over 1024 MB, the free percent is under 50, or one process holds more than 8 GB resident. Reason: the row 36 run was lost to a state that was visible before it began. Give each limit an environment variable with that default, as the other limits have.
2. **Read the mini's state** with the same three numbers and put them in the write-up. If the preflight refuses, do not wait in a loop and do not stop the process that is in the way. Push the preflight change, report the three numbers and the name of the largest process, and end. The owner then decides when to run.
3. **Run D-capacity on the mini**: six builds, plain and heavy 1, 2, 3, 4 and 6, 3 rounds. Run it in the background and expect about 45 minutes.
4. **Copy the data back** into `docs/bench/data/`, run `chart.py`, and check that `SUMMARY.md` gives a recommended capacity or says that no arm is safe.
5. **Write the result** as a new dated section in `ANALYSIS.md` and a "What ran" line in `METHOD.md`. Give the recommended heavy capacity and the exact config line, or say plainly that the rule gave none. State what other load ran on the mini during the run.
6. **Clean the mini** and confirm with `ls /private/tmp | grep wk-bench`.
7. **Close out** in this file.

## Ask before building

Nothing. A refused preflight is a result, not a question.

## Not in scope, whoever asks

- Any change to `~/.wk/machine.toml` or another `~/.wk` file. The owner applies the value.
- The MacBook. ezhomesteading is not on it.
- The check capacity and `new.max_parallel`.
- A change to the reading rule or to the stop rule after the data is seen.
- The `min_free_mb` behaviour (row 44).

## Hand back

The gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Also `sh -n docs/bench/run.sh`. Then commit, push `wk/43`, and report the branch, the hash, the recommended heavy capacity with its config line, and the preflight numbers. The owner reads the "What to set" lines and edits `~/.wk/machine.toml` on the mini.

## Close-out (2026-12-10)

Done: the preflight in `docs/bench/run.sh` (`preflight_cap`, limits `D_PRE_SWAP_MAX_MB`, `D_PRE_FREE_MIN_PCT`, `D_PRE_PROC_MAX_MB`), checked here against a pass, and a refusal forced with a low limit. Not done: the run. On the mini the preflight would refuse: swap used 2068.5 MB (limit 1024), free 79 to 80 percent (limit 50, met), largest process `llama-server` (Qwen3.6-35B-A3B) at about 33.7 GB resident (limit 8 GB). Per this item, I did not wait, did not stop the process and made no scratch folder on the mini. `ANALYSIS.md` and `METHOD.md` record it. No data files changed, no `SUMMARY.md` change, no recommended capacity. The preflight itself was not run on the mini, because the script is not there; the three numbers were read on the mini with the same commands. The owner reruns when the model server is gone.
