# 39. Show every repository's wk state in one table

> **`DONE - 2026-12-08`: landed on `main`. Not released: `wk doctor` is in no installed binary until the next tag.**

*Opened 2026-12-08. The owner asked what would make the wk setup simpler across projects while the Mac mini is off, and chose board rows for four changes. This is the second: no command says which repositories wk is set up in and whether each setup is whole.*

**Model: Sonnet 5.5. Lane R, after row 38. Waits on row 38 (it owns `cmd/wk/main.go` and `README.md`). Work in your own worktree (`cd "$(wk new 39)"` from the main checkout). Files it owns: `cmd/wk/main.go`, `cmd/wk/main_test.go`, `internal/wk/doctor.go` (new), `internal/wk/doctor_test.go` (new), `README.md`.**

The tier is Mechanical. The command only reads, and a wrong cell shows against a fixture in a test.

## Orientation

Read `HANDOFF.md`, then `CLAUDE.md`, then `docs/conventions-go.md`, then `internal/wk/schedule.go:150-215` (how the gc agent finds its repositories), `internal/wk/hooks.go` and `internal/wk/template.go`. The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`; a release is a `v*` tag and `scripts/release.sh`, and the owner makes it. Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory; no test touches a real repository, a real settings file or launchd. Never write under `~/.wk` or `~/Library/LaunchAgents`. `wk new` and `wk hook worktree-create` print nothing on stdout but the path. No comment that says what code does. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line. Push your branch; do not merge to `main` and do not edit `PASSOFF.md` or `HANDOFF.md`.

## Why this exists

On 2026-12-08 the lead session had to write a shell loop to learn the state of wk on the MacBook. It found that nine of twelve configured repositories no longer had a folder, that the gc agent logged a skip for each on every pass, and that eight had never had a hook call. None of that was visible from any wk command. `wk config show`, `wk status` and `wk gc` each work on one repository, from inside it.

## What is fixed

Read these before changing anything, and do not relitigate them.

- A repository is configured when `$WK_HOME/<name>.toml` exists. `machine.toml` and `<name>.slots.toml` are not repository configs.
- The main checkout's path is known only for a scheduled repository: `$WK_HOME/<name>/scheduled` holds it (`internal/wk/schedule.go:34`, `:153-171`). A config alone does not say where its repository is.
- The hooks are entries in the main checkout's `.claude/settings.local.json` (`internal/settings`). Read that file; never write it.
- The template's last refresh is in `$WK_HOME/<name>/template.json`. The last hook call is the last line of `$WK_HOME/<name>/hook.log`, and a repository with no such file has never had one.
- The command reads only. It takes no lock that a running `wk new` or gc pass waits on, and it runs no git command that writes.

## Do these, in order

1. Add one read-only command that prints a row for each config in `$WK_HOME`: the name, the main checkout's path or "unknown", whether that folder exists, whether the four hooks are installed, whether it is scheduled, the template's last refresh, the last hook call, and whether a slots file exists. The proposed name is `wk doctor`; see question 1.
2. End with one line for each row that needs action, with the command that fixes it (for example the row 38 command for a repository with no hooks). A table that only describes leaves the reader to work out the next step.
3. Add `--json` with the same fields, because the next tool to want this is a script.
4. Exit 0 when every row is whole and 1 when any row needs action, so a scheduled check can use it.
5. Test with a temp `WK_HOME` that holds one whole repository, one with a missing folder, one with no hooks and one that was never scheduled.
6. Add a short README section after "Set up a repository".

## Ask before building

1. The owner's call: the name. `wk doctor`, `wk list` or `wk status --all`? `wk status` already prints leases and the landing queue for one repository, so `--all` would give that word two meanings.

## Not in scope, whoever asks

Any repair. The command names the fix and never runs it. A read of another Mac. A change to `wk status` or `wk config show`.

## Hand back

The gate must be green in your worktree:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

The reply gives the branch and head and the command's output against the four-repository fixture. The owner runs it on the MacBook and should see three whole rows: `personal-config`, `portfolio` and `wk`.

## Close-out (2026-12-08)

Built on branch `wk/39` by Sonnet 5.5. The gate line above is green in the worktree.

- The command is `wk doctor [--json]`. The owner said to start without answering question 1, so the name is the proposed default and can still change.
- A repository needs action when its config does not load, when it is not scheduled, when its folder is gone, when its settings file cannot be read, when any of the four hooks is missing, or when it has no `template.json` refresh. A missing hook call or slots file needs none.
- The fix for a gone folder names two ways: clone it again and run `wk init`, or move its state to `~/.wk/archive`. It deletes nothing, because wk has no command that retires a repository.
- A value wk cannot tell prints as `unknown` in the table and `null` in the JSON.
- Against the real `~/.wk` on the MacBook: three whole rows (`personal-config`, `portfolio`, `wk`) and exit 0.

Not checked, and outside the fields this row lists: whether the binary that a hook names still exists, whether launchd has the agent loaded, and whether the template directory is still on disk.
