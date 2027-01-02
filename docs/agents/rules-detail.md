# The rules that get broken: evidence and detail

This file answers: where does each rule in CLAUDE.md come from, and which test guards it?

Each rule comes from the code or the README, not from an incident log: the ledger here
started on 2026-10-16. Four have a test that fails when they are broken: the stdout rule
(`cmd/wk/main_test.go:19-28`, `cmd/wk/main_test.go:176-177`), the `subagent-stop` exit
(`cmd/wk/main_test.go:237`), the `WK_HOOK_FAIL` fallback (`internal/wk/hook_test.go:72-87`) and
the `go run` refusal (`cmd/wk/main_test.go:196-209`, `internal/wk/gc_test.go:489`). For the
other three, no test was checked on 2026-10-16, so read the cited code before you change it.

- **Print nothing on stdout but the path** in `wk new` and `wk hook worktree-create`. Claude Code
  reads any stdout line from the hook as the worktree path (`cmd/wk/main.go:145-146`), and
  `cd "$(wk new 12)"` captures all of stdout (`README.md:30`). Progress goes to stderr.
- **Keep `wk hook subagent-stop` at exit 0.** A non-zero exit keeps the subagent running
  (`cmd/wk/main.go:133-137`).
- **Keep `wk hook worktree-create` working when the warm path fails.** Claude Code has no
  fallback, so wk falls back to a plain `git worktree add` (`README.md:55`). Prove it with
  `WK_HOOK_FAIL=1` (`internal/wk/hook.go:18-20`).
- **Rename a field of `wk.Report` only together with the page that reads it**
  (`internal/wk/report.go:9-10`, read by `internal/viz/index.html`).
- **Never let `gc` delete.** wk 0.8.0 lost data that came between its last check and
  `git worktree remove`. A pass now moves the worktree (`internal/wk/setaside_worktree.go`) and
  retires the branch in one transaction (`internal/wk/setaside_branch.go`).
  `internal/wk/setaside_adversary_test.go` writes late at each step and kills wk at each step.
- **Every test package that builds a git repository calls `testrepo.Isolate()` from
  `TestMain`** (`internal/testrepo/testrepo.go:13-14`), and sets `WK_HOME` to a temp directory
  (`cmd/wk/main_test.go:21`). No test may touch a real repository, a real settings file or
  launchd (`README.md:146`).
- **Install with `go install ./cmd/wk`, never `go run`.** Hooks and the gc agent run the binary
  at its absolute path, and wk refuses to install a `go run` build (`README.md:19`,
  `internal/wk/hooks.go:25`, `internal/wk/schedule.go:35`).
  (Superseded 2026-10-21: do not `go install ./cmd/wk` at all. See `docs/agents/release.md`.)

## Traps

- Do not run `go install ./cmd/wk` from a branch that is not on `main`. ezhomesteading's hooks
  (`/Users/zachshort/Developer/dan-short/ezhomesteading/.claude/settings.local.json`) and its launchd
  agent `com.github.zach-short.wk.gc.ezhomesteading` ran `/Users/zachshort/go/bin/wk`, so an
  install changed them at once.
  (Superseded 2026-10-21: the hooks and agents of every wk project run
  `/opt/homebrew/opt/wk/bin/wk`. Do not run `go install ./cmd/wk` at all; tag a release.)
- Do not point a test or a manual `wk gc --apply` at a real repository to check a change. Use
  `internal/testrepo` fixtures.
- Do not add a byte-copy fallback for non-APFS systems. The refusal is the design
  (`internal/clone/clone_other.go`).
