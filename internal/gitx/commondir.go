package gitx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func CommonDir(dir string) (string, bool) {
	if !filepath.IsAbs(dir) || gitEnvMovesRepo() {
		return "", false
	}
	d, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	for {
		if common, found, ok := commonDirAt(d); found {
			return common, ok
		}
		if isGitDir(d) {
			return "", false
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false
		}
		d = parent
	}
}

func gitEnvMovesRepo() bool {
	for _, name := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM"} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func commonDirAt(d string) (common string, found, ok bool) {
	dotgit := filepath.Join(d, ".git")
	info, err := os.Stat(dotgit)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, false
	}
	if err != nil {
		return "", true, false
	}
	gitdir := dotgit
	if !info.IsDir() {
		if gitdir, ok = readGitFile(dotgit); !ok {
			return "", true, false
		}
	}
	common, ok = commonOf(gitdir)
	return common, true, ok
}

func readGitFile(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
	if !ok || target == "" || strings.ContainsAny(target, "\r\n") {
		return "", false
	}
	return onDisk(filepath.Dir(path), target)
}

func commonOf(gitdir string) (string, bool) {
	gitdir, ok := onDisk("", gitdir)
	if !ok || !validHead(filepath.Join(gitdir, "HEAD")) {
		return "", false
	}
	common := gitdir
	data, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	switch {
	case err == nil:
		if common, ok = onDisk(gitdir, strings.TrimRight(string(data), "\r\n")); !ok {
			return "", false
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", false
	}
	return common, isDir(filepath.Join(common, "objects")) && isDir(filepath.Join(common, "refs"))
}

// onDisk resolves p, relative to base when it is relative, the way git's real-path does: each
// component in turn, so a ".." after a symbolic link leaves the link's target, not the link.
// filepath.Join would clean ".." away as text first and could name a directory git never reads.
func onDisk(base, p string) (string, bool) {
	if p == "" {
		return "", false
	}
	if !filepath.IsAbs(p) {
		p = base + string(filepath.Separator) + p
	}
	real, err := filepath.EvalSymlinks(p)
	return real, err == nil
}

func isGitDir(d string) bool {
	return exists(filepath.Join(d, "HEAD")) && exists(filepath.Join(d, "objects")) && exists(filepath.Join(d, "refs"))
}

// validHead is the part of git's test of a git directory that reads HEAD: a regular file
// holding "ref: refs/..." or an object name. Git skips a .git whose HEAD fails it and walks on
// to an outer repository (row 22 second audit B); CommonDir does not copy that skip, it leaves
// such a repository to git. A symbolic-link HEAD, which git also reads, goes to git as well.
func validHead(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	head := strings.TrimRight(string(data), "\r\n")
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		return strings.HasPrefix(ref, "refs/")
	}
	return isObjectName(head)
}

func isObjectName(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
