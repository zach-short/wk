# Benchmark method for row 19

Written 2026-11-21 for board row 19 (`passoff/19-measure-what-wk-saves-and-chart-it-for-the.md`). This file is step 2 of the row. No timed run has happened yet. The owner reads this file, answers the questions at the end, and says when the machine is quiet; only then do steps 3 onward run.

Every number in the later write-up will come from a CSV in `docs/bench/data/` that `docs/bench/run.sh` writes. The figures in this file are facts about the setup and one probe, not results.

## What changed since the row was written

The row was written on 2026-10-18. Several of its fixed facts are out of date. Each value below was checked on 2026-11-21 with the command in the last column.

| Fact | Row says | True on 2026-11-21 | How it was checked |
|---|---|---|---|
| Machine | Apple M4, 10 cores, 16 GiB | Apple M5 Pro, 15 cores (15 physical), 64 GiB (68,719,476,736 bytes) | `sysctl hw.memsize hw.ncpu hw.physicalcpu machdep.cpu.brand_string` |
| Volume | APFS, 460 GiB, about 52 GiB free | APFS, 926 GiB, 664 GiB free, swap 0 | `df -h /`; `diskutil info /`; `sysctl vm.swapusage` |
| Installed wk | `~/go/bin/wk` | `/opt/homebrew/opt/wk/bin/wk`, `wk 0.1.11` (Homebrew, linked 2026-11-21 19:17), built with go1.24.0 from `vcs.revision=e4ed9098b736e88163f77f894b99dde17822ad9f`, `vcs.modified=false`. `~/go/bin/wk` does not exist | `wk --version`; `go version -m /opt/homebrew/opt/wk/bin/wk`; `ls -l ~/go/bin/wk` |
| wk source | not stated | tag `v0.1.11` is `e4ed909`; `main` is `7c999d0`, which adds only the claim line of row 19 | `git rev-parse v0.1.11^{commit}`; `git diff --stat e4ed909 7c999d0` |
| Toolchain | not stated | git 2.56.0, bun 1.4.4, go1.26.11 (local), Python 3.15.2 | `--version` of each |
| Slot caps | heavy 1, check 2 | heavy 2, check 4, `order = "fifo"`, `max_wait_seconds = 0`, `min_free_mb = 0` | `~/.wk/machine.toml` |
| Clones into a workspace | `node_modules`, `native/node_modules`, `web/.next/cache`, `web/.next/types` | eight `clone_dirs` entries; only `node_modules` and `native/node_modules` exist after `bun install`, so six are skipped. No `web/.next` entry at all | `~/.wk/ezhomesteading.toml`; `ls -d` in the live template, `wk-245` and a pool slot (read only); the probe below |
| Copied files | four | six: `web/next-env.d.ts`, `native/expo-env.d.ts`, `.claude/settings.local.json`, `web/.env`, `backend/.env`, `native/.env` | `~/.wk/ezhomesteading.toml` |
| Post-clone | `bun install --frozen-lockfile` and `bunx next typegen` | `bun install --frozen-lockfile` only, skipped at the template's commit | `~/.wk/ezhomesteading.toml` |
| Sparse rule | images and JSON under `docs/incomplete/` | `sparse = true`, `sparse_exclude = ["docs/incomplete/**/*.png"]` | `~/.wk/ezhomesteading.toml` |
| Pool | 4 sparse | `pool.sparse_size = 4`, `pool.size = 0` | `wk config show` |
| `[new]` thresholds | written in `~/.wk/ezhomesteading.toml` | not in the file; the defaults apply: `max_parallel = 2`, `max_seconds_cold = 10.0`, `max_mb_per_workspace = 120`, `burst_size = 10`, `burst_max_seconds = 60.0` | `WK_HOME=<scratch> wk --repo <clone> config show` |
| Slots file | five heavy spellings | seven heavy (`next build`, `bun run build`, `bunx next build`, `bun run e2e`, `playwright test`, `bunx playwright test`, `go run ./cmd/lintgate`), nine check (`tsc`, `bunx tsc`, `eslint`, `bunx eslint`, `bun run lint`, `vitest`, `bunx vitest`, `bun run test`, `go test`); `trim_after = ["web/.next/cache"]` on the three build spellings | `~/.wk/ezhomesteading.slots.toml` |
| Tracked tree | 5,740 files | 6,931 files, 612 MB, of which 447 MB are PNGs under `docs/incomplete/` | `git ls-files` with `stat -f %z` summed |
| `.git` | 1.0 GB | 967 MB by `du`; 4 packs, 125,269 objects, 912.72 MiB packed; 3,278 loose objects, 17 MiB | `du -sh .git`; `git count-objects -vH` |
| Live worktrees | not stated | 39 entries, the template and 4 pool slots among them | `git worktree list` |
| Manual setup (baseline) | `bun install`, three copies, `bunx next typegen` | `docs/gates.md`, "Fresh worktree setup", names three files (`web/next-env.d.ts`, `native/expo-env.d.ts`, `web/.env`) and no `next typegen`. `CLAUDE.local.md`, "Fresh checkout", runs `bun install --frozen-lockfile` and copies five files (the three `.env` files and the two `.d.ts` files) from `/Users/zachshort/Projects/ezhomesteading`, a path that no longer exists | `grep` in both files |
| Portfolio frames | 780 by 1688 PNGs, `01.png` to `05.png` | the wk story uses `display: 'terminal'` frames with a text `body`; only `src/assets/projects/wk/01.png` (the cover) is on disk | `projects.ts` lines 215 to 275; `ls src/assets/projects/wk/` |

Context from the live logs, not benchmark data (`wk stats`, 2026-11-06 to 2026-11-21, read by the lead): 231 warm creates in ezhomesteading, median 2.94 s, 90th percentile 5.76 s, max 12.7 s. The checkout is the longest step, median 2.49 s. A sparse pool fill on 2026-11-21 took 1.5 s per checkout.

