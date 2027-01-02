package wk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zach-short/wk/internal/gitx"
)

// refuseUnmovable finds a worktree that git moves, and then cannot move back to the same state.
func (e *Env) refuseUnmovable(w gitx.Worktree) error {
	if !utf8.ValidString(w.Path) || !utf8.ValidString(w.Branch) {
		return refuse("its path or its branch is not UTF-8, which the record of an entry cannot hold")
	}
	info, err := os.Lstat(w.Path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return refuse("its path is a symbolic link, and git would move only the link")
	}
	gitDir, err := gitFileTarget(filepath.Join(w.Path, ".git"))
	if err != nil {
		return err
	}
	// Git repairs a relative path after a move only in a repository with this extension.
	if relative, err := e.reads().Run(e.Repo.Primary, "config", "--type=bool", "--default=false", "--get", "extensions.relativeWorktrees"); err != nil {
		return err
	} else if !filepath.IsAbs(gitDir) && relative != "true" {
		return refuse("its .git file has a relative path, which would be wrong after a move")
	}
	return e.refuseInnerWorktrees(w.Path, w.Path)
}

// refuseInnerWorktrees finds another worktree in the folder original, which is at the path now. The
// move would take it from its session, and git worktree prune in its repository would then clear its
// index, its logs and its commits.
func (e *Env) refuseInnerWorktrees(original, now string) error {
	if err := e.refuseInnerWorktree(original); err != nil {
		return err
	}
	err := filepath.WalkDir(now, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != ".git" || !d.Type().IsRegular() || filepath.Dir(p) == now {
			return err
		}
		gitDir, err := gitFileTarget(p)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(filepath.Dir(p), gitDir)
		}
		if isBelow(gitDir, now) || isBelow(gitDir, original) {
			return nil
		}
		rel, err := filepath.Rel(now, filepath.Dir(p))
		if err != nil {
			return err
		}
		return refuse("its folder %s belongs to a git repository at another place", printable(rel))
	})
	if err != nil && !isRefusal(err) {
		return refuse("its folders could not all be read: %v", err)
	}
	return err
}

func isBelow(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func gitFileTarget(file string) (string, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(string(text), "gitdir: ")
	if !ok {
		return "", errors.New(printable(file) + " names no git directory")
	}
	return strings.TrimRight(target, "\r\n"), nil
}

// refuseAlias keeps a branch that is another name of a branch, and one that has another name. Git
// takes the commit of an alias from its target, so an alias always looks like a finished branch.
func (e *Env) refuseAlias(branch string) error {
	out, err := e.reads().Run(e.Repo.Primary, "for-each-ref", "--format=%(refname) %(symref)", "refs/heads/")
	if err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	for line := range strings.Lines(out) {
		name, target, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch {
		case target == "":
		case name == ref:
			return refuse("it is another name of %s", strings.TrimPrefix(target, "refs/heads/"))
		case target == ref:
			return refuse("%s is another name of it", strings.TrimPrefix(name, "refs/heads/"))
		}
	}
	return nil
}
