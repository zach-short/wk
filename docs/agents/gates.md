# Gates, commands and their traps

This file answers: how do I run each gate, which gates give a false result, and what can an agent not verify?

Fresh checkout or worktree, once on entry. Nothing gitignored is needed for the gates; this
fetches modules into the shared module cache, which `go build` would otherwise do on first use:

```bash
GOTOOLCHAIN=local go mod download
```

Build:

```bash
GOTOOLCHAIN=local go build ./...
```

The gates, one at a time:

```bash
test -z "$(gofmt -l .)"
```

```bash
GOTOOLCHAIN=local go vet ./...
```

```bash
GOTOOLCHAIN=local go test -race -count=1 ./...
```

```bash
GOTOOLCHAIN=local golangci-lint run ./...
```

Together, before handing work back:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

Each block above was run green on 2026-10-16 in a worktree at `a4d4ed2`. The whole line took
45 to 50 s, of which `internal/wk` took 40 to 46 s under `-race`. It also ran green in a
`git archive HEAD` copy with an empty module cache, so it needs no `.git` directory.

Install, which replaces the binary that ezhomesteading's hooks and gc agent run. Verified on
2026-10-16 only into a temporary `GOBIN`. Do not run it on a real `GOBIN` (see CLAUDE.md "Never do
this" and `docs/agents/release.md`):

```bash
GOTOOLCHAIN=local go install ./cmd/wk
```

## The gate on Linux

The whole line runs on Linux (checked 2027-01-02 with git 2.43 on ext4, as root). `wk new` still
refuses there. The tests of `cmd/wk` and `internal/wk` put a plain copy in the place of
`clonefile(2)` (`testrepo.CloneByCopy`), so a green Linux run says nothing about real clones, the
APFS private size, launchd or a case-insensitive volume. Those tests skip and say why. As root, a
test binary starts itself again without the right to pass file modes (`testrepo.Isolate`).

Do not start the tests with `&` from a script: the shell then ignores SIGINT for them, and the
tests of an interrupt skip or fail.

## Gates that lie

Each was seen on 2026-10-16.

- **`gofmt -l .` in the main checkout also checks every nested worktree.** It walks hidden
  directories, so it reads `.claude/worktrees/*`: 80 of the 120 `.go` files there on
  2026-10-16. A hit may be another session's file. `go vet`, `go test` and `golangci-lint` take
  `./...`, which skips dot directories (`go list ./...` gave 13 packages, none under
  `.claude/`). Run the gates in your own worktree. From the main checkout, `gofmt -l cmd internal`
  checks only this repo's files: every tracked `.go` file is under those two directories
  (`git ls-files '*.go'`, 2026-10-16).
- **`test -z "$(gofmt -l .)"` passes on a file that does not parse.** gofmt prints the parse
  error on stderr and lists nothing, so the test sees an empty string (probe in a temp
  directory). `go vet` then fails, so run the whole line, never the gofmt step alone.
- **`go test` without `GOTOOLCHAIN=local` may run on a toolchain nobody installed.** Any
  `go` command without it can use another toolchain. `go test` without `-race` is not the gate.
- **The golangci-lint cache is shared across checkouts** (`golangci-lint cache status`:
  `~/Library/Caches/golangci-lint`). A run with `GOLANGCI_LINT_CACHE=$(mktemp -d)` also gave
  `0 issues`, so no stale result was seen here. Re-run with a fresh cache before you believe a
  red one.
- **The `plutil -lint` check in `TestScheduleInstallWritesAndLoadsTheAgent`
  (`internal/wk/gc_test.go`) skips silently** when `plutil` is not on `PATH`. It is on `PATH` on
  macOS.
- **No CI runs these gates.** A push to `main` checks nothing.

## What an agent cannot verify here

The interactive screens need a TTY: the guided setup and home screen of a bare `wk`
(`cmd/wk/main.go`) and `wk hive`. The `wk viz` page needs a browser. A real launchd load, a
real Claude Code hook call and a `df` disk measurement need the owner's machine and a live
repository; the tests stub launchd and use throwaway repositories. For these, end with the exact
command and what should appear, and let the owner run it.
