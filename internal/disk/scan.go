package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Size is a tree's bytes, counted three ways. Allocated counts a cloned block once for every
// clone, as du does. Private counts only blocks no clone or snapshot shares: what deleting the
// tree gives back at once. Hard-linked files are divided by their links.
type Size struct {
	Files     int64     `json:"files"`
	Dirs      int64     `json:"dirs"`
	Logical   int64     `json:"logical"`
	Allocated int64     `json:"allocated"`
	Private   int64     `json:"private"`
	Newest    time.Time `json:"newest"`
	// Mounts and Unread keep a tree from being taken for fully counted when it was not.
	Mounts int64 `json:"mounts,omitempty"`
	// Repos counts .git entries: a checkout inside build output is someone's work.
	Repos int64 `json:"repos,omitempty"`
	// Bundles counts built apps and archives, which can be the only copy of what a phone runs.
	Bundles int64 `json:"bundles,omitempty"`
	// Work counts files of a sort that no build writes among its output.
	Work   int64 `json:"work,omitempty"`
	Unread int64 `json:"unread,omitempty"`
}

func (s *Size) add(o Size) {
	s.Files += o.Files
	s.Dirs += o.Dirs
	s.Logical += o.Logical
	s.Allocated += o.Allocated
	s.Private += o.Private
	s.Mounts += o.Mounts
	s.Unread += o.Unread
	s.Repos += o.Repos
	s.Bundles += o.Bundles
	s.Work += o.Work
	if o.Newest.After(s.Newest) {
		s.Newest = o.Newest
	}
}

func (s *Size) subtract(o Size) {
	s.Files -= o.Files
	s.Dirs -= o.Dirs
	s.Logical -= o.Logical
	s.Allocated -= o.Allocated
	s.Private -= o.Private
}

type entry struct {
	name    string
	dir     bool
	mount   bool
	failed  bool
	links   int64
	logical int64
	alloc   int64
	private int64
	newest  time.Time
}

// Scan sizes root without following a symlink or crossing into another volume.
func Scan(root string) (Size, error) {
	fi, err := os.Lstat(root)
	if err != nil {
		return Size{}, err
	}
	if !fi.IsDir() {
		return Size{}, fmt.Errorf("%s is not a directory", root)
	}
	total := Size{Newest: fi.ModTime()}
	buf := make([]byte, 256<<10)
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		total.Dirs++
		err := readDir(dir, buf, func(e entry) {
			if e.name == ".git" {
				total.Repos++
			}
			if isBundle(e.name) {
				total.Bundles++
			}
			if isWork(e.name) {
				total.Work++
			}
			switch {
			case e.failed:
				total.Unread++
			case e.mount:
				total.Mounts++
			case e.dir:
				stack = append(stack, filepath.Join(dir, e.name))
			default:
				total.add(e.size())
			}
			if e.newest.After(total.Newest) {
				total.Newest = e.newest
			}
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			total.Unread++
		}
	}
	return total, nil
}

func isBundle(name string) bool {
	switch filepath.Ext(name) {
	case ".app", ".xcarchive", ".ipa":
		return true
	}
	return false
}

func isWork(name string) bool {
	switch filepath.Ext(name) {
	case ".patch", ".diff", ".sqlite", ".sqlite3", ".p12", ".p8":
		return true
	}
	return false
}

func (e entry) size() Size {
	n := max(1, e.links)
	return Size{Files: 1, Logical: e.logical / n, Allocated: e.alloc / n, Private: e.private / n}
}
