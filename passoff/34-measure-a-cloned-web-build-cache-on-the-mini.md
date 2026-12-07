# 34. Measure a cloned web build cache on the mini, then decide the config

*Opened 2026-12-07 from the row 19 benchmark. Scenario A found that the first web build was no faster in a wk workspace than in a plain worktree (medians of 43.94 s plain, 39.42 s from the template and 47.23 s from the pool, with ranges that overlap), because the mini's config cloned no part of `web/.next`. The owner asked on 2026-12-07 for a board row for each speed finding that had none.*

**Model: Opus 5.5. Lane P. Waits on nothing: the owner answered question 1 and the quiet window on 2026-12-07 (see "Owner's answers"). Run on the Mac mini (`ssh mini` from the MacBook). Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 34)"` from the main checkout). Files it owns: `docs/bench/run.sh`, `docs/bench/chart.py`, `docs/bench/METHOD.md`, `docs/bench/ANALYSIS.md`, `docs/bench/SUMMARY.md`, `docs/bench/data/A-cache.csv` (new).**

The tier is Default. A benchmark that misleads can pass every gate, and the check is that each number in the write-up comes from a CSV that `run.sh` regenerates.

## Owner's answers, 2026-12-07

Question 1: yes, run the arm. The quiet window: the mini can run the tests with one or two other sessions active, so start when no more than two are, and record the load of every run. Question 2 stays open until the data exists.

## Orientation

You are adding one arm to an existing benchmark. Read `HANDOFF.md`, then `docs/bench/METHOD.md` (the approved method and its 15 questions), then `docs/bench/ANALYSIS.md` (scenario A and "What was not measured"), then `docs/bench/run.sh`. The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`. Never edit `~/.wk/*.toml` or a hook entry in a `.claude/settings.local.json`. The benchmark runs against a fresh `git clone --no-hardlinks` of ezhomesteading under a scratch `WK_HOME`, never against the live checkout. No number is typed into a chart or the text by hand. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line.

## Why this exists

A cloned build cache is the only route by which wk could make the first gate of a new workspace faster. Row 19 showed that wk saves one to two seconds on the way to a ready workspace and nothing after that, and a web build takes about 40 s. If the clone cuts the first build by a real margin, it is the largest speed gain wk has left on ezhomesteading. If it does not, the config stays as it is and the claim leaves the README for good.

## What is fixed

Read these before changing anything, and do not relitigate them.

- The mini is an Apple M5 Pro with 64 GB, and the row 19 runs took place there with wk 0.1.11 (`docs/bench/ANALYSIS.md`, first paragraph). Both Macs now have wk 0.2.0.
- On 2026-11-21 the mini's `~/.wk/ezhomesteading.toml` had eight `clone_dirs` entries, none under `web/.next`, and no `[[template.build]]` step (`docs/bench/METHOD.md:19`, `:109`).
- The MacBook's config differs. On 2026-12-07 its `clone_dirs` held `web/.next/cache` and `web/.next/types`, it had a `[[template.build]]` step in `web`, and its template held a 1.5 GB `web/.next/cache` (`du -sh` in the template; `template.json` says the last refresh was 2026-11-05). So the two Macs disagree, and the mini's config is the one that was measured.
- The slots file trims `web/.next/cache` after each of the three build spellings (`trim_after`, `~/.wk/ezhomesteading.slots.toml:8,13,18`). A trimmed cache may leave nothing useful to clone, so read what `trim_after` removes before you design the arm.
- The owner declined this arm once. Question 5 of `METHOD.md` offered it, and the answer on 2026-11-21 was "as configured only". Question 1 below asks again, with the measured result in hand.
- A cloned cache costs disk. `clonefile` shares blocks at first, and each build then rewrites part of the cache in its own workspace. Scenario B's method (`df` before and after a set of 10) is the way to measure that cost.

## Do these, in order

1. Wait for the owner's answers below. Do not run a timed arm before them.
2. Add a bench-only arm to scenario A in `docs/bench/run.sh`: a bench config with `web/.next/cache` in `clone_dirs` and a `[[template.build]]` step, pool empty, so every workspace comes from the template. Keep the three existing arms and run them interleaved with the new one, because row 19's rule was that a drift in the machine must spread over every arm.
3. Run 5 rounds. For each run record seconds to ready, the first `bunx tsc --noEmit` and the first `bun run build`, with the load average at the start, in `docs/bench/data/A-cache.csv` and in the columns of `A.csv`.
4. Measure the disk cost the way scenario B does, for one set of 10 workspaces with the cloned cache, each after one build.
5. Run one more arm with the template's cache trimmed as `trim_after` would leave it, because that is what a live template holds after a slotted build.
6. Draw the result from the CSV with `chart.py`, and write it into `ANALYSIS.md` under scenario A. State the gain or the absence of one in seconds, with the ranges.
7. Give the owner the exact config lines that would turn the clone on for the mini, and the measured gain and disk cost beside them. Do not edit the config.

## Ask before building

Both are the owner's calls, and either answer may be no.

1. **Owner's call.** Run this arm at all? You answered "as configured only" on 2026-11-21. The reason to ask again is that the measured result showed no build gain, and this arm is the only one that could show one. A no closes the row as `SETTLED AS NO`.
2. **Owner's call.** If the arm shows a gain, which of the two configs is right: the mini's (no clone) or the MacBook's (clone and a template build)? They differ today, and nothing on record says which one is intended.

## Not in scope, whoever asks

Any edit of `~/.wk/*.toml` on either Mac. A change to Go code. A change to the README's claims before the data exists. The other scenarios. A cold bun cache or a cold OS file cache, which row 19 left out for stated reasons.

## Hand back

The gate must be green, although this row should change no Go:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l cmd internal)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

`docs/bench/run.sh` must regenerate `A-cache.csv` from a clean scratch directory. Commit on your branch. The reply names the median first build in each arm, the disk cost per workspace and the config lines for the owner.
