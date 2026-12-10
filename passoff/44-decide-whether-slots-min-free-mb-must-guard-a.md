# 44. Decide whether slots.min_free_mb must guard a build's peak

*Opened 2026-12-10 from the row 36 measurement. With a large process resident on the Mac mini, six builds through wk at heavy capacity 3 took free memory to 5,013 MB, under the mini's `min_free_mb = 8192`. The owner asked for this row on 2026-12-10.*

**Model: Opus 5.5. Lane S. Waits on the owner's answer to the question in "Ask before building", after steps 1 to 3. Work in your own worktree of `~/Developer/zach-short/wk` (`cd "$(wk new 44)"` from the main checkout). Files it owns: `internal/slot/queue.go`, `internal/slot/queue_test.go`, `internal/slot/run.go`, `internal/slot/run_test.go`, `internal/slot/machine.go`, `internal/slot/machine_test.go`, `README.md`.**

The tier is Default: the row has to choose between designs, and a wrong choice passes every gate and shows only when a machine runs short of memory.

## Orientation

You pick up one finding about the slot queue, with no design chosen. Read in this order: `CLAUDE.md`, `docs/conventions-go.md`, `internal/slot/doc.go`, then `admits` and `hold` in `internal/slot/queue.go`, then the wait messages in `internal/slot/run.go`, then the paragraph "One fact does come out of these runs" in `docs/bench/ANALYSIS.md`.

The session rules, in full:

