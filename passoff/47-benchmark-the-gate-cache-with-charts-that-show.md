# 47. Benchmark the gate cache, with charts that show the result

*Opened 2026-12-10. The owner read the "Measured" section of the README and found the results weak: about 2 seconds saved per workspace, the same gate time with wk and without it, and a cap that only cost time. No scenario measures the gate cache, which is where wk can save whole gate runs. The owner asked for this row on 2026-12-10 and said: "i would like for the results of the tests to actually mean something visually".*

**Model: Opus 5.5. Lane P. Waits on nothing. Row 43 (`HELD`) names four of the same files; it is not running, and it must not start while this row is in flight. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 47)"` from the main checkout). The measurement runs on the Mac mini over `ssh mini`. Files it owns: `docs/bench/run.sh`, `docs/bench/chart.py`, `docs/bench/METHOD.md`, `docs/bench/ANALYSIS.md`, `docs/bench/SUMMARY.md`, `docs/bench/data/G.csv` (new), `docs/bench/data/G-queue.csv` (new), `docs/bench/data/G-real.csv` (new), `docs/bench/G-session.svg` (new), `docs/bench/G-queue.svg` (new), `docs/bench/G-real.svg` (new), `README.md`.**

The tier is Default: the row designs a scenario and its pictures. A scenario that flatters the cache, or a chart with a cut axis, passes every gate and misleads every reader.

## Owner's answer, 2026-12-10

The owner runs every timed measurement himself, when a machine is quiet. This row builds only: the scenario, the chart code, the method and a smoke run. Step 5 becomes a smoke run with `RUNS=1` in a scratch folder, to prove that the script and the charts work; its data is not committed. Steps 6 and 7 wait for the owner's data: write the `ANALYSIS.md` and README text as a template with the numbers left to `chart.py`, and say in the close-out which command the owner runs and which command draws the result. The MacBook has a scratch source at `/private/tmp/wk-bench-src/ezhomesteading` and reads its config with `BENCH_CFG_DIR=~/.wk/archive/2026-12-08`; make scenario G work there too (check capacity 2).

## Orientation

You add one scenario to an existing benchmark and draw its result. Read in this order: `CLAUDE.md`, then the README section "Cap heavy gates" from the `[cache]` table to "Fail open", then the top of `internal/slot/cache.go`, then `docs/bench/METHOD.md` (the general rules and one scenario, C-parallel), then `docs/bench/chart.py` (the `Svg` class and `chart_a_cache`), then the README section "Measured".

The session rules, in full:

- Never point the benchmark at a real checkout. It runs against a fresh `git clone --no-hardlinks` of `~/Developer/dan-short/ezhomesteading` on the mini, under `BENCH_DIR=/private/tmp/wk-bench-47`, with a scratch `WK_HOME`.
- Change no `~/.wk` file on either Mac. Read the live slots file and `runs.log`; write only the scratch copies.
- The gate commands run inside `run.sh` directly. The owner allowed that on 2026-11-21 for the benchmark only.
- Write the reading rule and the chart design in `METHOD.md` before the first timed run, and do not change them after the data is seen.
- Report the cases where the cache does not help with the same weight as the cases where it does.
- Remove the scratch folders on the mini at the end and confirm with `ls`. Do not stop any process on the mini that you did not start.
- `chart.py` uses only the Python standard library and writes SVG by hand. Add no dependency.
- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- Do not edit `PASSOFF.md` or `HANDOFF.md`. Do not start another session. Commit and push branch `wk/47`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis. Each date is absolute.

## Why this exists

A reader of the README decides in one look whether wk is worth a try. The charts there show small gains and one loss, because they measure the part of wk with a low ceiling: bun and APFS already make a plain worktree fast. An agent's time goes to its gates. The gate cache lets `wk run` skip a gate that already passed on the same tree, and no scenario measures it. The owner wants a result that a person can read from the picture alone, and wants it to be true.

## What is fixed

Read these before changing anything; do not relitigate them.