At 19:19 on 2026-11-21 the load averages were 5.59, 4.22 and 3.46, with 24 `claude` processes and 91 percent memory free. The machine was not quiet.

## The safe copy (step 1, done)

| Path | What it is |
|---|---|
| `<scratch>/bench/ezh-bench` | `git clone --no-hardlinks` of ezhomesteading at `80ce82149`, on `main`, with the `origin` remote removed so no push can reach the live checkout. The clone took 3.66 s and about 1.5 GiB of `df`. |
| `<scratch>/bench/ezh-bench/{web,backend,native}/.env`, `web/next-env.d.ts`, `native/expo-env.d.ts`, `.claude/settings.local.json` | copied with `cp` from the live checkout, never read or printed |
| `<scratch>/bench/wkhome/ezh-bench.toml` | `~/.wk/ezhomesteading.toml` byte for byte except the first comment line |
| `<scratch>/bench/wkhome/machine.toml` | the live caps, with `slots.dir` set to `<scratch>/bench/wkhome/slots` |
| `<scratch>/bench/wkhome/ezh-bench.slots.toml` | `~/.wk/ezhomesteading.slots.toml`, identical |

`<scratch>` is `/private/tmp/claude-503/-Users-zachshort-Developer-dan-short-ezhomesteading/1c53f89c-6cfb-4a6d-9e3b-fd3208354035/scratchpad`. `WK_HOME=<scratch>/bench/wkhome wk --repo <scratch>/bench/ezh-bench config show` printed the path with `(found)`, and `wk slots` under the same `WK_HOME` listed 4 free check places and 2 free heavy places in the scratch directory.

The copied `.claude/settings.local.json` holds the live hook entries. They run only when a Claude Code session opens inside the clone, and no benchmark step does that.

## The probe

One probe ran to settle how scenario A defines "the first gate". In the clone, at load averages near 7.9, a plain `git worktree add` (1.81 s), `bun install --frozen-lockfile` with the bun cache warm (2.26 s; it fetched 1 package) and the five copies made a worktree. `bunx tsc --noEmit` in `web` then exited 0 in 8.75 s with no `web/.next/types` directory, although `web/next-env.d.ts` imports `./.next/types/routes.d.ts`. `bunx next typegen` took 1.29 s, and a second `tsc` exited 0 in 10.74 s. Only `node_modules` and `native/node_modules` existed after the install. The probe worktree and its branch were removed from the clone with `git worktree remove --force` and `git branch -D`.

So `next typegen` is not needed for the first web gate today, and the baseline below leaves it out. These timings are one run on a loaded machine and are not data.

## Rules for every run

These hold in every scenario.

- Every timed command runs from `docs/bench/run.sh`, with `WK_HOME=<scratch>/bench/wkhome` exported and every wk call as `/opt/homebrew/opt/wk/bin/wk --repo <scratch>/bench/ezh-bench`. The script is started as `sh docs/bench/run.sh --scenario <X>`. Its gate commands are inside the script, so the live `PreToolUse` hook sees no gate spelling and wraps nothing; see the first owner question.
- Nothing reads or writes the live ezhomesteading checkout, `~/.wk`, the live pool, template, slots or launchd agent. No `wk gc schedule install` and no `wk hooks install` under the scratch `WK_HOME`.
- Times come from `/usr/bin/time -p` (real seconds) around each step, and a wall clock from `python3 -c 'import time; print(time.time())'` for bursts and timelines.
- Disk is `df -k /` free blocks, never `du`.
- At the start of each run the script records `sysctl -n vm.loadavg`, `memory_pressure` free percent, `wk --version`, the installed commit and the clone's `HEAD`. A run that starts with a 1-minute load average above 4 waits up to 5 minutes for it to fall, then runs anyway and is flagged in the CSV.
- Arms run interleaved (baseline, wk, baseline, wk), so a slow drift in the machine spreads over both arms.
- After a run, its workspaces are removed inside the clone with `git worktree remove --force` and `git branch -D`, the bench config is restored, and the script waits until no `wk pool fill` process of the scratch `WK_HOME` is running (`pgrep -f 'ezh-bench pool fill'`) and two `df -k` readings 10 s apart differ by less than 50 MB.
- Bench rows are numbered from 9001, so a bench branch cannot be mistaken for a board row.
- `brew upgrade wk` must not run during the benchmark. Homebrew relinked wk at 19:17 on 2026-11-21, so the script refuses to start a scenario when `wk --version` differs from the first run's.

What "cold" and "warm" mean here:

- The bun install cache is always warm, as it is on this machine every day. A cold bun cache is not measured, because no real worktree starts from one.
- The OS file cache cannot be dropped without `sudo purge`, which this row does not run. The first run of each arm is recorded and marked; the claim is made on runs 2 onward and run 1 is shown on the chart.
- For wk there are three temperatures. Cold template: the template is missing, so `wk new` builds it first. Warm template: the template is at the base commit and the pool is empty. Pool: a ready sparse slot is claimed.

## Scenario A, time to a workspace that passes its first gate

Question: how long from "I want a workspace" to a green first gate.

Arms:

1. Baseline, the documented manual setup (`docs/gates.md` plus `CLAUDE.local.md`), run in the clone:
   ```sh
   W="$B/.claude/worktrees/bench-$n"
   git -C "$B" worktree add -q -b bench/$n "$W" main
   (cd "$W" && bun install --frozen-lockfile)
   for f in web/.env backend/.env native/.env web/next-env.d.ts native/expo-env.d.ts; do cp "$B/$f" "$W/$f"; done
   ```
2. wk, warm template, empty pool (a bench config with `pool.sparse_size = 0`):
   ```sh
   W=$(wk --repo "$B" new $n)
   ```
3. wk, pool: the same command with `pool.sparse_size = 4` and the pool full (`wk pool status` shows 4 ready) before the run starts. The script then waits for the background fill to finish before the next run.
4. wk, cold template: the template is removed in the clone (`git worktree remove --force`), then `wk new $n` runs with `pool.sparse_size = 0`. This is a separate point, 3 runs.

