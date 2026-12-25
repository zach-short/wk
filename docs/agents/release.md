# Release and install

This file answers: how does a change reach the installed wk, and what is the history of that path?

## Current steps (2026-12-25)

After a change lands on `main` and passes its reviews, run this on the Mac mini, without asking:

```bash
scripts/publish.sh X.Y.Z
```

It runs the gates, tags, runs `scripts/release.sh`, upgrades this Mac's wk and checks the version.
Raise the minor number for a new feature and the patch number for a repair. A change that ships
nothing in the binary needs no release. The MacBook gets it with `brew upgrade wk`.

`scripts/release.sh` signs with the Developer ID certificate in the keychain, which the one gc
agent needs to survive an upgrade. There is one gc agent, `com.github.zach-short.wk.gc`, for every
scheduled repository.

The installed wk is the Homebrew release at `/opt/homebrew/bin/wk`, and every project's hooks and
gc agent run `/opt/homebrew/opt/wk/bin/wk`. Do not `go install ./cmd/wk` again: `~/go/bin` comes
first on `PATH` and would hide the release.

## History

**Merged is not shipped.** There were no tags (`git tag`, 2026-10-16) and no CI.
(Superseded 2026-10-21: to release, run the gates, then `git tag -a vX.Y.Z -m "wk vX.Y.Z"` and
`git push origin vX.Y.Z`; the release workflow updates the Homebrew tap.) A merge to
`main` changes nothing that runs until someone releases. On 2026-10-16 the installed
`~/go/bin/wk` was built from `30989b5` with a dirty tree (`go version -m ~/go/bin/wk`).
(Superseded 2026-10-21: `~/go/bin/wk` is deleted. The installed wk is the Homebrew release at
`/opt/homebrew/bin/wk`, and every project's hooks and gc agent run `/opt/homebrew/opt/wk/bin/wk`.
A tag ships; `brew upgrade wk` installs it. Do not `go install` it again: `~/go/bin` comes first
on `PATH` and would hide the release.)
(Superseded 2026-12-07: `.github/workflows/release.yml` is deleted. To release, run the gates,
tag, push the tag, then run `scripts/release.sh X.Y.Z` on the owner's Mac. It signs with the
Developer ID certificate in the keychain, which the one gc agent needs to survive an upgrade.
There is now one gc agent, `com.github.zach-short.wk.gc`, for every scheduled repository.)