- The cache key is a SHA-256 of the tree that `git add --all` would commit, **the absolute directory**, the exact argv, `PATH` and each variable in `cache.env`. So a hit needs the same workspace directory. One agent's pass never serves another agent's workspace. Do not design or describe a cross-workspace hit.
- Only a pass is stored. A failure always runs again. An entry counts for `cache.ttl_hours` (24).
- A hit starts nothing and takes no place in a slot. It writes a `runs.log` line with `cached=1` and `saved=<the stored run time>`.
- `WK_RUN_NO_CACHE=1` makes `wk run` run the command on a cached pass. That is the "cache off" arm.
- The cache is on only for `[[slots.match]]` entries with `cache = true`. On the mini, `~/.wk/ezhomesteading.slots.toml` has it on every check spelling since 2026-12-07. Heavy spellings (the builds) are not cached.
- The baseline in the README: over 2026-11-11 to 2026-12-06, 963 of 4,793 runs passed again after a pass of the same command in the same directory within 10 minutes, for 1.95 h of run time. That is the upper limit of what the cache could save in that period.
- Real use of the cache is almost empty. Read on 2026-12-10: since the cache was turned on (2026-12-07), `~/.wk/slots/runs.log` on the mini holds 28 runs and 1 hit, and on the MacBook 2 runs and 1 hit, because little ezhomesteading work ran in those days. So real hits cannot carry a chart yet. The log before that date (4,825 lines on the mini from 2026-11-11) can: it shows how often a gate was repeated in the same directory.
- A tree that goes back to an earlier state has the earlier key, so an edit followed by its revert is a hit.
- A miss pays for the tree hash through a private index. That cost is part of the result.
- The mini has wk 0.3.4, 64 GiB and other sessions' load on it. `start_run` waits for a 1-minute load of 4 or under and records the load in every row. The check gates use CPU, not much memory, so the row 43 memory preflight does not apply here.

## Do these, in order

1. **Design scenario G and write it in `METHOD.md` first.** Three parts:
   - **G, one agent's session.** In one workspace, for each cached check gate of ezhomesteading (take the spellings from the slots file): run it cold; run it again with no change; change one tracked source file and run it; revert the change and run it. Two arms, cache on and `WK_RUN_NO_CACHE=1`, interleaved, at least 8 rounds. This is the honest shape of the gain: steps 2 and 4 should be hits, steps 1 and 3 should cost a little more than the plain run.
   - **G-queue, several agents.** N workspaces (4 and 8) each run the same gate sequence at the same moment through the check slot at the live check capacity. Record each run's wait for a place and its run time. Reason: a hit takes no place, so the cache should also cut the wait of the agents that miss.
   - **G-real, what real use repeats.** Read the real `~/.wk/slots/runs.log` on the mini (read only). For each day from 2026-11-11, count the gate runs of the spellings that are cached, and among them the passes that repeat a pass of the same command in the same directory within 10 minutes, with their run time. That is an upper limit of what the cache could skip, not a saving: a repeat on a changed tree is a miss. Label it as an upper limit on the chart itself. Give the real hits since 2026-12-07 as a count in the text, and say that the count is too small to read.
2. **Fix the reading rule before the run.** State what counts as a saving (median wall per step, cache on against off, paired by round), the overhead of a miss, and how the G-real upper limit compares with the 963 of 4,793 baseline in the README.
3. **Design the three charts before the run, by these rules.** Each chart must carry its meaning without the text around it.
   - The title is the finding with its number, written after the run from a template fixed now (for example "A repeated gate on an unchanged tree: <x> s without the cache, <y> s with it"). Not "Scenario G".
   - Every bar or line that is compared shares one axis, and each time axis starts at zero.
   - Each value is printed on its mark, with its unit. The reader does not measure against grid lines.
   - `G-session.svg`: one stacked bar per arm for the whole session, one segment per step in a fixed order and color, so the missing segments of the cache arm are the picture. Show the miss overhead as its own thin segment, not hidden in a step.
   - `G-queue.svg`: one row per agent, time left to right, wait and run drawn as different marks, the two arms one above the other on the same time scale.
   - `G-real.svg`: per day, the gate time that ran, with the part that repeated a pass in the same directory within 10 minutes in a second color. The title gives the repeated hours and the words "upper limit". Do not draw the upper limit as a saving, and do not scale it to look larger.
   - Use the colors and the `Svg` helper that `chart.py` already has, and check each SVG in a browser at the width the README shows it.
4. **Build `--scenario G`, `G-queue` and `G-real` in `run.sh`**, in the pattern of `scenario_C_parallel` (the CSV columns, `first_run`, `load_high`).
5. **Run on the mini** in the background, copy the data back, run `chart.py`.
6. **Write the result** in `ANALYSIS.md` and `SUMMARY.md`, with a short part named "Where the cache does not help" (a first run, a changed tree, a failing gate, a heavy build, a gate that reads ignored files).
7. **Update the README section "Measured"**: add the gate cache result with `G-session.svg` and `G-real.svg`, each with one sentence. Leave the 2026-11-22 text and charts as they are, with their date; do not delete a result because it is weak.
8. **Clean the mini**, then close out in this file.

## Ask before building

Nothing. If G shows that the miss overhead is larger than the time the hits save in a realistic session, do not soften it. Report it first in the hand-back: what to do about that is the owner's call.

## Not in scope, whoever asks

- Any change to the cache code or to the cache key, the cross-workspace case included. A finding goes in "Findings for later rows" in `ANALYSIS.md`.
- A second run of scenarios A to F.
- The 16 GB MacBook. ezhomesteading is not on it.
- `docs/bench/PORTFOLIO-DRAFT.md`.
- Any `~/.wk` file, and turning the cache on for a heavy spelling.
- A charting library, a JavaScript chart or an image that is not SVG.

