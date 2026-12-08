# What wk saves, measured

Board row 19. The runs took place on 2026-11-22 between 00:20 and 02:20 EST, on an Apple M5 Pro with 15 cores and 64 GiB on APFS, with wk 0.1.11 (`e4ed909`) from Homebrew. They ran against a scratch clone of ezhomesteading at `80ce82149` under a scratch `WK_HOME`. `METHOD.md` gives the method the owner approved, and `SUMMARY.md` gives every figure below. `chart.py` generates both the charts and `SUMMARY.md` from the CSVs in `data/`. The results hold for this machine only.

The machine was not idle. A Lunar Client Java process (a game client, about 9.6 GB resident) and several Claude Code sessions were running. The 1-minute load at the start of a run was between 1.83 and 4.31 (`SUMMARY.md`, "Run conditions"). Only one run started above 4 after the 5-minute wait: the first cold-template run of scenario A, which is marked `load_high` in `data/A.csv`. No run was stopped.

## Scenario A: time to a workspace, then its first gates

![Scenario A chart](A-time-to-first-gate.svg)

With plain `git worktree add` and the documented manual setup, a workspace was ready in a median of 2.44 s. With `wk new` from a warm template it took 1.58 s, and from a ready pool slot it took 0.10 s. A cold template, where `wk new` must build the template first, took 3.84 s. That is slower than the baseline, but it meets the config's `max_seconds_cold = 10`. These are the medians of runs 2 to 5 (`data/A.csv`). The spread was narrow; for the baseline it was 2.34 to 2.45 s.

That is the whole saving: about a second per workspace from the template and about two from the pool. The baseline is already fast, because on macOS bun installs with `clonefile` from its warm cache, so a plain `bun install` finishes in about 2 s.

The first gates do not get faster. The median of the first web `tsc` was 7.87 s for the baseline, 7.38 s for a template workspace and 8.45 s for a pool workspace. The median of the first web build was 43.94, 39.42 and 47.23 s, and the ranges overlap. The config clones no part of `web/.next` today and the template has no build step, so every first build in every arm is cold. The row expected a gain from a cloned build cache, and none can show with this config.

The pool arm got slower over its five runs. Its `tsc` went from 6.85 s in run 1 to 12.54 s in run 5 and its build from 39.09 s to 59.98 s, while the other arms did not slow in the same rounds. Row 35 ran the template and pool arms again for 12 rounds and found no such slowdown; see the section on row 35 below.

## Scenario A with a cloned web build cache (row 34)

![Scenario A with a cloned cache](A-cache-first-build.svg)

The owner said yes to this arm on 2026-12-07. The runs took place that evening between 19:01 and 19:54 EST on the same Mac mini, with wk 0.2.0 from Homebrew, against a fresh scratch clone of ezhomesteading at `a65247385`. The mini has no Go toolchain on its `PATH`, so `run.sh` could not read the binary's commit and the `wk_commit` column is empty; tag `v0.2.0` is `68e47b8`. Every arm ran 5 times, interleaved by round. The 1-minute load at the start of a run was between 2.09 and 4.00, and no run was marked `load_high` (`SUMMARY.md`, "Run conditions"). Five Claude Code sessions and one remote-control session were open on the mini, all idle at the start.

Two arms were added to the three of row 19. Both clone `web/.next/cache` from a template that runs `bun run build`, with an empty pool. In `wk_cache` the template's cache was built at the commit every workspace sits at. In `wk_cache_stale` it was built at `8bf84c92ba6d`, 38 commits and 29 hours behind, and the template then moved to the head by a light refresh, which keeps the cache. That is what a live template holds between two `bun.lock` changes, because only a full refresh builds. The arm the item file asked for, a cache trimmed as `trim_after` leaves it, is the `wk_template` arm: `trim_after` removes the whole directory, and `wk run` never trims in the template (`METHOD.md`, row 34 section).