- Steps 1 to 3 change no code. Stop after step 3 and report. Build step 5 only after the owner answers.
- Put `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`.
- `wk run` must still run the command when the slot machinery fails. A memory read that fails admits the build with one warning; keep that.
- A new key in `machine.toml` needs care: an installed binary that does not know a key refuses the whole file. Say in the report how an older binary reads the file after the change.
- Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain`. No test touches a real `~/.wk`.
- Do not edit `~/.wk/*.toml`, `PASSOFF.md` or `HANDOFF.md`. Do not start another session. Commit and push branch `wk/44`. Do not merge it. Add no `Co-Authored-By:` trailer and no "Generated with" line.
- Written text has no em dashes, no contractions and no emojis. Each date is absolute.

## Why this exists

`slots.min_free_mb` reads as a promise: wk does not let builds take the machine under this much free memory. What it does is narrower. It delays the start of a build while free memory is under the floor. Builds that already hold a place keep growing, and several builds admitted in the same second all pass the check before any of them has taken memory. An owner who sets the floor to protect other work on the machine gets less than the name says.

## What is fixed

Read these before changing anything; do not relitigate them.

- `admits` in `internal/slot/queue.go` is the only place that reads the floor. It runs when a waiter asks for a place: it refuses when `memFree()` is under `minFreeMB`, and admits when the read fails.
- Nothing reads memory after a build holds its place, and wk never stops or pauses a running build.
- The measurement (`docs/bench/data/D-capacity.csv`, `D-capacity-samples.csv`, 2026-12-10): six cold web builds, heavy capacity 3, floor 8192 MB, about 34 GB held by another process. Lowest free memory 5,013 MB. At heavy 2 the lowest was 8,280 MB. One web build's peak is several GB.
- On a quiet mini (row 19) six plain builds never went under 27,031 MB free, so the floor matters only when the machine is already loaded.
- `gates.min_free_mb` in the repository config is a different key with its own code (`gate.WaitForMemory`). It is not part of this row.
- wk does not kill a build. That is a design rule of the slot layer, not an open question.

## Do these, in order

1. **Confirm the mechanism with a test, not a build.** In `internal/slot` tests, with a fake `memFree`, show that N waiters admitted in one pass all start when free memory is just over the floor. Reason: the row must rest on a reproduced fact, not on one benchmark under an unplanned load.
2. **Read what the README and the usage text promise** about `min_free_mb`, and quote the lines.
3. **Write three options in this file, each with its cost**, then stop and report:
   - **Document only.** Say in the README that the floor delays a start and does not bound a peak. No code.
   - **Stagger.** After one admit, the next admit of the same class waits a short settle time when free memory is within some margin of the floor, so the first build's growth is seen. Give the settle time and say what it costs on a quiet machine.
   - **Reserve.** A per-class estimate of one build's peak; an admit needs free memory minus the reserve of each young holder to stay over the floor. Say where the estimate comes from and what a wrong estimate does.
   Give a recommendation and the reason. Include the answer to the older-binary question for any new key.
4. **Wait for the owner's answer.**
5. **Build the chosen option**, with tests that fail before the change, and update the README in the same commit.
6. **Close out** in this file.

## Steps 1 to 3: what was found (2026-12-10)

### Step 1: the mechanism, reproduced

`TestQueueTheFloorGuardsAStartNotAPeak` in `internal/slot/queue_test.go` sets a heavy class of capacity 3, a floor of 8192 MB and a fake `memFree` that returns 8193. Three waiters each take a place, and `memFree` is read three times, once per pass. The test then drops the fake reading to 5192 MB. All three places stay held, and `memFree` is not read again. Only a fourth waiter, given a free place, sees the drop and waits with `memLow` at 5192 MB. So the floor is a check at the moment of admission, and nothing compares a running build with it.

The benchmark samples say how a web build grows. At heavy 2 on the loaded mini (`D-capacity-samples.csv`, run cap2), free memory went from 14,183 MB to 8,280 MB in 31 s, so one build took about 2,950 MB, and it reached its peak near the end of a build that lasts about 36 s. At heavy 3 it went from 13,074 MB to 5,013 MB in 39.5 s, about 2,700 MB for each build. The growth is slow and steady, not a jump at the start.

### Step 2: what the text promises

The README dial table, `README.md` line 218:

> | `slots.min_free_mb` | machine | 0, off | Above 0, a waiter also waits until free, inactive and speculative memory (`vm_stat`) reaches it |

The `machine.toml` example at line 185 shows `min_free_mb = 0` with no comment. The usage text of `wk run` (`cmd/wk/main.go` lines 142 to 148) says nothing about memory. The wait line on stderr is `waiting for a heavy place: <n> MB free, under slots.min_free_mb <floor>`.

So the written text is accurate: it says a waiter waits, and it does not say that running builds stay over the floor. The promise that is broken is the one the name makes. The README never says that the floor guards only the start, and line 129 places the dial under the reason "many agents that start their gates together can exhaust a machine".

### Step 3: three options

**A. Document only.** Change the README row to say that the floor delays the start of a build and does not bound its peak, and that builds admitted within a few seconds of each other all pass the same reading. Add one sentence under "Cap heavy gates" with the row 36 numbers.

- Code: none. No new key, so an older binary reads `machine.toml` as it did on 2026-12-10.
- Wait cost: none.
- What it leaves: the measured case stays as it is. At heavy 3 on a loaded mini, free memory goes to about 5,000 MB under a floor of 8,192. The owner must pick a heavy capacity that is safe at the worst load, which is the job of row 43.

**B. Stagger.** In `admits`, when free memory is under `floor + margin` and a holder of the same class started less than `settle` ago, the waiter waits. The holder's start time is already in its place file (`record.Start`), so no new state is needed. I propose `settle = 10 s` and `margin = floor`, both compiled in as constants of the rule and not as class knowledge.

- Code: about 20 lines in `queue.go`, one new wait line in `run.go`, tests in `queue_test.go`.
- New key: none. An older binary reads `machine.toml` as it did on 2026-12-10.
- Cost on a quiet machine: none. The quiet mini never went under 27,031 MB free (row 19), which is over `8,192 + 8,192 = 16,384`, so the rule never applies. With capacity 1 (the MacBook) a free place means no holder, so it never applies there either.
- Cost on a loaded machine: the second build of a class starts up to 10 s late and the third up to 20 s late. With a 36 s build, three builds take about 56 s instead of 36 s when memory would in fact have held.
- What it buys is weak. A build takes about 30 s to reach its peak, so a 10 s settle sees about a third of one build's growth. The rule spreads the peaks apart in time, but it does not compare any estimate with the floor, so it cannot say that the floor holds. A settle long enough to see the peak (30 s) makes the class run almost one at a time whenever memory is near the floor, which is the wait the owner raised the capacity to cut.

**C. Reserve.** Each class gets an estimate of one build's peak, `reserve_mb`. An admit needs `free - reserve_mb x (holders of this class younger than the young window) >= floor`. A holder counts as young for its first 60 s; after that its growth is already in the `vm_stat` reading, and counting it again would count it twice. With no holders the sum is 0, so the first waiter is admitted by the plain floor and the class can never wait for nothing.

- Code: about 30 lines in `queue.go` and `machine.go`, a new wait line in `run.go` that names the reserve, tests in `queue_test.go`, `machine_test.go` and `run_test.go`.
- Where the estimate comes from: a key the owner sets per class, `[slots.heavy] reserve_mb = 3000`, from the measured 2,700 to 2,950 MB of one web build. Default 0, which is the behaviour on 2026-12-10. A learned estimate is not proposed: when several builds run at once, a drop in `vm_stat` cannot be split among them, and learning it would mean reading memory while a build runs.
- In the measured case it holds the floor. At 13,074 MB free, the first build starts (no holders), the second needs `13,074 - 3,000 = 10,074`, over 8,192, and starts, and the third needs `13,074 - 6,000 = 7,074`, under 8,192, and waits. That is heavy 2, and heavy 2 measured a lowest free memory of 8,280 MB, over the floor.
- Cost on a quiet machine: none. At 27,031 MB free, `27,031 - 2 x 3,000 = 21,031` is far over 8,192.
- Cost on a loaded machine: the class runs as many builds at once as the memory over the floor can hold, and no more. That is the intended wait, and it is the same wait that heavy 2 gives on a loaded mini.
- A wrong estimate. Too low: the floor is passed as it was on 2026-12-10, by a smaller amount. Too high: builds wait while memory would in fact have held; at worst, when `free - reserve_mb` is under the floor, the class runs one build at a time until free memory rises. It cannot deadlock and it cannot stop a running build.

### The older binary and a new key

I ran the installed `wk 0.3.2` with `WK_HOME` set to a scratch directory and a `machine.toml` that has one unknown key. For `reserve_mb` in `[slots.heavy]` it printed:

```
wk run: running unslotted: <home>/machine.toml: unknown keys: slots.heavy.reserve_mb
```

and the same for a new dial in `[slots]` (`unknown keys: slots.settle_seconds`). The command still ran and exited 0. So an older binary that meets a new key does not fail a gate, but it drops every cap on that machine: every `wk run --slot` of every class runs unslotted, with one line on stderr per run. `wk slots` and the cache read the same file and fail in the same way.

- Option A: no new key. No effect.
- Option B: no new key. No effect.
- Option C: the new key `reserve_mb`. The order must be: release the build, `brew upgrade wk` on both Macs, and only then add `reserve_mb` to a `machine.toml`. A file that gets the key on a Mac that still runs 0.3.2 loses all its caps. The README must say this next to the key. Putting the key in a separate file that old binaries never read, as `<repo>.slots.toml` was for the hook, would avoid the risk, but it adds a third config file for one number, and the risk ends after one upgrade.

### Recommendation

**C, Reserve, with the README change of A in the same commit.** It is the only option that keeps the floor in the case that was measured, and it costs no wait on a quiet machine. On a loaded machine it waits exactly as much as the measured safe capacity (heavy 2) and no more, so the owner can keep heavy 3 for quiet hours. B costs a fixed wait on every loaded start and still cannot say that the floor holds. A is honest and free, and it is the right choice only if the owner prefers to solve the loaded case with a lower heavy capacity (row 43).

## Ask before building

**Owner's call:** which of the three options to build. It is a real question because each stronger option makes builds wait longer on a loaded machine, and the owner raised the heavy capacity on 2026-12-06 to cut exactly that wait. The answer may be "document only", and it may be "none".

## Not in scope, whoever asks

- Stopping, pausing or killing a build that already runs.
- `gates.min_free_mb`.
- Any heavy or check capacity value (row 43 measures the heavy capacity).
- A change to how `memFree` reads memory.
- A release.

## Hand back

After step 3: the branch with this file's options section, pushed, and the report. After step 5, the gate, green in your worktree, the whole line:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Then commit, push `wk/44`, and report the branch and the hash. The owner sees the new wait line on stderr when a build is held, and can check it with `wk run --slot heavy -- sleep 1` on a machine under the floor.

## Close-out, 2026-12-10

Closed on 2026-12-10 by Opus 5.5 on branch `wk/44`: steps 1 to 3 at `7b6994b`, step 5 at `f2cf5a4`, fast-forwarded onto `main` and pushed. The question this row asked is answered: `slots.min_free_mb` alone guards the start of a build and not its peak (step 1 reproduces it in `TestQueueTheFloorGuardsAStartNotAPeak`), and the owner chose to make the floor count the growth of young holders.

**Owner's answer (2026-12-10):** build option C, Reserve, with the README change of A.

**Built.** `[slots.<class>] reserve_mb` (default 0, off) in `internal/slot/machine.go`, validated as 0 or more. In `admits` (`internal/slot/queue.go`), under a floor, a waiter needs `free - reserve_mb x young >= min_free_mb`, where `young` counts the holders of its class whose place record started less than `reserveYoung` (60 s, a constant) ago. A holder with an unreadable record is not counted. A failed memory read still admits the run with one warning. The wait line in `internal/slot/run.go` names the reserve when the reserve made the wait. The README dial table now says the floor delays a start and does not bound a peak, and a new section "The memory floor" gives the row 36 numbers, the rule, its costs and the older-binary warning.

**Tests that failed before the change:** `TestLoadMachineReadsEveryDial` and the `negative reserve` case of `TestLoadMachineRefuses` (`machine_test.go`); `TestQueueReserveHoldsTheMeasuredCase`, `TestQueueReserveNeverHoldsTheFirstBuild`, `TestQueueReserveForgetsAnOldHolder`, `TestQueueReserveOffWithoutAFloor` (`queue_test.go`); `TestRunReserveLine` (`run_test.go`). The package did not build against them before the change.

**Older binary.** The installed wk 0.3.2 refuses a `machine.toml` that holds `reserve_mb` and runs every `wk run --slot` unslotted, with all caps gone. Release this build and run `brew upgrade wk` on both Macs before `reserve_mb` goes into either `machine.toml`.

**Released and set (2026-12-10).** The gate ran green on `f2cf5a4`. Tag `v0.3.3` on `f2cf5a4`, `scripts/release.sh 0.3.3` on the MacBook, release https://github.com/zach-short/wk/releases/tag/v0.3.3, tap commit `eed6542`. `brew upgrade wk` gave `wk 0.3.3` on the MacBook and the mini. With a scratch `WK_HOME`, the installed 0.3.3 reads a `machine.toml` with `reserve_mb` and takes a place. On the owner's word, the mini's `~/.wk/machine.toml` got `reserve_mb = 3000` under `[slots.heavy]` (capacity 6), with a dated comment; the old file is `~/.wk/machine.toml.bak-2026-12-10` on the mini. `wk slots` reads the new file, and `wk run --slot heavy -- echo ran` took a place and exited 0.

**Verified:** the gate, the release, the version on both Macs, and that both binaries read the new key. **Not verified:** a reserve wait on the mini. No heavy build ran there while the reserve applied, so the line below has not been seen on a real machine.

**Left owed.** The owner check below. A `reserve_mb` for the `check` class and the automachy classes (not measured). The MacBook's `machine.toml` has no reserve (heavy capacity 1, so a reserve there never applies). The value 3000 rests on one loaded run (row 36); row 43, when the mini is quiet, may refine it.

**Owner check.** On the mini, with `min_free_mb = 8192` and `[slots.heavy] reserve_mb = 3000`, start one heavy build, and within 60 s run this while free memory is under 11,192 MB:

```bash
wk run --slot heavy -- sleep 1
```

Expected on stderr: `wk run: waiting for a heavy place: <n> MB free less a 3000 MB reserve for 1 heavy run under 60 s old, under slots.min_free_mb 8192`, then `took a heavy place after ...` once the first build is 60 s old or memory rises.