## Hand back

The gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Also `sh -n docs/bench/run.sh` and `python3 docs/bench/chart.py`. Then commit, push `wk/47`, and report the branch, the hash, the three chart titles with their numbers, and the cases where the cache did not help. The owner opens the README on GitHub, branch `wk/47`, and reads the three charts without the text.

## Close-out (2026-12-10)

Built on branch `wk/47`. This row built and did not measure, by the owner's answer of 2026-12-10. No timed run happened, no CSV under `docs/bench/data/` changed, and no SVG or `SUMMARY.md` changed. The README is unchanged: its gate cache text needs the owner's numbers, so `chart.py` writes it into `SUMMARY.md`, section "README text for the gate cache (row 47)", ready to paste under "Measured".

What changed:

- `docs/bench/run.sh`: `--scenario G`, `G-queue` and `G-real`, in the pattern of `scenario_C_parallel` (the scenario columns plus `machine`, `agents`, `agent`, `gate`, `start_offset_s`, `cached`, `log_wait_s`, `log_run_s`, `check_capacity`; `start_run`, `first_run`, `load_high`). G and G-queue use their own scratch `WK_HOME` (`wkhome-g`) whose config has no `[[template.build]]` and no cloned `web/.next/cache`, so no step starts a web build. The MacBook's archived config makes wk print a "retired keys" warning before the `(found)` line, so the old `wk config show` checks refused there. `main` fixed the two old checks in `6dbbeff` (stdout only), which this branch merged; the check in `g_cfg` has the same form.
- `docs/bench/chart.py`: `G-session.svg`, `G-queue.svg` and `G-real.svg`, their `SUMMARY.md` sections and the README block. Each returns at once when its CSV is absent, and two machines in one CSV are never drawn together. With no G data, every existing SVG and `SUMMARY.md` comes out byte for byte as before.
- `docs/bench/METHOD.md`, section "Scenario G, the gate cache (row 47)": the design, the reading rule and the chart design, fixed before any timed run, and the commands.
- `docs/bench/ANALYSIS.md`, section "The gate cache (row 47)": a template to fill from `SUMMARY.md`, with "Where the cache does not help" written from how the cache works.

The smoke run, on the MacBook from `/private/tmp/wk-bench-src/ezhomesteading` with `BENCH_CFG_DIR=~/.wk/archive/2026-12-08`, `BENCH_DIR=/private/tmp/wk-bench-47`, `RUNS=1` and the one gate `packages/core|bunx tsc --noEmit` with `G_EDIT=packages/core/src/index.ts`. G: one round, both arms, exit 0 everywhere; with the cache, steps 2 and 4 were hits (0.09 s each) and steps 1 and 3 were not. G-queue: 2 agents with `G_CHECK_CAP=1`; the waits and the four hits showed in the CSV and the chart. G-real: read a copy of the MacBook's `runs.log`; it holds 1 cached check run and 1 hit from 2026-11-11 on. Its data was not committed. All three charts were checked in a browser at 900 px. `/private/tmp/wk-bench-47` and my preview folders were removed and `ls` confirmed it on both Macs; `/private/tmp/wk-bench-src` stays. Nothing was made on the mini.

Not tested: the scenarios on the mini, with its live config at `~/.wk`, and the default gates in `web`. The guard in `g_cfg` refuses if the mini's config still names a template build after the edit.

The owner's commands. On the mini, from a checkout of `wk/47`, when it is quiet (G about 30 minutes, G-queue about 40, G-real seconds):

```sh
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G --fresh"
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G-queue"
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G-real"
```

The mini has check capacity 8, so 4 or 8 agents never wait there. To see the wait part on the mini too, add a run with `G_CHECK_CAP=2`; it writes its capacity in every row. On the MacBook (check capacity 2), into its own data folder:

```sh
zsh -lc "SRC=/private/tmp/wk-bench-src/ezhomesteading BENCH_CFG_DIR=$HOME/.wk/archive/2026-12-08 BENCH_DIR=/private/tmp/wk-bench-47 BENCH_DATA=docs/bench/data/macbook sh docs/bench/run.sh --scenario G --fresh"
zsh -lc "SRC=/private/tmp/wk-bench-src/ezhomesteading BENCH_CFG_DIR=$HOME/.wk/archive/2026-12-08 BENCH_DIR=/private/tmp/wk-bench-47 BENCH_DATA=docs/bench/data/macbook sh docs/bench/run.sh --scenario G-queue"
```

Then, to draw the result:

```sh
python3 docs/bench/chart.py
mkdir -p docs/bench/macbook && BENCH_DATA=docs/bench/data/macbook BENCH_OUT=docs/bench/macbook python3 docs/bench/chart.py
```

Then remove `/private/tmp/wk-bench-47` on each Mac, fill the `ANALYSIS.md` section from `SUMMARY.md`, and paste the README block.
