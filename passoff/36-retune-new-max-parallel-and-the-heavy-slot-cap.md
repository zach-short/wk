# 36. Retune new.max_parallel and the heavy slot cap from a second measurement

*Opened 2026-12-07 from the row 19 benchmark. Two caps cost time on the mini and protected nothing that was at risk there: `new.max_parallel = 2` finished a burst of ten later than 10 did, and the heavy slot cap doubled the wall time of six web builds. The owner asked on 2026-12-07 for a board row for each speed finding that had none.*

**Model: Opus 5.5. Lane P. Waits on nothing: the owner answered the three questions on 2026-12-08 (see "Owner's answers"). The measurement runs on both Macs. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 36)"` from the main checkout). Files it owns: `docs/bench/run.sh`, `docs/bench/chart.py`, `docs/bench/ANALYSIS.md`, `docs/bench/SUMMARY.md`, `docs/bench/data/C-parallel.csv` (new), `docs/bench/data/D-capacity.csv` (new), `internal/config/config.go`, `internal/config/config_test.go`, `README.md`.**

The tier is Default: the row chooses two values from data, and a wrong value passes every gate and shows only when a machine runs short of memory or a burst runs late.

## Owner's answers, 2026-12-08

Question 1: yes, two builds on the MacBook, at capacity 1 and 2, under the stop rule of row 19. Question 2: yes, compare more than one heavy capacity on the mini. Question 3: report only. The row changes no code default and no config; it gives the owner the measured values and the config lines. So step 6 does not run, and `internal/config/config.go`, `internal/config/config_test.go` and `README.md` leave this row's files.

## Held, 2026-12-08

The Mac mini went off during this row's smoke test and stays off for now, and ezhomesteading is no longer on the MacBook, so neither part can run. The method is written in `METHOD.md` on branch `wk/36`. No timed run finished.

State on 2026-12-08, for the session that picks this up: branch `wk/36` is pushed at `f47dbd7` with two commits, the `--scenario C-parallel` and `D-capacity` code in `run.sh` and `chart.py`, and the row's section in `METHOD.md`. It is not merged. Its worktree is `.claude/worktrees/wk-36`. The first session is archived. A scratch clone from its smoke test may still be on the mini; look for it and remove it before the first timed run.

## Orientation

