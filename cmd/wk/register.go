package main

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/setup"
	"github.com/zach-short/wk/internal/wk"
)

func runRegister(home, repoDir string, args []string, stdout, stderr io.Writer) int {
	apply := len(args) == 1 && args[0] == "--apply"
	if len(args) != 0 && !apply {
		return fail(stderr, fmt.Errorf("unexpected arguments to wk register: %q", strings.Join(args, " ")), exitUsage)
	}
	l, err := launchd()
	if err != nil {
		return fail(stderr, err, exitError)
	}
	missing, err := wk.MissingSteps(home, repoDir, l, stderr)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if len(missing) == 0 {
		_, _ = fmt.Fprintln(stdout, "nothing is missing")
		return exitOK
	}
	if !apply {
		_, _ = fmt.Fprintf(stdout, "missing: %s\n", strings.Join(missing, ", "))
		return exitOK
	}
	return applySteps(home, repoDir, missing, stderr)
}

func applySteps(home, repoDir string, missing []string, stderr io.Writer) int {
	repo, err := gitx.Resolve(repoDir)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	steps := initSteps(home, filepath.Join(home, repo.Name+".toml"), repo, stderr)
	steps = slices.DeleteFunc(steps, func(s setup.Step) bool { return !slices.Contains(missing, s.Name) })
	if err := setup.RunSteps("register", steps, stderr); err != nil {
		return exitError
	}
	return exitOK
}
