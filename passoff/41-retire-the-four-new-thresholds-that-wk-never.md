# 41. Retire the four [new] thresholds that wk never enforces

*Opened 2026-12-08. The owner asked what would make the wk setup simpler across projects while the Mac mini is off, and chose board rows for four changes. This is the fourth: the config has four keys that change nothing.*

**Model: Sonnet 5.5. Lane R, after row 40. Waits on row 40 (it owns `README.md`) only: the owner answered question 1 on 2026-12-08 (see "Owner's answers"). Work in your own worktree (`cd "$(wk new 41)"` from the main checkout). Files it owns: `internal/config/config.go`, `internal/config/config_test.go`, `internal/setup/render.go`, `internal/setup/setup_test.go`, `README.md`.**

The tier is Mechanical once question 1 is answered: the change is stated, a grep proves where the keys are read, and a test with an old config file catches the one way this can break a live repository.

## Owner's answers, 2026-12-08

Question 1: accept and ignore, as proposed. Old configs still load, `wk config show` and the setup stop printing the four keys, and a config that has one gets a single stderr line.

## Orientation

Read `HANDOFF.md`, then `CLAUDE.md`, then `docs/conventions-go.md`, then `internal/config/config.go` in full and the README section "Configuration". The rules, restated here because this prompt travels alone: `GOTOOLCHAIN=local` on every Go command. Never run `go install ./cmd/wk`; a release is a `v*` tag and `scripts/release.sh`, and the owner makes it. Every test package that builds a git repository calls `testrepo.Isolate()` from `TestMain` and sets `WK_HOME` to a temp directory; no test touches a real repository, a real settings file or launchd. Never write under `~/.wk` or `~/Library/LaunchAgents`. `wk new` and `wk hook worktree-create` print nothing on stdout but the path. No comment that says what code does. Documents have no em dashes, no contractions and no emojis. Commits carry no `Co-Authored-By:` trailer and no "Generated with" line. Push your branch; do not merge to `main` and do not edit `PASSOFF.md` or `HANDOFF.md`.

## Why this exists

`[new]` holds `max_seconds_cold`, `max_mb_per_workspace`, `burst_size` and `burst_max_seconds`. The README calls them "four proof thresholds that wk never enforces" (`README.md:518`). They were targets for the design-time probes of 2026-10-16. A reader of a config takes them for limits, and they are not: the row 19 benchmark found a sparse workspace at 205.6 MiB against `max_mb_per_workspace = 120`, and nothing happened. Row 19's close-out lists that as an open finding. A key that does nothing is a question every new reader asks once.

## What is fixed

Read these before changing anything, and do not relitigate them.

- The four are fields of `config.New` (`internal/config/config.go:101-104`) with defaults at `config.go:183`. On 2026-12-08 a grep of `cmd` and `internal` found no other read of any of them.
- An unknown key in a config is an error (`CLAUDE.md`, "Map"). So a binary that no longer knows the four keys refuses every config file that still has them. The hand-tuned `ezhomesteading.toml` has all four, on the mini and in `~/.wk/archive/2026-12-08/` on the MacBook, and other configs may.
- A config that fails to load is not loud for an agent: the `WorktreeCreate` hook falls back to a plain `git worktree add`, which is the design, so the repository loses its warm workspaces and nobody is told.
- So the keys cannot be deleted from the reader in one step. Question 1 chooses how they go.
- `new.max_parallel` is in the same table, is enforced (`internal/wk/new.go:156`) and stays.

## Do these, in order

1. Wait for the owner's answer to question 1.
2. Confirm the grep: no code path reads the four fields outside `internal/config`. If one does, stop and report it.
3. Implement the answer. The proposal: the reader still accepts the four keys and ignores their values, `wk config show` no longer prints them, the setup no longer writes them, and loading a config that has one prints a single line on stderr that says the key does nothing and can be deleted. Print it on stderr only, because `wk new` and the hook own stdout.
4. Add a test that loads a config with all four keys and passes, and a test that a config without them loads to the same effective config.
5. Remove the four from the README's config listing and replace the sentence at `README.md:518` with what happens to an old config.
6. Give the owner the list of live config files that still hold a retired key on the Mac you ran on (read only), so they can delete the lines when they choose.

## Ask before building

1. **Owner's call.** How do the four keys go: accept and ignore with one notice (proposed), keep them as they are and only say more clearly in the README that they do nothing, or enforce one of them (for example a warning when a workspace is larger than `max_mb_per_workspace`)? The third makes a key real; it is more work, and the row would go up one tier.

## Not in scope, whoever asks

An edit of any `~/.wk/*.toml`. Removal of the keys from the reader so that an old config fails. A change to `new.max_parallel`. Any other config key.

## Hand back

The gate must be green in your worktree:

```bash
GOTOOLCHAIN=local sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...'
```

The reply gives the branch and head, the stderr line an old config now prints, and the list from step 6.
