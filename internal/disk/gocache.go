package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// goInUse is how recently an entry may have been used and still be evicted. The go command marks
// each entry it uses, at most once an hour (mtimeInterval in cmd/go/internal/cache), so an entry
// unmarked for two hours belongs to no build that started in the last hour.
const goInUse = 2 * time.Hour

// goTrimEvery spaces out the scans, because a private cache holds tens of thousands of files.
const goTrimEvery = 10 * time.Minute

const goTrimMarker = "wk-trim.txt"

type cacheFile struct {
	path string
	size int64
	used time.Time
}

// TrimGoCache evicts the least recently used entries of the Go build cache at dir until it fits
// in maxMB. A missing entry is only a cache miss to the go command, so this is safe beside a
// running build. It does nothing to a folder that is not a Go build cache.
func TrimGoCache(dir string, maxMB int, now time.Time) (freed int64, err error) {
	if maxMB <= 0 || !isDir(dir) || !isGoCache(dir) {
		return 0, nil
	}
	marker := filepath.Join(dir, goTrimMarker)
	if fi, err := os.Stat(marker); err == nil && now.Sub(fi.ModTime()) < goTrimEvery {
		return 0, nil
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		return 0, err
	}
	files, total, err := goCacheFiles(dir)
	if err != nil {
		return 0, err
	}
	sort.Slice(files, func(a, b int) bool { return files[a].used.Before(files[b].used) })
	for _, f := range files {
		if total <= int64(maxMB)<<20 || now.Sub(f.used) < goInUse {
			break
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return freed, err
		}
		total -= f.size
		freed += f.size
	}
	return freed, nil
}

// goCacheFiles lists only the entries go itself trims: <2 hex digits>/<hash>-a and -d.
func goCacheFiles(dir string) (files []cacheFile, total int64, err error) {
	paths, err := filepath.Glob(filepath.Join(dir, "[0-9a-f][0-9a-f]", "*-[ad]"))
	if err != nil {
		return nil, 0, err
	}
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		files = append(files, cacheFile{p, fi.Size(), fi.ModTime()})
		total += fi.Size()
	}
	return files, total, nil
}

// GoCacheOf finds the cache a command will use. A job started through env -i names it among the
// command's own words, and wk's environment then says nothing about it.
func GoCacheOf(argv, env []string) string {
	for _, list := range [][]string{argv, env} {
		for i := len(list) - 1; i >= 0; i-- {
			if v, ok := strings.CutPrefix(list[i], "GOCACHE="); ok && filepath.IsAbs(v) {
				return v
			}
		}
	}
	return ""
}
