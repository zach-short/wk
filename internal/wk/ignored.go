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

func (e *Env) ignoredHolds(wt string) ([]string, error) {
	ignored, err := gitx.Ignored(wt)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(ignored))
	for _, entry := range ignored {
		listed[entry] = true
	}
	copied := readCopied(wt)
	var holds []string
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
			rel = filepath.ToSlash(rel)
			cache, err := e.isCache(wt, rel, d)
			switch {
			case err != nil:
				return err
			case cache && d.IsDir():
				return fs.SkipDir
			case cache || d.IsDir():
				return nil
			}
			safe, err := e.survivesRemoval(copied, p, rel, d.Type())
			if err != nil || safe {
				return err
			}
			holds = append(holds, rel)
			if len(holds) > namedIgnoredLimit {
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(holds) > namedIgnoredLimit {
			break
		}
	}
	return holds, nil
}

func underListedDir(entry string, listed map[string]bool) bool {
	for dir := path.Dir(strings.TrimSuffix(entry, "/")); dir != "."; dir = path.Dir(dir) {
		if listed[dir+"/"] {
			return true
		}
	}
	return false
}

func (e *Env) isCache(wt, rel string, d fs.DirEntry) (bool, error) {
	if slices.ContainsFunc(e.Cfg.Template.CloneDirs, func(dir string) bool { return path.Clean(filepath.ToSlash(dir)) == rel }) {
		return true, nil
	}
	dirOrLink := d.IsDir() || d.Type()&fs.ModeSymlink != 0
	switch {
	case dirOrLink && ambiguousCacheDirNames[d.Name()]:
		return ignoredByName(wt, rel)
	case dirOrLink && cacheDirNames[d.Name()]:
		return true, nil
	}
	return !d.IsDir() && slices.ContainsFunc(cacheFilePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, d.Name())
		return matched
	}), nil
}

func ignoredByName(wt, rel string) (bool, error) {
	ignored, err := gitx.IsIgnored(wt, rel)
	if err != nil || !ignored {
		return false, err
	}
	source, pattern, matched, err := gitx.IgnoreRule(wt, rel)
	if err != nil || !matched {
		return false, err
	}
	return namesDirectory(source, pattern, rel), nil
}

func namesDirectory(source, pattern, rel string) bool {
	if strings.HasPrefix(pattern, "!") {
		return false
	}
	body := strings.TrimSuffix(pattern, "/")
	unanchored := strings.TrimPrefix(body, "/")
	name := path.Base(rel)
	if body == name || unanchored == "**/"+name {
		return true
	}
	fromFolder, known := relFromIgnoreFolder(source, rel)
	return known && unanchored == fromFolder && !strings.ContainsAny(fromFolder, `*?[]\`)
}

func relFromIgnoreFolder(source, rel string) (string, bool) {
	switch {
	case filepath.IsAbs(source) || source == ".git/info/exclude" || source == ".gitignore":
		return rel, true
	case path.Base(source) == ".gitignore":
		return strings.CutPrefix(rel, path.Dir(source)+"/")
	}
	return "", false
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
