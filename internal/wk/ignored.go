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
	"strings"

	"github.com/zach-short/wk/internal/gitx"
)

var cacheDirNames = map[string]bool{
	"node_modules": true, ".pnpm-store": true, "Pods": true, ".venv": true, "venv": true,
	"dist": true, "build": true, "target": true, ".build": true, "DerivedData": true,
	".next": true, ".nuxt": true, ".output": true, ".svelte-kit": true, ".astro": true, ".angular": true, ".expo": true,
	".cache": true, ".turbo": true, ".parcel-cache": true, ".vite": true, ".gradle": true,
	"__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, ".tox": true,
	"coverage": true, ".nyc_output": true,
}

var cacheFilePatterns = []string{".DS_Store", "*.pyc", "*.tsbuildinfo", ".eslintcache", "next-env.d.ts"}

const namedIgnoredLimit = 3

func (e *Env) ignoredHolds(wt string) ([]string, error) {
	ignored, err := gitx.Ignored(wt)
	if err != nil {
		return nil, err
	}
	var holds []string
	for _, entry := range ignored {
		err := filepath.WalkDir(filepath.Join(wt, filepath.FromSlash(entry)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(wt, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			switch {
			case e.isCache(rel, d):
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			case d.IsDir():
				return nil
			}
			same, err := sameAsPrimary(p, e.inPrimary(rel), d.Type())
			if err != nil || same {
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

func (e *Env) isCache(rel string, d fs.DirEntry) bool {
	if slices.ContainsFunc(e.Cfg.Template.CloneDirs, func(dir string) bool { return path.Clean(filepath.ToSlash(dir)) == rel }) {
		return true
	}
	if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
		if cacheDirNames[d.Name()] {
			return true
		}
	}
	return !d.IsDir() && slices.ContainsFunc(cacheFilePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, d.Name())
		return matched
	})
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

func ignoredReason(holds []string) string {
	shown := strings.Join(holds[:min(len(holds), namedIgnoredLimit)], ", ")
	if len(holds) > namedIgnoredLimit {
		shown += " and more"
	}
	return "removing it would lose ignored files: " + shown
}