A cache built at the same commit made the first web build faster. Over runs 2 to 5 the median first build was 28.87 s (28.68 to 29.04 s) with the clone, against 33.79 s (33.07 to 34.18 s) for a template workspace without it, 33.72 s (31.73 to 35.69 s) from the pool and 33.08 s (32.20 to 35.21 s) for the baseline (`data/A-cache.csv`). That is about 4.9 s, or 15 percent, off a template workspace's first build, and the ranges do not overlap. The disk sets show the same gap: ten builds one after the other took 290.7 s with the clone and 344.2 s without it.

A cache from a day earlier gave nothing. Its median first build was 33.16 s (31.39 to 33.36 s), inside the range of the arms with no cache. I measured one age only, so where between the same commit and 38 commits back the gain is lost is not known.

The clone costs no time and no disk per workspace. A workspace was ready in a median of 2.18 s with the clone and 2.03 s without, with ranges that overlap (1.55 to 2.97 s and 1.57 to 2.35 s). By `df`, ten creates used 222.2 MiB per workspace with the clone and 222.1 MiB without, because `clonefile` shares the blocks. One build then used 845.7 and 846.1 MiB per workspace, and removing `web/.next/cache` afterwards, as `trim_after` does after a slotted build, gave back 787.1 and 787.5 MiB. So a build writes its whole cache new whether it started from a clone or not, and the shared blocks are not kept. The cost is the template's own cache, 801.5 MiB by `du`, once per template. The first `tsc` did not change: its medians were 6.56 to 6.88 s across the five arms.

The live template on the mini holds an 808 MiB `web/.next/cache` dated 2026-11-06 (`du -sh`, read only), which no line of its config clones and no step of it builds.

For the owner, the lines that would turn the clone on in the mini's `~/.wk/ezhomesteading.toml` are these. This row did not edit the file.

```toml
[template]
clone_dirs = ["native/node_modules", "node_modules", "packages/api/node_modules", "packages/config/node_modules", "packages/core/node_modules", "packages/eslint-config/node_modules", "packages/icons/node_modules", "web/node_modules", "web/.next/cache"]

[[template.build]]
dir = "web"
run = ["bun", "run", "build"]
```