Read `HANDOFF.md`, then scenarios C and D in `docs/bench/METHOD.md` and `docs/bench/ANALYSIS.md`, then `internal/wk/new.go:150-170` and the README sections "Cap heavy gates" and "Measured". The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`. Never edit `~/.wk/*.toml` or a hook entry in a `.claude/settings.local.json`. The benchmark runs against a fresh `git clone --no-hardlinks` of ezhomesteading under a scratch `WK_HOME`, never against the live checkout. No number is typed into a chart or the text by hand. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line.

## Why this exists

A cap that is too low makes every agent in a fan-out wait for nothing. On the mini, six slotted builds took 119.6 to 122.5 s against 57.0 to 61.1 s plain, so a fan-out of six agents loses about a minute at every build. A cap that is too high can exhaust memory on the 16 GB MacBook, which is the case the cap was written for. The two Macs need different values, and only one of them has been measured.

## What is fixed

Read these before changing anything, and do not relitigate them.

- `new.max_parallel` defaults to 2 in code (`internal/config/config.go:183`) and is 2 in the MacBook's `~/.wk/ezhomesteading.toml`. The comment there gives the reason: a burst on 2026-10-16 showed that APFS ran concurrent clones one after another.
- On the mini, scenario C contradicted that at a burst of ten: the last workspace was ready after 13.03 s with 2 and after 11.65 s with 10, although each create took longer with 10 (a median of 11.22 s against 7.62 s) (`ANALYSIS.md`, scenario C). Only the values 2 and 10 were run.
- On the mini the caps were heavy 2 and check 4 on 2026-11-21 (`METHOD.md:18`). On the MacBook they are heavy 1, check 2 and db 1 (`~/.wk/machine.toml`, 2026-12-07).
- (Superseded 2026-12-07: row 34's session read the mini's live `machine.toml` and found heavy capacity 6 and `min_free_mb = 8192`. Read the live file before step 3, and choose the capacities to compare from what it holds then.)
- In scenario D on the mini, free memory fell by at most 21,319 MB for six plain builds and never went below 27,031 MB. That drop is larger than the MacBook's whole 16 GB, so the MacBook's cap of 1 may be right. This is an inference: no run has taken place on the MacBook (`ANALYSIS.md`, scenario D).
- The owner capped scenario D at six builds and one capacity (questions 8 and 9 of `METHOD.md`). Question 2 below asks to widen that.
- `~/.wk/machine.toml` is the owner's file on each Mac. This row hands over values and never writes them.
- The MacBook's disk is small (47 GB free on 2026-12-07, `library/machines.md`), and a set of ten workspaces uses about 2 GB of `df`. Keep the MacBook runs small and remove the scratch clone after them.

## Do these, in order

1. Wait for the owner's answers below.
2. On the mini, run scenario C with `max_parallel` at 2, 4, 6 and 10, for bursts of 4 and of 10, 10 bursts each, into `docs/bench/data/C-parallel.csv`. The burst of 4 matters because most real fan-outs are smaller than ten, and a value that wins at ten may lose at four.
3. On the mini, run scenario D with six builds at heavy capacity 2, 3, 4 and 6, 3 runs each, into `docs/bench/data/D-capacity.csv`, with the memory samples row 19 took. Keep row 19's stop rule: stop at swap over 4 GiB or free memory under 15 percent.
4. On the MacBook, if the owner allows it, run scenario C at 2 and 4 for a burst of 4, and scenario D with two builds at capacity 1 and 2. Stop the plain arm at the same rule. Two builds is the smallest test that can show whether capacity 2 is safe there.
5. Draw both from the CSVs and write the result into `ANALYSIS.md`.
6. If the data supports a different default for `new.max_parallel` and the owner agrees, change it in `internal/config/config.go:183` with its test, and correct the README sentence that says APFS runs concurrent clones one after another.
7. Give the owner the heavy and check capacities to set on each Mac, with the wall time and the lowest free memory beside each value.

## Ask before building

All three are the owner's calls, and any answer may be no.

1. **Owner's call.** May the row run builds on the MacBook? It has 16 GB and little disk, and two plain builds at once may press on memory. A no leaves the MacBook's caps as they are, on the inference above.
2. **Owner's call.** May scenario D run at capacities 3, 4 and 6 on the mini? You held it to capacity 2 and six builds on 2026-11-21.
3. **Owner's call.** Should the code default of `new.max_parallel` change if the data supports it, or only the mini's config? The default reaches all twelve repositories at the next release.

## Not in scope, whoever asks

Any edit of `~/.wk/*.toml` on either Mac. A release tag. A change to how slots queue (`order`, `max_wait_seconds`, `min_free_mb`). More than six builds at once. Scenarios A, B, E and F.

## Hand back

The gate must be green:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l cmd internal)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

`docs/bench/run.sh` must regenerate both new CSVs. Commit on your branch. The reply gives the recommended `max_parallel`, the capacities for each Mac, and the exact lines for the owner to put in `~/.wk/machine.toml`.

## Close-out, 2026-12-10

Measured on the Mac mini from 22:58 EST on 2026-12-09 to 00:47 EST on 2026-12-10 with wk 0.3.1, on branch `wk/36`, not merged. Data: `docs/bench/data/C-parallel.csv`, `D-capacity.csv`, `D-capacity-samples.csv`. Result: `docs/bench/ANALYSIS.md`, section "Scenarios C and D again, at several caps (row 36)", and `docs/bench/SUMMARY.md`, section "Row 36: the values the fixed rules give", which `chart.py` now computes from the CSVs by the rules in `METHOD.md`.

- **new.max_parallel.** Scenario C ran as written: 2, 4, 6 and 10, bursts of 4 and 10, 10 rounds, 80 bursts. The fixed rule gives 4 for the mini. No value was slower than 2 at either burst size. 3 of 560 creates failed on two git races (a `.git/config` lock and a half-made sibling's `commondir`); see "Findings for later rows".
- **Heavy capacity.** Scenario D ran plain and at heavy 2, 3, 4 and 6 (`D_CAPS="2 3 4 6"`, as step 3 names; capacity 1 did not run). Another session started a `llama-server` holding about 34 GB at 23:55, so D began with the free figure at 25 percent. The plain arm and heavy 3 were stopped by the rule, heavy 2 finished one run, and the later runs started with swap over 4 GiB and were stopped at once. No arm is safe by the fixed rule, so the row gives no heavy capacity. Scenario D needs another run on a mini with no large model resident.
- **MacBook.** Step 4 did not run: ezhomesteading is no longer on the MacBook. Its caps are not measured.
- **Not done by the owner's answer.** Step 6 (code default) and every `~/.wk` file on both Macs are unchanged.
- **Mini clean-up.** No scratch clone or scratch `WK_HOME` from the first session's smoke test was on the mini (it rebooted since; `/private/tmp` held no bench directory). This session's `/private/tmp/wk-bench-36`, `wk-bench-36-src` and `wk-bench-36-out` were removed.
- **Gate.** Green in the worktree on 2026-12-10.
