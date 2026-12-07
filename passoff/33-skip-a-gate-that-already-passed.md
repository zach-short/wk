# 33. Skip a gate that already passed on the same tree

*Opened 2026-12-06 from a read-only Fable audit of wk. Over 2026-11-11 to 2026-12-06 `~/.wk/slots/runs.log` held 4,793 runs, and 963 of them passed again after a pass of the same command in the same directory within 10 minutes: 1.95 h of run time and 0.24 h of wait. wk's own CPU was under 1% of the time, so the gain has to come from running less. Zach chose every recommended answer of the scope on 2026-12-06.*

**Model: Opus 5.5 builds. Lane slot. Waits on nothing. Files it owns: `internal/slot/cache.go`, `internal/slot/cache_test.go`, `internal/slot/run.go`, `internal/slot/slotsfile.go`, `internal/slot/slotsfile_test.go`, `internal/slot/stats.go`, `internal/slot/stats_text.go`, `internal/slot/stats_test.go`, `internal/slot/status.go`, `cmd/wk/main.go`, `README.md`.**

## Decisions, 2026-12-06

1. Key: the tree of `git add --all` through a private index, the absolute directory, the exact argv, `PATH`, and the variables `[cache] env` names.
2. Passes only. A failure always runs again.
3. One file for each key under `~/.wk/<repo>/gate-cache/`, counted for `[cache] ttl_hours` (24 by default). Each new pass prunes the older entries.
4. Opt-in by `cache = true` on a `[[slots.match]]` entry. Off by default. `wk run` reads the slots file itself, so the rewritten command and the permission twins do not change.
5. A hit exits 0 with one stderr line, `wk run: cached pass from <time> (ran <n>s); set WK_RUN_NO_CACHE=1 to run it`.
6. No output replay.
7. Escape hatch: `WK_RUN_NO_CACHE=1`, no flag.
8. A hit writes a `runs.log` line with `cached=1` and `saved=<seconds>`; `wk stats` counts hits apart and leaves them out of the classes and repeats.
9. Measure with `wk stats --since <date>` against the baseline above.
10. This row, built on a branch; no edit of `~/.wk/*.toml`, no release tag.

Added in the build, not asked: a gate of the landing worker (`WK_RUN_SAY_START` set) is never cached, because the landing gates exist to check a tree afresh. The wait a hit saved is not counted, because it depends on who held the places then.

## Done when

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

passes, and the README section "Skip a gate that already passed" says how to turn it on and measure it.

## Rules this prompt carries

`GOTOOLCHAIN=local`. Never `go install ./cmd/wk`; a release is a `v*` tag. Never write under `~/.wk`. No `Co-Authored-By:` trailer and no "Generated with" line. Never push.

## Close-out, 2026-12-06

Built on branch `row33-gate-cache` by Opus 5.5. Not yet released and not turned on in any slots file: Zach tags a release, upgrades, then adds `cache = true` to the check spellings he chooses.