With these lines alone, the template builds only on a full refresh, which wk 0.2.0 runs when `bun.lock` changes or the template is missing. Between two such changes the cache grows old while `main` moves (on 2026-12-07 the mini's `main` was 152 commits past its last `bun.lock` change of 2026-12-05, by `git rev-list --count`), and a cache 38 commits old bought nothing here. The 4.9 s gain is real only while the template's last build is near the commit a workspace starts from, which in wk 0.2.0 takes a full `wk template refresh`, and a cold build of about 33 s, each time `main` moves. Which of the two Macs' configs is right stays question 2 of the item file, the owner's call.

## Scenario A, the pool arm over 12 rounds (row 35)

![Scenario A by round](A-pool-by-round.svg)

The slowdown of row 19 is not real. Row 35 ran the template arm and the pool arm of scenario A again on the same Mac mini on 2026-12-07, interleaved, template first, for 12 rounds, with wk 0.2.0 from Homebrew against a fresh scratch clone of ezhomesteading at `a65247385`. The runs started between 20:23 and 20:50 EST. The 1-minute load at the start of a run was between 2.46 and 3.91, and no run was marked `load_high` (`SUMMARY.md`, "Run conditions"). Every pool run claimed a slot, and none of the 72 steps exited non-zero (`data/A-pool.csv`).

Over the 12 rounds the pool arm's first build took a median of 31.66 s (31.55 to 32.94 s) and the template arm's 31.71 s (31.43 to 32.86 s). In each round the pool build minus the template build was between -0.52 and 0.15 s, with a median of 0.01 s. The first `tsc` gave the same picture: 6.44 s from the pool and 6.45 s from the template. Neither arm got slower with the rounds. The pool build's least-squares slope was -0.070 s per round, with a Spearman rho of round against seconds of -0.72: it got slightly faster, as the template arm did (-0.056 s per round). The rule that `METHOD.md` fixed before the run asked for a positive slope with a one-sided p below 0.05 in the pool build and in the per-round difference. The pool build's p was 0.996 and the difference's 0.957, so the rule did not hold and step 3 of the item file did not run.

The run also tested the two causes the item file named first. Every claimed slot was young, 5.9 to 21.1 s old at the claim, because the template arm drains the pool before every pool run, as it did in row 19. The background refill ended 2.10 to 2.11 s after each claim, before the gates started. Row 34's five pool runs on the same evening agree: its first builds took 32.64, 31.73, 35.69, 33.77 and 33.67 s in rounds 1 to 5, a peak in round 3 and no rise in order (`data/A-cache.csv`).

Nothing on the claim path changed between wk 0.1.11, which row 19 ran, and wk 0.2.0: `git diff v0.1.11 v0.2.0` touches no line of `internal/wk/pool.go` or `internal/wk/new.go`. So the code that slowed in row 19 is the code that did not slow here, and the cause of row 19's numbers lies outside wk. Its own CSV points that way. In row 19's fifth pool run, `df` lost 255.2 MiB during the `tsc`, against -1.5 to 5.8 MiB in the four pool runs before it (`data/A.csv`), so another process was writing to the disk during that gate; the template build of the same round also wrote about 75 MiB more than its neighbours. The template arm of round 4 slowed to 46.61 s as well, close to the pool's 47.45 and 47.00 s in rounds 3 and 4. The machine then ran a 9.6 GB game client and several Claude Code sessions. That is consistent with outside load, but row 19 recorded nothing that names the process, so it is not proven.

One small trend did show. The template arm's ready time rose from 1.47 to 1.52 s over the 12 rounds (rho 0.93). That is 50 ms, under the spread of row 19's ready times, and this row did not look for its cause.

## Scenario B: disk per extra workspace

![Scenario B chart](B-disk-per-workspace.svg)

By `df`, each plain worktree with its own `bun install` used a median of 635.2 MiB. A sparse `wk new` used 205.6 MiB and `wk new --full` used 636.2 MiB. Across 3 sets of 10, the spreads were under 26 MiB (`data/B.csv`). Drift in the minute before each set was at most 263.4 MiB, far below each set's own change, so no set ran again.

The whole saving is the sparse checkout. A full wk workspace costs the same as a plain worktree, because bun already shares the `node_modules` blocks with its cache, as `SLIM-SCOPE.md` predicted. The sparse rule leaves out the 447 MB of PNGs under `docs/incomplete/`. Any worktree could do that with `git sparse-checkout`; wk makes it the default. The config's `max_mb_per_workspace = 120` (114.4 MiB) is not met: a sparse workspace is 205.6 MiB, nearly all of it checked-out files.

## Scenario C: ten workspaces asked for at once

![Scenario C chart](C-burst-timeline.svg)

The baseline's last workspace was ready after a median of 15.23 s. For wk with an empty pool and `max_parallel = 2` it was 13.03 s, and with a pool of 4 it was 10.20 s. Every burst in every arm finished under the config's `burst_max_seconds = 60`, and none of the 200 creates failed (`data/C.csv`). Concurrent `git worktree add` calls on one repository did not collide.

The cap did not help. With `max_parallel = 10`, the last workspace was ready after 11.65 s, sooner than the 13.03 s with the default of 2, although each create took longer (a median of 11.22 s against 7.62 s) because they all ran at once. The README says that APFS runs concurrent clones one after another, so more at once only makes each finish late. On this machine at this size, the time to the last workspace shows the opposite. Whether to change the default is the owner's call; this row changes no default.

## Scenario D: six web builds at once

![Scenario D chart](D-memory-during-builds.svg)

Six plain `bun run build` runs started together finished in 57.0 to 61.1 s. Through `wk run --slot heavy` with today's 2 places, the same six took 119.6 to 122.5 s (`data/D.csv`). No build failed either way.

The plain runs never came near the stop rule. Free memory (free, inactive and speculative pages) fell by at most 21,319 MB and never went below 27,031 MB. The lowest `memory_pressure` free figure was 83 percent. Swap grew once, from 32 MB to 318 MB during the first plain run, and then stayed at 318 MB for every later run either way. The slotted runs dropped about half as far: at most 10,393 MB.

So on a 64 GiB machine at six builds, the slot cap doubled the wall time and protected nothing that was at risk. The README's claim that gates which start together "can exhaust a 16 GB machine" was not tested, because this machine has 64 GiB and the owner capped the test at six builds. A drop of 10,495 to 21,319 MB for six builds makes the claim plausible for 16 GiB, but that is an inference, not a measurement. The README shows this chart, by the owner's answer to question 13 on 2026-11-22.

## Scenario E: what gc removes

![Scenario E chart](E-gc-verdicts.svg)

Over 3 repetitions of 16 workspaces, `wk gc --apply` gave the expected verdict for all 48 (`data/E-verdicts.csv`). It removed the 12 merged workspaces and their branches. It also removed the 6 workspaces whose only change was an untracked file byte-equal to a file committed on `main`, and deleted that file with them, by the rule of rows 31 and 32. It kept the other 30: 12 with a tracked edit or a new untracked file, 12 with a commit `main` does not hold, and 6 with an untracked file whose bytes differ from `main`. After each `--apply`, every kept edit, untracked file and unmerged commit was still in place.

gc takes time. The dry run took a median of 5.78 s and `--apply` 34.85 s, for six removals and the judgment of every other worktree. That is fine for an hourly launchd job, and slow for a command a person waits on. The bench used `gc.quiet_minutes = 1`, not the live 60, so a fresh workspace could become removable within the run.

## Scenario F: do Stop-hook gates overlap

The copied Stop-hook log has 251 gates with a `ran=` folder, from 2026-11-11 to 2026-11-22 (UTC days). 19 pairs of gates from different folders ended within 60 s of each other, and 26 gates were in such a pair (`data/F.csv`). 18 of the 19 pairs were on 2026-11-12, the one day with 167 gates. Since 2026-11-19 every gate came from one folder, so no pair was possible.

The count is an upper bound, with a limit: the log stamps only each gate's end. Two gates whose ends are 60 s apart may not overlap, and two long gates can overlap with ends further apart. On this evidence overlap is rare and came in one burst, which closes option B of `gate-contract/SCOPE.md` as the row proposed: the Stop hook stays outside `wk run`.

## Findings for later rows

- The sparse workspace misses `max_mb_per_workspace = 120` (205.6 MiB). The threshold or the sparse rule needs a decision.
- In a burst of 10 on this machine, `new.max_parallel = 2` finished the last workspace later than 10 did (13.03 s against 11.65 s).
- The slot cap of 2 heavy places doubled the wall time of six builds on 64 GiB, while free memory stayed at or above 27,031 MB.
- No build-cache gain is possible while the config clones no part of `web/.next`. Row 34 measured the clone on 2026-12-07: 4.9 s off the first build with a cache built at the same commit, none with a cache 29 hours old.
- The pool arm's slowdown in scenario A did not repeat over 12 rounds (row 35). No row is needed.
- `wk gc --apply` took about 35 s for 16 workspaces.
- The README's "16 GB machine" sentence in "Cap heavy gates" was written for an older machine. This row corrects it and cites scenario D.

## What was not measured

- A cold bun cache, because no real worktree on this machine starts from one.
- A cold OS file cache, because dropping it needs `sudo purge`. Run 1 of each arm is marked, and the scenario A chart shows it as a ring.
- More than six builds, by the owner's answer to question 8, so memory exhaustion was not reached or tested.
- Heavy capacity 1, by the owner's answer to question 9.
- A cloned `web/.next/cache`, by the owner's answer to question 5. Row 34 measured it on 2026-12-07, in the section above.
- The true lengths of the Stop-hook gates, because the log has no start time (question 12).
- Any other machine.
