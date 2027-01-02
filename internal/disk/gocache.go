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

// goMarkEvery is how old the time on an entry can be although a build uses it now: the go command
// marks an entry at most once an hour (mtimeInterval in cmd/go/internal/cache).
const goMarkEvery = time.Hour

// goInUse is how recently an entry may have been marked and still be evicted. An entry that goes
// away while a build is using it breaks the link step, so this covers a build of three hours.
const goInUse = goMarkEvery + 3*time.Hour

// goTrimEvery spaces out the scans, because a private cache holds tens of thousands of files.
const goTrimEvery = 10 * time.Minute

const goTrimMarker = "wk-trim.txt"

type cacheFile struct {
	path string
	size int64
	used time.Time
}

// trimGoCache evicts the least recently used entries of the Go build cache at dir until it fits
// in maxMB. It does nothing to a folder that is not a Go build cache. Call it through
// Ledger.BoundGoCache, which leaves a cache alone while another job names it or may use it.
func trimGoCache(dir string, maxMB int, now time.Time) (freed int64, err error) {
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
	files, total := goCacheFiles(dir)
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

// goCacheFiles lists only the files go itself trims: <2 hex digits>/<hash>-a and -d.
func goCacheFiles(dir string) (files []cacheFile, total int64) {
	for name, bucket := range readNames(dir) {
		// go makes no link here, and what a link points at is not this cache.
		if len(name) != 2 || !goCacheNames.MatchString(name) || !bucket.IsDir() {
			continue
		}
		for _, e := range readNames(filepath.Join(dir, name)) {
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() || !goEntryName.MatchString(e.Name()) {
				continue
			}
			files = append(files, cacheFile{filepath.Join(dir, name, e.Name()), fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
	}
	return files, total
}

// BoundGoCache trims the cache at dir unless another live job names it or has an unreadable claim.
func (l *Ledger) BoundGoCache(dir string, now time.Time) (freed int64, err error) {
	return l.boundGoCache(dir, l.cfg.GoCache.MaxMB, now)
}

// BoundDefaultGoCache is BoundGoCache under the limit of the cache that jobs do not name.
func (l *Ledger) BoundDefaultGoCache(dir string, now time.Time) (freed int64, err error) {
	return l.boundGoCache(dir, l.cfg.GoCache.DefaultMaxMB, now)
}

// DefaultGoCache is where the go command keeps its cache when nothing names another place. A
// place set with go env -w is not read.
func DefaultGoCache() (string, error) {
	if dir := os.Getenv("GOCACHE"); filepath.IsAbs(dir) {
		return dir, nil
	}
	caches, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(caches, "go-build"), nil
}

func (l *Ledger) boundGoCache(dir string, maxMB int, now time.Time) (freed int64, err error) {
	if dir == "" || maxMB == 0 {
		return 0, nil
	}
	dir = physical(dir)
	var live []Record
	if err := l.withLock(func() error { live, err = l.sweep(); return err }); err != nil {
		return 0, err
	}
	for _, r := range live {
		if r.Unreadable || r.GoCache == dir && r.Holder.PID != os.Getpid() {
			return 0, nil
		}
	}
	return trimGoCache(dir, maxMB, now)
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