Then, in each workspace, timed one after the other:

```sh
(cd "$W/web" && bunx tsc --noEmit)
(cd "$W/web" && bun run build)
```

Both gates run plain, not through `wk run`, in every arm, because the question is the setup time and not the slot.

Held constant: the clone's commit, the bun cache, the five copied files, the gate commands, plain gates. The baseline gets a full checkout because `git worktree add` gives one; wk gets the sparse checkout its config sets. Scenario B separates the two.

Runs: 5 per arm for arms 1 to 3, 3 for arm 4. Recorded per run: ready seconds, `tsc` seconds and exit, build seconds and exit.

The `.next` claim. The row expected the first build in a wk workspace to be faster because wk cloned `web/.next/cache`. The config no longer clones any part of `web/.next`, and the template has no build step, so the first build is cold in both arms. The method measures it anyway and the write-up will say that wk gives no build gain as configured on 2026-11-21. Whether to add a bench-only arm that shows what a cloned cache would buy is an owner question.

Estimated wall time: about 50 s per run (5 s setup, 10 s `tsc`, 35 s build), 18 runs, plus cleanup: about 20 minutes.

Thresholds reported: `max_seconds_cold = 10` against arm 4 and arm 2.

### Row 34: the cloned build cache (`--scenario A-cache`)

The owner said yes to question 5 on 2026-12-07, so `run.sh --scenario A-cache` adds two arms to arms 1 to 3 and writes `data/A-cache.csv` with the same columns as `A.csv`. Arms 1 to 3 run again in the same rounds, because a drift in the machine must spread over every arm. Each round runs the five arms in order, 5 rounds in all.

4. wk, cloned cache built at this commit (`wk_cache`). A second scratch `WK_HOME` holds the bench config with three changes: `"web/.next/cache"` appended to `clone_dirs`, a `[[template.build]]` step that runs `bun run build` in `web`, and `pool.sparse_size = 0`, so every workspace clones the template. Its template, `wk-template-cache`, is built at the clone's head.
5. wk, cloned cache built a day earlier (`wk_cache_stale`). The same config in a third `WK_HOME`, plus `follow_base = true`, as on the MacBook. Its template is built at the newest first-parent commit at least 24 hours older than the head whose `bun.lock` is the head's, then the first `wk new` moves it to the head with a light refresh, which keeps the old cache. This is what a live template holds between two `bun.lock` changes. The commit and its age are in the `flag` column.

The item file asked for an arm with the template's cache trimmed as `trim_after` leaves it. That arm would repeat arm 2. `trim_after` removes the whole `web/.next/cache` directory, and `wk run` refuses to trim in the template at all (`TrimAllowed` in `internal/slot/run.go:28`, `internal/wk/trim.go`), so a live template keeps its full cache after a slotted build, and a trimmed cache is no cache. Arm 5 measures the live case in its place.

The template's cache size is recorded by `du -sk` in rows whose `way` is `template`.

Disk cost: after the five rounds, one set of 10 workspaces for arm 4 and one for arm 2, by scenario B's `df` method: a 60 s drift reading, then the 10 creates (`disk_make10`), then one `bun run build` in each, one after the other (`disk_build10`), then `web/.next/cache` removed in each, as `trim_after` does after a slotted build (`disk_trim10`). Each reading waits until `df` changes by less than 50 MiB in 10 s.

Over `ssh`, start the script in a login shell, because a plain `ssh` command has no `/opt/homebrew/bin` on its `PATH` and the template's `bun install` fails at once:

```sh
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-34 BENCH_DATA=<out> sh docs/bench/run.sh --scenario A-cache --fresh"
```

### Row 35: does the pool arm slow over rounds (`--scenario A-pool`)

