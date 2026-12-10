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
