# Stack and tooling

This file answers: which Go version, dependencies, linter and platform does wk use, and is there CI?

- Go 1.24: `go.mod:3` says `go 1.24.0`; the installed toolchain is `go1.24.1 darwin/arm64` at
  `/usr/local/go/bin/go` (`go version`, 2026-10-16).
- `GOTOOLCHAIN=local` on every Go command. The default is `auto` (`go env GOTOOLCHAIN`), which
  downloads a newer toolchain when `go.mod` asks for one.
- Direct dependencies: `BurntSushi/toml` v1.6.0, `charmbracelet/bubbletea` v1.3.10,
  `charmbracelet/lipgloss` v1.1.0, `golang.org/x/sys` v0.41.0 (`go.mod:5-10`).
- Lint: `golangci-lint` v2.12.2 at `/Users/zachshort/go/bin/golangci-lint`, with no config file in
  the repo, so it runs the v2 default set: errcheck, govet, ineffassign, staticcheck, unused
  (`golangci-lint linters`, 2026-10-16).
- macOS on APFS only. `wk new` needs `clonefile(2)`; any other system gets a refusal
  (`internal/clone/clone_other.go`). `gc schedule` writes a launchd agent, and `wk gc` reads
  `lsof` (`README.md:9`, `internal/procs/procs.go:31`).
- No CI: there is no `.github/` directory (`ls .github`, 2026-10-16).
  (Superseded 2026-10-21: `.github/workflows/release.yml` ran on a `v*` tag only. It built the
  darwin binaries, published the release and wrote `Formula/wk.rb` in `zach-short/homebrew-tap`
  with the `TAP_DEPLOY_KEY` secret. It ran no gate, so still no CI checked a push.
  Superseded 2026-12-07: that workflow is deleted. See `docs/agents/release.md`.)