In row 19 the pool arm's first gates took longer in each of five runs. `run.sh --scenario A-pool` runs arms 2 and 3 again, interleaved, template first, for 12 rounds, and writes `data/A-pool.csv` with the columns of `A.csv` plus `slot_age_s`. Before each pool run the pool is filled to 4, as in scenario A. The template arm's `prepare_way` drains the pool, so every pool run claims a slot made in that round, as row 19's did. The slot age is the time from the slot's `made_at` (its marker in the clone's `.git/worktrees/<name>/wk-pool`, copied before the claim removes it) to the start of `wk new`. The `flag` column carries `fill_wait=<s>`, the time the script waited after the claim for the background refill to end before the gates started. A run whose log has no `claim pool slot` line is flagged `no_claim`.

The rule for "the pool arm slows" was fixed before the 12 rounds ran. Over the 12 rounds, the pool arm's first build must have a positive least-squares slope, a Spearman rho of round against seconds with a one-sided permutation p below 0.05, and the per-round difference, pool minus template, must meet the same test. The second part is there because a drift in the machine slows both arms; only a slowdown the template arm does not share points at the pool. The same test runs on the first `tsc`. `chart.py` computes all of it from the CSV (20000 shuffles, fixed seed) and writes it to `SUMMARY.md`.

If the rule holds, step 3 of the item file runs: one change at a time, 6 rounds each, each run marked `variant=<name>` in the `flag` column. If the rule does not hold, step 3 does not run.

```sh
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-35 BENCH_DATA=<out> sh docs/bench/run.sh --scenario A-pool --fresh"
```

## Scenario B, disk per workspace

Question: how much real disk one more workspace costs.

Arms: the baseline of A; `wk new` (sparse, the config's default); `wk new --full`. The `--full` arm is new: it separates the saving of the sparse checkout from the saving of the clones, because the baseline is a full checkout and the sparse rule alone leaves out 447 MB.

Per set: two `df -k /` readings 60 s apart (the drift), then 10 workspaces made one after another (not at once), then one `df -k /` reading after the last is ready and 10 s of quiet. MB per workspace is the free-block change divided by 10. A set whose drift over 60 s is larger than its own change is run again, up to two more times, and each attempt is kept in the CSV with a flag.

Commands: as in A, with the pool empty for both wk arms, so every wk workspace comes from the template. No gate runs in B, so `web/.next` does not exist.

Held constant: the commit, the bun cache, the pool empty, no gates.

Runs: 3 sets per arm. Reported: MB per workspace with its spread, against `max_mb_per_workspace = 120`.

What the data should show if the earlier probes hold: bun installs with `clonefile` from `~/.bun/install/cache`, so the baseline's `node_modules` shares most blocks too (`SLIM-SCOPE.md`). The difference should come mostly from the checkout: about 612 MB written by a full checkout against about 165 MB by the sparse one. The row's other disk claim, the cloned `web/.next/cache`, does not apply to today's config.

Estimated wall time: about 3 minutes per set (1 minute of drift, 1 minute to make, 1 minute to clean up), 9 sets: about 30 minutes.

## Scenario C, a burst of 10

Question: how long until the last of 10 workspaces started together is ready.

Arms:

1. Baseline: 10 background jobs, each the baseline of A, started in the same second.
2. wk, empty pool, `new.max_parallel = 2` (today's default): 10 background `wk new` calls started in the same second.
3. wk, pool full (4 ready sparse slots), `max_parallel = 2`: 10 background `wk new` calls. Four should claim slots and six come from the template, while the background fill competes with them. That competition is part of what a real burst does, so it is measured, not removed.
4. wk, empty pool, `new.max_parallel = 10` (a bench config value only). This shows the effect of the cap that the row asks about. Whether to run it is an owner question.

Each job writes its own start and end epoch to the CSV. Reported: wall time to the last ready, each job's own time, failures (exit status and the error line). Concurrent `git worktree add` calls on one repository can fail on a lock; any such failure is data.

Held constant: as in A; no gates.

Runs: 5 per arm. Threshold: `burst_max_seconds = 60` for `burst_size = 10`.

Estimated wall time: under 1 minute per burst plus about 1 minute of cleanup and pool refill, 20 bursts: about 40 minutes, or about 30 without arm 4.

## Scenario D, the slot cap

Question: does the slot cap protect this machine when several web builds start together, and what does it cost in wall time.

The row sized this test for 16 GiB, where 6 builds near 2 GiB each would press on memory. This machine has 64 GiB, so 6 builds will probably use under a quarter of it and show no memory pressure. The honest test runs at today's caps and reports what happens, even if the plain run is fine. It must not grow the count until the machine suffers, only to make a chart.

Proposal: 6 workspaces made by `wk new` (pool empty), each with `rm -rf web/.next` before each run so every build is cold. Then:

1. Plain: 6 background `(cd "$W/web" && bun run build)` started in the same second.
2. Slotted, the hook's own rewrite at today's capacity (`heavy = 2`):
   ```sh
   (cd "$W/web" && wk run --slot heavy --trim web/.next/cache -- bun run build)
   ```
3. Optional, an owner question: 10 builds each way, the most I propose on this machine. At about 2 GiB per build that is about 20 GiB, which leaves more than 30 GiB free with the usual load.

A sampler runs every second for the whole run: `vm_stat` (free, inactive and speculative pages times the page size), `sysctl vm.swapusage`, `memory_pressure` free percent, and the 1-minute load average. Recorded per build: start, end, exit status. Recorded per run: wall time, peak memory used, lowest free, peak swap, failed builds.

Stop rule: the script kills every build of a run (by process group) when swap passes 4 GiB or the free percent from `memory_pressure` falls under 15, and writes `stopped` in the CSV. With 64 GiB I do not expect either to happen at 6 or 10.

Held constant: the same 6 workspaces for both arms, a cold `web/.next` for every build, `NEXT_TELEMETRY_DISABLED=1`, plain `bun run build` with no other flags.

Runs: 3 per arm (each is over a minute). Expected: the plain run uses all 15 cores and the slotted one runs in three waves of 2, so the slotted wall time may well be longer. If so, the write-up says that on this machine the cap costs time and buys nothing measurable at 6 builds.

Estimated wall time: setup 1 minute; about 2 minutes per run, 6 runs: about 15 minutes. With the 10-build arm: about 30 minutes.

### Row 36: new.max_parallel and the heavy capacity on both Macs (`--scenario C-parallel`, `--scenario D-capacity`)

Written on 2026-12-08, before the first timed run of row 36. Row 19 ran scenario C at `new.max_parallel` 2 and 10 only, for bursts of 10, and scenario D at one heavy capacity, on the mini only. The owner answered the three questions of `passoff/36-retune-new-max-parallel-and-the-heavy-slot-cap.md` on 2026-12-08: builds may run on the MacBook at capacity 1 and 2, the mini may compare several capacities, and the row reports values without changing any code default or config.

The live caps, read (and never written) on 2026-12-08. The mini's `~/.wk/machine.toml` has heavy 6, check 8 and `min_free_mb = 8192`; the heavy cap was raised from 2 on 2026-12-06 from row 19. The MacBook's has heavy 1, check 2, db 1 and `min_free_mb = 0`. `setup` copies the live file into the scratch `WK_HOME`, and `set_heavy` then changes only the heavy capacity in that copy, so `min_free_mb` stays as each Mac has it. On the mini that means a slotted build waits for its place while free memory, as wk reads it, is under 8192 MB.

Scenario C-parallel. `wk new` with the pool empty, so every workspace comes from the template, as in arm 2 of scenario C. The values of `new.max_parallel` are set in the scratch config only. Each round runs every burst size, and within a burst size every value, in an order turned one place each round, so no value always runs first after a cleanup. Each burst writes one `job<k>` row per workspace and one `wall` row, the time from the burst start to the last workspace ready, with the columns `machine`, `burst` and `max_parallel` added to the scenario C columns. Round 1 is marked `first_run`.

- Mini: values 2, 4, 6 and 10, bursts of 4 and of 10, 10 rounds: 80 bursts, about 50 minutes.
- MacBook: values 2 and 4, bursts of 4, 5 rounds: 10 bursts (`C_MP="2 4" C_BURSTS=4 C_RUNS=5`).

Scenario D-capacity. As scenario D: the same workspaces for every arm, `web/.next` removed before each run, every build started in the same second, `NEXT_TELEMETRY_DISABLED=1`. The plain arm runs `bun run build`; each slotted arm runs the hook's rewrite, `wk run --slot heavy --trim web/.next/cache -- bun run build`, at one heavy capacity. The arms run in an order turned one place each round. A sampler writes `data/D-capacity-samples.csv` once a second: free MB (free, inactive and speculative pages from `vm_stat`), swap used, the `memory_pressure` free percent and the 1-minute load. `data/D-capacity.csv` adds the columns `machine`, `builds` and `heavy_capacity`.

- Mini: 6 builds; plain and heavy capacity 1, 2, 3, 4 and 6; 3 rounds: 18 runs, about 40 minutes.
- MacBook: 2 builds; plain and heavy capacity 1 and 2; 2 rounds: 6 runs (`D_BUILDS=2 D_CAPS="1 2" D_RUNS=2`).

The stop rule kills every build of the run by process group and writes `stopped=<reason>` in the `flag` column. On the mini it is row 19's: swap used over 4 GiB or the `memory_pressure` free percent under 15. On the MacBook it is swap grown by more than 2 GiB from the run's start, or the free percent under 15 (`D_SWAP_MAX_MB=1048576 D_SWAP_GROW_MB=2048`). An arm that was stopped does not run again: each later round of it writes one row marked `skipped_after_stop`. A stopped arm is a result. No run on either Mac starts more than six builds; `run.sh` refuses `D_BUILDS` over 6.

Load and order. A run starts when the 1-minute load is 4 or under; `start_run` waits up to 5 minutes, then runs and marks the row `load_high`. Every row records the load at its start. The mini runs first. The MacBook runs last, after the mini's data is committed on the branch, against a fresh `git clone --no-hardlinks` of its ezhomesteading checkout under a scratch `BENCH_DIR`. Before each MacBook invocation `memory_pressure`, `sysctl vm.swapusage` and `df -h /` are read, and it does not start with under 25 GB of free disk or a load over 4. The scratch clone and every workspace are removed when the MacBook runs end.

The rule for reading C-parallel, fixed before the run. For each machine and burst size, a value is faster than 2 when its wall is lower than the wall at 2 of the same round in enough rounds for a one-sided sign test p under 0.05: 9 of 10 on the mini, 5 of 5 on the MacBook. Slower than 2 is the same test the other way. If no value is faster than 2 at either burst size on the mini, the recommended `max_parallel` stays 2. Otherwise the recommendation is the value with the lowest median wall at the burst of 10 among the values that are faster than 2 there and slower than 2 at the burst of 4 on neither Mac; medians within 2 percent of each other count as a tie, and a tie goes to the smaller value. If 4 is slower than 2 at the burst of 4 on the MacBook, the two Macs get separate values.

The rule for reading D-capacity, fixed before the run. A capacity, or the plain arm, is safe on a machine when no run of it was stopped, its lowest `memory_pressure` free percent was 25 or more, and its largest swap growth was under 1 GiB. The recommended heavy capacity is the smallest safe capacity whose median wall is within 10 percent of the lowest median wall among the safe arms, the plain arm included. On the MacBook two builds show only whether capacity 2 is safe for two builds; they say nothing about three or more, and the write-up says so.

What ran, 2026-12-09 and 2026-12-10. The mini part ran as written, except that `D_CAPS="2 3 4 6"`, the capacities that step 3 of the item file names, so heavy capacity 1 did not run. The MacBook part did not run: ezhomesteading was moved off the MacBook. `ANALYSIS.md` gives the result.

What ran, row 43, 2026-12-10. Scenario D-capacity did not run. The preflight added to `run.sh` (swap used over 1024 MB, `memory_pressure` free percent under 50, or one process over 8192 MB resident, each limit set by `D_PRE_SWAP_MAX_MB`, `D_PRE_FREE_MIN_PCT` and `D_PRE_PROC_MAX_MB`) refused on the mini. `ANALYSIS.md` gives the three numbers.

The check capacity is not measured by this row: no scenario runs `tsc` or the other check spellings at once. The write-up gives the check value each Mac has today and marks it unmeasured.

```sh
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-36 BENCH_DATA=<out> sh docs/bench/run.sh --scenario C-parallel --fresh"
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-36 BENCH_DATA=<out> sh docs/bench/run.sh --scenario D-capacity"
```

## Scenario E, cleanup

Question: does `wk gc --apply` remove only what is finished.

Setup, in the clone, under the scratch `WK_HOME` only, all workspaces from `wk new` with the pool empty:

| Group | Count | What is done to it | Expected verdict |
|---|---|---|---|
| Merged | 4 | one commit of a new file, then `git -C "$B" merge --no-edit wk/<n>` on `main` | removable; branch deleted |
| Dirty, tracked | 2 | an edit to a tracked file, not committed | kept |
| Dirty, untracked | 2 | a new untracked file at a path `main` does not have | kept |
| Clean, unmerged | 4 | one commit that `main` does not hold | kept |
| Held | 2 | after the workspace is made, a file is committed on `main`; the same bytes are written to the same path in the workspace as an untracked file | removable; the held file is deleted with it (rows 31 and 32) |
| Held, differing | 2 | as "Held", with different bytes in the workspace | kept |

The two held groups are new. They test the rule that wk 0.1.11 added on 2026-11-21: an untracked file byte-equal to the base's blob no longer keeps a worktree. The row's 12 workspaces become 16.

The quiet window. gc keeps any worktree changed in the last `gc.quiet_minutes`, 60 in the live config. I propose `gc.quiet_minutes = 1` in the bench config for this scenario and a wait of 90 s after the last write. The other choice is to keep 60 and wait 61 minutes per run. This is an owner question.

Then:

```sh
/usr/bin/time -p wk --repo "$B" gc
/usr/bin/time -p wk --repo "$B" gc --json
/usr/bin/time -p wk --repo "$B" gc --apply
wk --repo "$B" gc
```

Recorded: each worktree's verdict and reasons from `--json`, the expected verdict, a match or a mismatch, which directories and branches are gone after `--apply`, and the time of each call. After `--apply` the script checks that every dirty file and every unmerged commit still exists. Any wrong verdict is a finding for `ANALYSIS.md`, and no code changes in this row.

Runs: 3 repetitions of the whole setup.

Estimated wall time: about 1 minute of setup, 90 s of quiet, under 30 s of gc, 1 minute of cleanup: about 4 minutes each, 12 minutes in all.

## Scenario F, how often Stop gates overlap

Question: do two or more Stop-hook gates, which run outside `wk run`, run at the same time on this machine.

This only reads. The script copies `~/.config/personal-config/completion-gate.log` (657 lines on 2026-11-21) and `~/.wk/slots/runs.log` (1,364 lines) into `<scratch>/bench/logs/` and reads the copies. The gate log has one line per stop, stamped at the end, with `ran=<folder>` since 2026-10-18, and no start time or length.

Proposed count: pairs of stops from different folders whose end stamps are within 60 s of each other, per day, as an upper bound on overlap. The limit is stated with the number: a gate that ran 5 minutes and one that ran 10 s can end 60 s apart without overlapping, and two long gates can overlap with ends more than 60 s apart. If the count is low, the write-up says so and option B of `gate-contract/SCOPE.md` closes.

Runs: 1. Estimated wall time: under a minute. It does not need a quiet machine.

## Scenario G, the gate cache (row 47)

Written on 2026-12-10 for board row 47 (`passoff/47-benchmark-the-gate-cache-with-charts-that-show.md`), before any timed run of it. The reading rule and the chart design below are fixed now and do not change after the data is seen. The owner runs every timed measurement himself, on a quiet machine. This row built the scenarios, the charts and this design, and proved them with a smoke run whose data is not committed.

What the cache is, in brief (README, "Skip a gate that already passed"). `wk run` hashes the tree that `git add --all` would commit, the absolute directory, the exact argv, `PATH` and each `cache.env` variable. A pass on that key is stored for `cache.ttl_hours`. A later run with the same key starts nothing, takes no place in a slot, and writes a `runs.log` line with `cached=1`. A failure is never stored. So a hit needs the same workspace directory: one agent's pass never serves another agent. A tree that goes back to an earlier state has the earlier key, so an edit and its revert is a hit. A miss pays for the tree hash.

The bench config. Scenarios G and G-queue use their own scratch `WK_HOME`, `wkhome-g` under `BENCH_DIR`, with its own `gate-cache`, `runs.log` and template `wk-template-g`. Its config is the bench copy of the live ezhomesteading config with three changes: no `[[template.build]]`, no `web/.next/cache` in `clone_dirs`, and an empty pool. So no step starts a web build, which keeps the MacBook (16 GB) out of the build path, and every workspace comes from the template. Its slots file is the live one unchanged, so the cached spellings are the live ones (every check spelling since 2026-12-07). Its `machine.toml` is the live one with the slots directory moved, and with the check capacity set to `G_CHECK_CAP` when that is given.

The gates. `G_GATES` lists the gates of one step as `dir|command` pairs separated by `;`. The default is `web|bunx tsc --noEmit;web|bun run lint`, the two check spellings that ran most in the mini's `runs.log` (1,163 and 1,372 lines from 2026-11-11), and the two that the README's gate line runs in `web`. Each gate runs as the hook would rewrite it: `wk run --slot check -- <command>` in `<workspace>/<dir>`. `web/tsconfig.tsbuildinfo` is ignored by git, so the incremental type check changes no tree that the key reads.

### G, one agent's session (`--scenario G`)

Each arm of each round makes a new workspace with `wk new`, so each first step is a true first run in its directory. Then four steps, each running every gate of `G_GATES` one after another:

1. `cold`: the first run in the workspace.
2. `repeat`: the same gates again, with no change.
3. `edit`: append the line `// wk bench edit` to `G_EDIT` (default `web/app/layout.tsx`, a tracked file both gates read), then run.
4. `revert`: `git checkout -- G_EDIT`, then run. The tree is the tree of steps 1 and 2 again.

Two arms: `cache_on`, and `cache_off` with `WK_RUN_NO_CACHE=1`, which skips the lookup, the hash and the store. They run interleaved in one round, and the arm that goes first is turned each round. 8 rounds (`G_RUNS`). Each gate run writes one row to `data/G.csv`: the scenario columns, then `machine`, `agents` (1), `agent` (1), `gate`, `start_offset_s` (empty), `cached` (from the `runs.log` line), `log_wait_s`, `log_run_s` (the wait and run time that line gives) and `check_capacity`. The expected shape: with the cache, steps 2 and 4 are hits and steps 1 and 3 cost a little more than the plain run.

### G-queue, several agents at once (`--scenario G-queue`)

N workspaces are made first, outside the clock. Then N agents start the session of scenario G at the same moment, each in its own workspace, through the check slot of the scratch `machine.toml`. N is 4 and 8 (`G_QUEUE_N`), 3 rounds each (`G_QUEUE_RUNS`), the two arms interleaved and turned as in G. Each gate run writes one row to `data/G-queue.csv` with its agent and its start from the common start, and each burst writes one `wall` row: from the common start to the last gate done. The reason for the scenario: a hit takes no place, so the cache should also cut the wait of the agents that miss.

The check capacity is the live one unless `G_CHECK_CAP` is set. On 2026-12-10 the mini has check 8 and the MacBook check 2. With 8 places, 4 or 8 agents never wait, so on the mini G-queue shows only what the hits do to the CPU that the misses share. A wait appears only where N is over the capacity, as on the MacBook. The run records the capacity in every row, and the chart prints it in its title.

### G-real, what real use repeats (`--scenario G-real`)

The real `runs.log` (`G_REAL_LOG`, default `~/.wk/slots/runs.log`) is copied under `BENCH_DIR` and only the copy is read. Nothing is written under `~/.wk`. For each day from 2026-11-11 (`G_REAL_FROM`) to the day of the read, by the date of each line's own timestamp:

- Runs: lines whose directory is in the repository (`G_REAL_REPO`, default `ezhomesteading`, matched as a folder name in the path) and whose command matches a spelling with `cache = true` in the slots file under `BENCH_CFG_DIR`, by the longest matching spelling and its class, as `wk run` matches it. A line with `cached=1` ran nothing; it is counted apart, as a hit.
- Repeats: among those runs, a pass that was issued (its timestamp minus its run and wait) within 10 minutes of the end of the previous run of the same command in the same directory, where that previous run was a pass, and not while it still ran. This is the repeat rule of `wk stats`, with both runs required to pass.
- For the comparison with the README baseline, the same repeat count over every line of every repository and spelling, in the columns `all_runs`, `all_repeat_runs`, `all_repeat_s`.

`data/G-real.csv` is written anew on each run, one row per day, days with no runs included as zero.

### The reading rule

Fixed before the first timed run.

- Rounds. Round 1 of each scenario is marked `first_run`. The claims use rounds 2 onward when there are two or more rounds, and all rounds otherwise. Every row stays in the CSV.
- A step's time is the sum of the wall times of its gates in one round. The value per step and arm is the median of that over the rounds. The session time drawn and put in the title is the sum of the four step medians.
- The saving of G is the session time without the cache minus with it, paired by round, as a median with its lowest and highest. The cache arm is faster when that is above 0 in enough rounds for a one-sided sign test p under 0.05: all 7 of rounds 2 to 8 (6 of 7 gives p 0.0625). The reverse test reports a loss with the same weight. A median saving with a sign test that does not pass is reported as not shown.
- The cost of a miss. `runs.log` gives the run time to 0.1 s, so this cost is read to about 0.1 s, and the median over rounds is what makes it usable. wk's own time in a gate run is its wall minus the run and wait that `runs.log` gives: process start, the slot, and with the cache the tree hash and the store. The cost of a miss for steps 1 and 3 is the median over rounds of wk's own time with the cache minus without it, both summed over the step's gates. It is drawn and reported as its own value. If the cost of the misses in a session is more than the time the hits save, that is the first finding of the write-up, and it is not softened.
- Hits are checked, not assumed. The write-up gives the hits of steps 2 and 4 against their runs, and any hit in steps 1 and 3. A miss where a hit was expected is reported with its cause.
- G-queue. Per N and arm: the median wall, and the median over rounds of the summed wait of every run and of the runs that missed. The cache cuts the wait of the misses when that last value is lower with the cache.
- G-real is an upper limit, never a saving. A repeat on a changed tree is a miss, and the log does not hold the tree. The write-up compares it with the README baseline of 2026-12-06 (963 of 4,793 runs passed again after a pass of the same command in the same directory within 10 minutes, 1.95 h of run time, every repository and spelling, 2026-11-11 to 2026-12-06): first it gives the same count from its copy of the log, to show that the two counts agree, then the share that falls on the cached check spellings of ezhomesteading. The real hits since 2026-12-07 are given as a count, with the words "too few to read" while they are under 30.
- Where the cache does not help is a section of the write-up with the same weight as the gain: a first run, a changed tree, a failing gate, a heavy build (not cached), a gate that reads ignored files (not in the key), another agent's workspace, and any measured case where the cost of a miss is larger than the saving.

### The chart design

Fixed before the first timed run. Each chart must carry its meaning without the text around it. `chart.py` draws all three with the `Svg` helper and the palette it already has, at 900 px wide, which is the width the README shows them at.

- Common rules. The title is the finding with its number, from the template below. Bars and lines that are compared share one axis. Each time axis starts at 0 and says so. Each value is printed on its mark, with its unit; a segment too narrow for its value gets the value under it on a leader line. The four steps have one color each in every chart: 1 blue, 2 green, 3 purple, 4 amber; the cost of a miss is red.
- `G-session.svg`. Title template: "One agent's gates, four steps: <x> s without the cache, <y> s with it". One horizontal stacked bar per arm on one axis in seconds, the arm without the cache on top. One segment per step, in step order. In the cache arm, steps 1 and 3 are each split into the gate and a thin red segment for the cost of a miss, so the cost is visible and not hidden in a step. Steps 2 and 4 of the cache arm are as wide as they measured, a sliver for a hit, so the missing width is the picture. The total is printed at the end of each bar, and the difference between the bars, in green when the cache arm is shorter and in red when it is longer.
- `G-queue.svg`. Title template: "<N> agents through <c> check places: all gates done at <x> s without the cache, <y> s with it", for the largest N. One panel per N. In each panel, one row per agent, time from the common start left to right, the arm without the cache above the arm with it. A gate run is a solid bar in its step color, its run time printed on it when it fits. A wait for a place is a dashed outline before it. A hit is a black diamond. Each row ends with the agent's done time, and each arm with its wall and its summed wait. One axis for every panel. The round drawn is fixed by rule: the round whose wall without the cache is the median of that arm, and the same round with the cache.
- `G-real.svg`. Title template: "<r> h of <t> h of check gates repeated a pass in the same folder within 10 minutes", with the second line "An upper limit on what the cache could skip, not a saving", both on the chart itself. One bar per day on one axis in minutes from 0: the gate run time that day in blue, and the part that repeated a pass in orange, drawn inside the same bar from the same baseline. The total is printed over each bar, and the repeated minutes in a row under the dates, in orange. A dashed line marks 2026-12-07, when the cache was turned on, with the count of real hits since and the words "too few to read". The repeated part is never drawn as a saving or scaled apart from the total.
- `SUMMARY.md` gets one section per scenario with every number, and a block of README text whose numbers `chart.py` fills from the CSVs.

### Commands

The owner runs these when the machine is quiet. Each one appends to the CSVs under `BENCH_DATA`. On the mini, against a fresh clone of the live checkout:

```sh
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G --fresh"
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G-queue"
zsh -lc "BENCH_DIR=/private/tmp/wk-bench-47 sh docs/bench/run.sh --scenario G-real"
```

On the MacBook, from the scratch source and the archived config, into its own data folder, so no CSV holds two machines (`chart.py` draws the first machine of a CSV only, and says so in `SUMMARY.md`):

```sh
zsh -lc "SRC=/private/tmp/wk-bench-src/ezhomesteading BENCH_CFG_DIR=$HOME/.wk/archive/2026-12-08 BENCH_DIR=/private/tmp/wk-bench-47 BENCH_DATA=docs/bench/data/macbook sh docs/bench/run.sh --scenario G --fresh"
zsh -lc "SRC=/private/tmp/wk-bench-src/ezhomesteading BENCH_CFG_DIR=$HOME/.wk/archive/2026-12-08 BENCH_DIR=/private/tmp/wk-bench-47 BENCH_DATA=docs/bench/data/macbook sh docs/bench/run.sh --scenario G-queue"
```

Then `python3 docs/bench/chart.py` draws the mini's charts and `SUMMARY.md`, and `BENCH_DATA=docs/bench/data/macbook BENCH_OUT=docs/bench/macbook python3 docs/bench/chart.py` draws the MacBook's into `docs/bench/macbook/` (make the folder first).

## Data and reproduction

Every run appends rows to `docs/bench/data/<scenario>.csv` with these columns: `scenario`, `way`, `run`, `step`, `seconds`, `df_free_kb_before`, `df_free_kb_after`, `exit`, `started_at` (ISO 8601 with the offset), `load1`, `load5`, `mem_free_pct`, `wk_version`, `wk_commit`, `ezh_commit`, `flag`. Scenario D's sampler writes `docs/bench/data/D-samples.csv` (`way`, `run`, `t`, `free_mb`, `swap_mb`, `mem_free_pct`, `load1`). Scenario E writes `docs/bench/data/E-verdicts.csv`.

`sh docs/bench/run.sh --scenario <X>` makes a fresh clone and `WK_HOME` under a scratch directory given by `BENCH_DIR`, runs that scenario, and appends to the CSVs. `python3 docs/bench/chart.py` (standard library only) draws every SVG from the CSVs. No number is typed by hand.

Total estimated wall time on a quiet machine: A 20, B 30, C 30 to 40, D 15 to 30, E 12, F 1: about 1 h 50 min to 2 h 15 min, not counting waits for the load to fall.

## What can make the test unfair

- The machine is shared. At 19:19 on 2026-11-21 the load averages were 5.59, 4.22 and 3.46 with 24 `claude` processes. Other agents' builds would add noise to A, C and D far larger than wk's effect, so steps 3 to 7 need the owner to say the machine is quiet.
- The live `PreToolUse` hook rewrites any gate spelling in a `Bash` command of a session in ezhomesteading, against the live slots. A gate typed on the command line would take a live place, write to the live `runs.log`, and make the "plain" arms slotted. Starting `run.sh` as a script keeps the gates out of the hook's sight. That is the only way to get a plain arm, and it is what the owner question below asks about.
- A claim from the pool starts a background `wk pool fill`, which inherits `WK_HOME`. The script waits for it to end before the next run, except inside a burst in C, where it is part of the measured behavior.
- The baseline is a full checkout and wk is sparse. A compares the two as each is used; B adds `wk new --full` so the sparse effect can be read on its own.
- The OS file cache is warm after run 1. Run 1 is marked and shown.
- `df` sees every writer on the volume. The drift readings in B bound that, and a set with large drift runs again.

## Questions for the owner

1. Is the method fair? Approve as written / change a named scenario / cut a scenario.
2. May `run.sh` run the gate commands inside a script, where the live hook cannot see them? This is needed for a plain baseline and to keep runs out of the live slots log. Yes / no (then no plain arm can be measured from this session).
3. When is the machine quiet for steps 3 to 7? Name a window / "now". Either way each run records its load average, and a run that starts above load 4 waits up to 5 minutes.
4. Scenario A baseline: which manual setup? `CLAUDE.local.md`'s five copies and `bun install`, no `next typegen` (proposed, the probe shows `tsc` green without it) / the same plus `bunx next typegen` (about 1.3 s more) / `docs/gates.md`'s three copies only.
5. Scenario A, the build cache: measure wk only as configured, or also a bench-only arm? As configured only (proposed; the write-up says there is no build gain today) / add an arm with `web/.next/cache` in `clone_dirs` and a `template.build` step, to show what the clone would buy.
6. Scenario B: add the `wk new --full` arm? Yes (proposed) / no.
7. Scenario C: run the `max_parallel = 10` arm? Yes (proposed, the row asks for the cap's effect) / no.
8. Scenario D: how many builds? 6 only (proposed) / 6 and 10 / do not run the slot test on this machine. The stop rule is swap over 4 GiB or memory free under 15 percent, and I will not go past 10.
9. Scenario D: which heavy capacity? Today's 2 (proposed) / the row's 1 / both (adds about 6 minutes).
10. Scenario E: the quiet window. `gc.quiet_minutes = 1` in the bench config and a 90 s wait (proposed) / the live 60 and a 61-minute wait per repetition.
11. Scenario E: add the held-file groups from rows 31 and 32? Yes (proposed) / no, the row's 12 only.
12. Scenario F: is the 60 s end-time count enough? Yes / no, first make the Stop hook log its own length (a separate personal-config row, never made here).
13. The README section: show the slot test if the plain run never pressed on memory? Show it with the plain finding / leave it out / decide after the data.
14. The portfolio draft. The wk story now uses terminal frames with text bodies, not PNGs. Draft up to two terminal frames from real bench output (proposed) / draft PNG frames from the SVGs as the row says / no portfolio draft. The wording stays the owner's either way.
15. The time budget. All scenarios, about 2 hours (proposed) / A, B, E and F only, about 1 hour.
