# 40. gc forgets a scheduled repository whose folder is gone

> **`DONE - 2026-12-08`: landed on `main`. Not released: the rule is in no installed binary until the next tag.**

*Opened 2026-12-08. The owner asked what would make the wk setup simpler across projects while the Mac mini is off, and chose board rows for four changes. This is the third: the gc agent logs a skip on every pass, with no end, for a repository that was removed.*

**Model: Opus 5.5. Lane R, after row 39. Waits on nothing: the owner answered question 1 on 2026-12-08 (see "Owner's answers"). Work in your own worktree (`cd "$(wk new 40)"` from the main checkout). Files it owns: `internal/wk/schedule.go`, `internal/wk/gc_test.go`, `cmd/wk/main.go`, `cmd/wk/main_test.go`, `README.md`.**

The tier is Default. The row has to choose when a missing folder means "removed" and when it means "not mounted now". A wrong choice passes every test and shows weeks later as a repository whose finished worktrees are never removed.

## Owner's answers, 2026-12-08

Question 1: forget after 7 days, as proposed. The agent keeps the skip line for 7 days, then removes only the `scheduled` file and logs one line. The config and the state folder stay.

## Orientation

Read `HANDOFF.md`, then `CLAUDE.md`, then `docs/conventions-go.md`, then all of `internal/wk/schedule.go` and the schedule tests in `internal/wk/gc_test.go`. The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`; a release is a `v*` tag and `scripts/release.sh`, and the owner makes it. Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory; no test touches a real repository, a real settings file or launchd. Never write under `~/.wk` or `~/Library/LaunchAgents`. `wk new` and `wk hook worktree-create` print nothing on stdout but the path. No comment that says what code does. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line. Push your branch; do not merge to `main` and do not edit `PASSOFF.md` or `HANDOFF.md`.

## Why this exists

One launchd agent runs `wk gc scheduled` for every repository that has a `scheduled` file (2026-12-07). When the owner removed nine repositories from the MacBook, the agent printed `<name>: skipped, <path> is gone` for each of them on every pass (`~/.wk/gc.log`, 2026-12-08). The agent's interval is the shortest `gc.apply_interval_minutes` of all scheduled repositories, so a removed repository with a short interval also keeps the agent running more often than any present repository asks. The lead session cleared the nine by hand, by moving their folders out of `~/.wk`. wk should not need that.

## What is fixed

Read these before changing anything, and do not relitigate them.

- `GCScheduled` skips a repository whose directory does not exist and prints the line above (`internal/wk/schedule.go:197-206`). It changes nothing on disk for that repository.
- The registry is one file for each repository, `$WK_HOME/<name>/scheduled`, that holds the main checkout's path (`schedule.go:34`, `:153-171`).
- `scheduleInterval` reads every scheduled repository's config, present or not (`schedule.go:175-190`).
- `wk gc schedule uninstall` takes a repository out and deletes the agent with the last one. It needs the repository to resolve, so it cannot be run for a folder that is gone.
- A missing folder is sometimes temporary: an external volume that is not mounted, or a repository that is being cloned again. The config file and the state folder must survive either way. Only the `scheduled` file is in question.
- gc never forces, and this row deletes nothing inside a repository.

## Do these, in order

1. Wait for the owner's answer to question 1.
2. Implement the answer. The proposal: a repository whose folder is gone for 7 days of passes loses its `scheduled` file, with one line in the agent's log that names it and says `wk gc schedule install` puts it back. Before the 7 days, the skip line stays as it is. Record the first time the folder was seen gone in the state folder, so the count survives a restart.
3. Leave the config and the rest of the state folder in place, so a repository that returns needs only the schedule again (row 38's command does that).
4. Make `scheduleInterval` ignore a repository whose folder is gone, so a removed repository does not set the agent's interval.
5. Let `wk gc schedule uninstall --repo <absolute dir>` work for a folder that no longer exists, by matching the path against the registry, so the owner can also remove one at once.
6. Test with a temp `WK_HOME` and an injected clock: gone for 6 days (kept), gone for 7 (forgotten, config and state kept), gone then back on day 3 (the count resets), and the interval with a gone repository in the registry.
7. Add the rule to the README section "Remove finished workspaces".

## Ask before building

1. **Owner's call.** What should the agent do with a scheduled repository whose folder is gone: forget it after 7 days (proposed), forget it on the first pass, or keep it and print the skip line once a day at most? Forgetting on the first pass is the simplest, and it drops a repository on an unmounted volume.

## Not in scope, whoever asks

The deletion of a config or a state folder. Any change to a gc verdict or window. A change to the plist beyond its interval. The row 39 table.

## Hand back

The gate must be green in your worktree:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

The reply gives the branch and head and the agent's log lines from the four test cases. A real launchd load cannot be checked by an agent, so end with the exact command the owner runs and what should appear.

## Close-out, 2026-12-08

Built on branch `wk/40` by Opus 5.5, for the lead session to review and land.

What changed. `GCScheduled` takes the pass time (`cmd/wk` passes `time.Now()`). The first pass that finds a main checkout gone (`os.Stat` returns an error that is `fs.ErrNotExist`) writes that time to `$WK_HOME/<repo>/gone` and prints the skip line as before. A pass at least 7 days after the recorded one deletes `scheduled` and `gone`, and prints `<repo>: no longer scheduled, <path> has been gone since <date>; its config and state stay, and wk --repo <path> init (or wk gc schedule install) in a checkout there schedules it again`. The config and the rest of the state folder stay. A pass that stats the folder with no error deletes the `gone` record. Any other stat error runs gc as before (it fails and is reported) and leaves the record as it is. `ScheduleInstall` deletes an old `gone` record. `scheduleInterval` skips a repository whose folder is gone. `wk --repo <dir> gc schedule uninstall` for a `<dir>` that does not exist finds the repository by the path in its `scheduled` file (`ScheduleUninstallGone`); the uninstall logic is now one function, `unschedule`, for both paths.

The last repository. When a pass forgets the last scheduled repository, the agent stays loaded, because `wk gc schedule uninstall` unloads it with `launchctl bootout`, and a bootout from inside the agent's own run would end that run. The pass prints `no repository is scheduled now; the agent stays and does nothing until wk init schedules one, or wk gc schedule uninstall in any checkout removes it`. Its later passes print nothing. The plist interval stays as it was until the next install.

Tests (`internal/wk/gc_test.go`, `cmd/wk/main_test.go`): `TestGCScheduledKeepsARepositoryGoneFor6Days`, `TestGCScheduledForgetsARepositoryGoneFor7Days`, `TestGCScheduledNeedsTwoPassesThatFoundItGone`, `TestGCScheduledResetsTheCountWhenTheFolderReturns`, `TestGCScheduledCountsOnlyNotExistAsGone`, `TestGCScheduledLeavesTheAgentWhenItForgetsTheLast`, `TestScheduleIntervalIgnoresAGoneRepository`, `TestScheduleUninstallGoneMatchesTheRegistry`, `TestScheduleInstallClearsAnOldGoneRecord`, `TestScheduleUninstallTakesOutAGoneFolder`. Each was shown to fail with its rule reverted in place (12 reverts), and each revert was restored.

For row 41 or the lead: `wk doctor` reports a forgotten repository as `not scheduled, so its checkout is unknown: wk --repo <main checkout of X> init`, because nothing it reads holds the old path. `doctor.go` was outside this row. If the owner finds that line unclear, a later row can keep the path, for example in a `forgotten` file in the state folder, so that doctor prints the same choice as `goneFix` (clone it again and run `wk init`, or move it to the archive).

Known limit: `uninstall` for a gone folder compares cleaned paths only. A path given through a symbolic link (`/tmp` in place of `/private/tmp`) does not match the resolved path that `scheduled` holds.
