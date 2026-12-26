package wk

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/zach-short/wk/internal/gitx"
)

var cacheDirNames = map[string]bool{
	"node_modules": true, ".pnpm-store": true, "Pods": true, ".venv": true, "venv": true,
	"dist": true, "build": true, "target": true, ".build": true, "DerivedData": true,
	".next": true, ".nuxt": true, ".output": true, ".svelte-kit": true, ".astro": true, ".angular": true, ".expo": true,
	".cache": true, ".turbo": true, ".parcel-cache": true, ".vite": true, ".gradle": true,
	"__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, ".tox": true,
	"coverage": true, ".nyc_output": true,
	".open-next": true, ".swc": true, "test-results": true, "playwright-report": true,
}

var ambiguousCacheDirNames = map[string]bool{
	"build": true, "dist": true, "target": true, "coverage": true, "venv": true, ".cache": true, ".output": true,
}

var cacheFilePatterns = []string{".DS_Store", "*.pyc", "*.tsbuildinfo", ".eslintcache", "next-env.d.ts"}

const namedIgnoredLimit = 3

type ignoredContent struct {
	holds         []string
	foldersToMove []string
}

func (e *Env) ignoredContent(wt string) (ignoredContent, error) {
	var content ignoredContent
	copied := readCopiedVia(e.git, wt)
	folders, err := e.sortIgnored(wt, func(p, rel string, kind fs.FileMode) error {
		if len(content.holds) > namedIgnoredLimit {
			return nil
		}
		safe, err := e.survivesRemoval(copied, p, rel, kind)
		if err != nil || safe {
			return err
		}
		content.holds = append(content.holds, rel)
		return nil
	})
	content.foldersToMove = folders
	return content, err
}

func (e *Env) foldersToSetAside(wt string) ([]string, error) {
	return e.sortIgnored(wt, func(string, string, fs.FileMode) error { return nil })
}

func (e *Env) sortIgnored(wt string, unknownFile func(path, rel string, kind fs.FileMode) error) ([]string, error) {
	var ambiguous, caches []string
	err := walkIgnored(e.git, wt, func(p, rel string, d fs.DirEntry) error {
		switch {
		case isAmbiguousFolder(d):
			ambiguous = append(ambiguous, rel)
			return skipContents(d)
		case e.isCacheFolder(rel, d):
			caches = append(caches, rel)
			return skipContents(d)
		case d.IsDir() || e.isCacheFile(rel, d):
			return nil
		}
		return unknownFile(p, rel, d.Type())
	})
	if err != nil {
		return nil, err
	}
	return append(ambiguous, notIgnoredThemselves(e.git, wt, caches)...), nil
}

func notIgnoredThemselves(git *gitx.Reader, wt string, folders []string) []string {
	if len(folders) == 0 {
		return nil
	}
	ignored, err := git.IgnoredItself(wt, folders)
	if err != nil {
		return folders
	}
	return slices.DeleteFunc(folders, func(rel string) bool { return ignored[rel] })
}

func walkIgnored(git *gitx.Reader, wt string, visit func(path, rel string, d fs.DirEntry) error) error {
	ignored, err := git.Ignored(wt)
	if err != nil {
		return err
	}
	listed := make(map[string]bool, len(ignored))
	for _, entry := range ignored {
		listed[entry] = true
	}
	for _, entry := range ignored {
		if underListedDir(entry, listed) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(wt, filepath.FromSlash(entry)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(wt, p)
			if err != nil {
				return err
			}
			return visit(p, filepath.ToSlash(rel), d)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func skipContents(d fs.DirEntry) error {
	if d.IsDir() {
		return fs.SkipDir
	}
	return nil
}

func isDirOrLink(d fs.DirEntry) bool {
	return d.IsDir() || d.Type()&fs.ModeSymlink != 0
}

func isAmbiguousFolder(d fs.DirEntry) bool {
	return isDirOrLink(d) && ambiguousCacheDirNames[d.Name()]
}

func underListedDir(entry string, listed map[string]bool) bool {
	for dir := path.Dir(strings.TrimSuffix(entry, "/")); dir != "."; dir = path.Dir(dir) {
		if listed[dir+"/"] {
			return true
		}
	}
	return false
}

func (e *Env) isCloneDir(rel string) bool {
	return slices.ContainsFunc(e.Cfg.Template.CloneDirs, func(dir string) bool { return path.Clean(filepath.ToSlash(dir)) == rel })
}

func (e *Env) isCacheFolder(rel string, d fs.DirEntry) bool {
	return isDirOrLink(d) && (cacheDirNames[d.Name()] || e.isCloneDir(rel))
}

func (e *Env) isCacheFile(rel string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	return e.isCloneDir(rel) || slices.ContainsFunc(cacheFilePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, d.Name())
		return matched
	})
}

func (e *Env) survivesRemoval(copied copiedFiles, file, rel string, kind fs.FileMode) (bool, error) {
	if kind.IsRegular() {
		if unchanged, err := copied.unchanged(file, rel); err != nil || unchanged {
			return unchanged, err
		}
	}
	inMain, err := e.hasOwnParentInPrimary(rel)
	if err != nil || !inMain {
		return false, err
	}
	return sameAsPrimary(file, e.inPrimary(rel), kind)
}

func (e *Env) hasOwnParentInPrimary(rel string) (bool, error) {
	parent := filepath.FromSlash(path.Dir(rel))
	resolved, err := filepath.EvalSymlinks(filepath.Join(e.Repo.Primary, parent))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return resolved == filepath.Join(physical(e.Repo.Primary), parent), err
}

func sameAsPrimary(file, primary string, kind fs.FileMode) (bool, error) {
	other, err := os.Lstat(primary)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || other.Mode().Type() != kind {
		return false, err
	}
	switch {
	case kind&fs.ModeSymlink != 0:
		return sameTarget(file, primary)
	case kind.IsRegular():
		return sameBytes(file, primary)
	}
	return false, nil
}

func sameTarget(a, b string) (bool, error) {
	left, err := os.Readlink(a)
	if err != nil {
		return false, err
	}
	right, err := os.Readlink(b)
	return left == right, err
}

func sameBytes(a, b string) (same bool, err error) {
	left, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, left.Close()) }()
	right, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, right.Close()) }()
	leftInfo, err := left.Stat()
	if err != nil {
		return false, err
	}
	rightInfo, err := right.Stat()
	if err != nil || leftInfo.Size() != rightInfo.Size() {
		return false, err
	}
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errLeft := io.ReadFull(left, x)
		m, errRight := io.ReadFull(right, y)
		if !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		if errLeft == io.EOF || errLeft == io.ErrUnexpectedEOF {
			return true, nil
		}
		if err := errors.Join(errLeft, errRight); err != nil {
			return false, err
		}
	}
}

func printable(text string) string {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return strconv.Quote(text)
	}
	return text
}

func ignoredReason(holds []string) string {
	names := make([]string, min(len(holds), namedIgnoredLimit))
	for i := range names {
		names[i] = printable(holds[i])
	}
	shown := strings.Join(names, ", ")
	if len(holds) > namedIgnoredLimit {
		shown += " and more"
	}
	return "removing it would lose ignored files: " + shown
}
