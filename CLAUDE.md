<!-- personal-config v0.8.0 · 2026-10-16 · config d645852c · standard v2.2.0 · adapted -->
# wk

> **Code standard:** `docs/conventions-go.md`. Open it before you write or edit code.

> **Process standard:** `docs/AGENT-PRACTICES.md`. It says how a feature is scoped, planned and
> built. (Not tracked in this clone; see `docs/agents/architecture.md`.)

wk is a Go CLI that makes warm git worktrees for parallel agents and removes finished ones
(`README.md`). It is phase P1 of the landing layer. P2 to P4 are planned in
`docs/incomplete/landing-layer/PLAN-P2-P4.md` and `docs/incomplete/integration/PLAN.md`. Seven of
their libraries are on `main` with tests but imported by no command (`internal/lease`, `board`,
`daemon`, `changeset`, `landing`, `gate`, `batch`); board rows 3, 4 and 5 wire them. Every wk
project's Claude Code hooks and launchd gc agent run the installed binary.

## Rules that get broken

Evidence and test coverage: `docs/agents/rules-detail.md`.

- **Print nothing on stdout but the path** in `wk new` and `wk hook worktree-create`. Claude Code
  reads any stdout line as the worktree path. Progress goes to stderr.
- **Keep `wk hook subagent-stop` at exit 0.** A non-zero exit keeps the subagent running.
- **Keep `wk hook worktree-create` working when the warm path fails.** It falls back to a plain
  `git worktree add`. Prove it with `WK_HOOK_FAIL=1`.
- **Rename a field of `wk.Report` only together with the page that reads it**
  (`internal/wk/report.go`, `internal/viz/index.html`).
- **Never let `gc` force.** No `--force` on `git worktree remove`; delete a branch only when the
  base already holds it.
- **Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain`**
  and sets `WK_HOME` to a temp directory. No test may touch a real repository, a real settings
  file or launchd.
- **Never `go run` an install.** wk refuses to install a `go run` build. And do not
  `go install ./cmd/wk` at all (see Never do this).

## Gate

Go 1.24, macOS on APFS only. Put `GOTOOLCHAIN=local` on every Go command. Run in your own
worktree, not the main checkout (`gofmt -l .` there reads other sessions' worktrees). Run the
whole line before handing work back; never the gofmt step alone (it passes on a file that does not
parse):

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

No CI checks a push to `main`. A TTY screen, a browser page, a real launchd load, a real hook call
and a `df` measurement need the owner's machine: end with the exact command and the expected
output. Details: `docs/agents/gates.md`.

## Never do this

- Run `go install ./cmd/wk`. Every wk project's hooks and gc agent run
  `/opt/homebrew/opt/wk/bin/wk`; `~/go/bin` is first on `PATH` and would hide the release.
- Release with a tag alone. Merged is not shipped: run the gates, tag, push the tag, then run
  `scripts/release.sh X.Y.Z` on the owner's Mac (it signs; the Homebrew tap formula is
  `zach-short/homebrew-tap`). `brew upgrade wk` installs it. Steps: `docs/agents/release.md`.
- Point a test or a manual `wk gc --apply` at a real repository. Use `internal/testrepo` fixtures.
- Add a byte-copy fallback for non-APFS systems. The refusal is the design
  (`internal/clone/clone_other.go`).

## Map

- `cmd/wk/`: argument parsing, dispatch, usage text. Logic another command needs goes in `internal/wk/`.
- `internal/wk/`: workspaces, template, pool, gc and report, hooks, launchd schedule.
- Git runs as a subprocess through `internal/gitx`; there is no git library. Config is
  `$WK_HOME/<repo>.toml` (default `~/.wk`), paths relative to the main checkout, unknown keys are
  errors. Other packages in `internal/`, `docs/incomplete/` and `passoff/`: see the table in `docs/agents/architecture.md`.

## Git

Claude may run `git add`, `git commit` and `git push`. Add no `Co-Authored-By:` trailer and no
"Generated with" line.

## Read when needed

| File | Question |
|---|---|
| `docs/agents/rules-detail.md` | Where does each rule come from, which test guards it? |
| `docs/agents/gates.md` | How to run each gate; which gates lie; what an agent cannot verify? |
| `docs/agents/release.md` | How does a change ship; why not `go install`? |
| `docs/agents/architecture.md` | Full directory map, state locations, P2 to P4 status, HANDOFF and PASSOFF? |
| `docs/agents/stack.md` | Go version, dependencies, linter, platform limits, CI history? |
| `docs/conventions-go.md` | How is Go code written here? |
| `passoff/` | One prompt file per board item. |
