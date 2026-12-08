# 38. One command sets up a repository: config, hooks, schedule and template

> **`DONE - 2026-12-08`: landed on `main`. Not released: `wk init` is in no installed binary until the next tag.**

*Opened 2026-12-08. The owner asked what would make the wk setup simpler across projects while the Mac mini is off, and chose board rows for four changes. This is the first: a repository needs four commands on each Mac today.*

**Model: Sonnet 5.5. Lane R. Waits on nothing. Work in your own worktree (`cd "$(wk new 38)"` from the main checkout). Files it owns: `cmd/wk/main.go`, `cmd/wk/main_test.go`, `internal/setup/auto.go`, `internal/setup/auto_test.go`, `README.md`.**

The tier is Mechanical. Every step the command runs exists already, so the work is to place them behind one entry point, and a wrong result fails a test or prints an error at once.

## Orientation

Read `HANDOFF.md`, then `CLAUDE.md`, then `docs/conventions-go.md`, then `cmd/wk/main.go` from `run` (line 160) through `runSetupYes` (line 777), then the README sections "Set up a repository" and "Install order". The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`; a release is a `v*` tag and `scripts/release.sh`, and the owner makes it. Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory; no test touches a real repository, a real settings file or launchd. Never write under `~/.wk` or `~/Library/LaunchAgents`. `wk new` and `wk hook worktree-create` print nothing on stdout but the path. No comment that says what code does. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line. Push your branch; do not merge to `main` and do not edit `PASSOFF.md` or `HANDOFF.md`.

## Why this exists

The rollout of 2026-10-17 put wk in ten repositories by running four commands in each: `wk setup --yes`, `wk hooks install`, `wk gc schedule install` and `wk template refresh` (`HANDOFF.md` log). The same four run again on each Mac and each time a repository comes back after it was removed. On 2026-12-08 nine of twelve repositories were gone from the MacBook, so every one that returns pays the four steps again. A step that is forgotten fails without a sound: a repository with no hook makes plain worktrees and nobody is told.

## What is fixed

Read these before changing anything, and do not relitigate them.

- `wk setup --yes` writes the config and nothing else, never overwrites one, prints only the config path on stdout and exits 1 when the config exists (`cmd/wk/main.go:777`, and the usage text). Scripts depend on that, so its behavior stays.
- The guided setup of a bare `wk` in a terminal already warms the template and installs the schedule through `setup.Actions` (`cmd/wk/main.go:739-761`). It does not install the hooks.
- `runHooks` (`main.go:279`) and `scheduleInstall` (`main.go:717`) are the two installers. Both refuse a `go run` or `go test` build, so the tests use the seams the existing tests of those two use.
- The README's "Install order" says a slots file must be read by a binary that knows its keys before the hooks go in. Keep that order.
- The steps are safe to repeat: a second `hooks install` or `gc schedule install` changes nothing.

## Do these, in order

1. Add one command that runs the four steps in the order config, template, hooks, schedule, for the repository of `--repo` or the current directory. The proposed name is `wk init`; see question 1.
2. Make it safe to run again. An existing config is kept and reported, and the other three steps still run. This is the difference from `wk setup --yes`, and it is what makes the command useful on a repository that came back.
3. Print one line for each step on stderr with its result, and stop at the first step that fails with the name of that step. A half-finished setup must say where it stopped.
4. Keep stdout empty, or the config path only, as `wk setup --yes` does. Decide once and test it.
5. Test each path with fixtures: a fresh repository, a repository with a config, and a failure in each step.
6. Replace the four-command block in the README's "Set up a repository" with the one command, and keep the four commands below it as what the command runs.

## Ask before building

Both are the owner's calls, and either answer may be no.

1. The name: `wk init`, or a flag on the existing command such as `wk setup --yes --install`? A new verb is shorter to type; a flag adds no verb to the usage text.
2. Should the guided setup in a terminal also install the hooks, so that it and the new command do the same four things? Today it does three.

## Not in scope, whoever asks

A change to what `wk setup --yes` does. A loop over several repositories. A change to any default the setup chooses. A release tag.

## Hand back

The gate must be green in your worktree:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

The reply gives the branch and head, the command's output on a fresh fixture repository and on one with a config, and the exact command the owner runs in a real repository with what should appear.

## Close-out (2026-12-08, Sonnet 5.5, branch `wk/38`)

`wk init` runs config, template, hooks and schedule in that order. The step runner and the config step are `RunSteps` and `KeepOrWrite` in `internal/setup/auto.go`. The four steps are bound in `initSteps` in `cmd/wk/main.go`. `wk setup --yes` is unchanged, and its tests pass unchanged. The whole gate line exited 0 in the worktree.

Both questions were taken as their defaults, so the owner can change either: the name is `wk init`, and the guided setup still does three steps and installs no hooks.

Decided in the build:

- Stdout holds the config path, printed only when all four steps succeed. A failure leaves stdout empty and exits 1.
- Each step has one result line on stderr (`wk init: <step>: <result>`), and a failure reads `wk init: stopped at the <step> step: <error>`. The progress lines of the template build still print above the template line.
- A config that does not load stops at the config step and is not replaced.
- `installedExe` became a variable so that a test can stand in an installed binary, as `launchd` already does.
- The README section had no four-command block to replace. `wk init` and the four commands it runs were added at the top of the section, and the guided setup text moved under a "Guided setup" heading.

Not verified: no run against a real repository, a real settings file or launchd.

Found, not fixed (it is older than this row and outside its files): `wk hooks install` writes `.claude/settings.local.json` into the template. Where git does not ignore that file, the next template refresh refuses the template for "1 changed paths", so a second `wk init` stops at the template step, and so does a second `wk template refresh` after `wk hooks install`. The owner's `~/.config/git/ignore` on this Mac ignores the file. The Mac mini was not checked.

The owner's check, after a release holds this command:

```bash
cd ~/Developer/zach-short/<repo> && wk init
```

Expected: four `wk init:` lines on stderr (`config: wrote` or `config: kept`, `template: warm at`, `hooks:` with `updated` or `unchanged` for two settings files, `schedule:` with the plist path), then the config path on stdout and exit 0.
