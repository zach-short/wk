# wk

Run several coding sessions in the same repository without reinstalling dependencies for each one. Each session gets its own Git worktree. On macOS, wk uses APFS to copy dependencies from a prepared template, sharing disk space until files change.

```sh
brew install zach-short/tap/wk
wk version
```

Run `wk setup` in your repository to configure it. `wk register` shows which setup steps a repository lacks, and `wk register --apply` runs them. Use `wk viz` to see which worktrees are active and which are ready for cleanup.

![Worktrees grouped around the base branch](docs/images/wk-hive.png)

[Setup and command reference](REFERENCE.md)
