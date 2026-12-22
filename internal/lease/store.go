package lease

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Workspace struct {
	Row       string    `json:"row"`
	Session   string    `json:"session"`
	Leases    []string  `json:"leases"`
	ClaimedAt time.Time `json:"claimed_at"`
}

// Store holds every claim, keyed by worktree root (option H: a builder and its auditor in one
// worktree share a holder). The zero value is empty and ready. A Store is not safe for
// concurrent use; the daemon holds one lock around each operation and the save that follows it.
type Store struct {
	Workspaces map[string]Workspace `json:"workspaces"`
}

func (s *Store) Claim(root, row, session string, leases []string) error {
	root = filepath.Clean(root)
	if ws, ok := s.Workspaces[root]; ok {
		return fmt.Errorf("%s has already claimed row %s; run `wk release` there first", root, ws.Row)
	}
	if err := s.check(root, leases); err != nil {
		return err
	}
	if s.Workspaces == nil {
		s.Workspaces = map[string]Workspace{}
	}
	s.Workspaces[root] = Workspace{
		Row:       row,
		Session:   session,
		Leases:    merge(nil, leases),
		ClaimedAt: time.Now().UTC().Round(0),
	}
	return nil
}

func (s *Store) Add(root string, leases []string) error {
	root = filepath.Clean(root)
	ws, ok := s.Workspaces[root]
	if !ok {
		return fmt.Errorf("%s has not claimed; run `wk claim <row>` there first", root)
	}
	if err := s.check(root, leases); err != nil {
		return err
	}
	ws.Leases = merge(ws.Leases, leases)
	s.Workspaces[root] = ws
	return nil
}

func (s *Store) Release(root string) {
	delete(s.Workspaces, filepath.Clean(root))
}

func (s *Store) Claimed(root string) bool {
	_, ok := s.Workspaces[filepath.Clean(root)]
	return ok
}

func (s *Store) Holder(rel string) (root, row string, ok bool) {
	return s.heldElsewhere("", rel)
}

func (s *Store) heldElsewhere(root, rel string) (holder, row string, ok bool) {
	for _, r := range slices.Sorted(maps.Keys(s.Workspaces)) {
		if r == root {
			continue
		}
		for _, l := range s.Workspaces[r].Leases {
			if touches(l, rel) {
				return r, s.Workspaces[r].Row, true
			}
		}
	}
	return "", "", false
}

func (s *Store) leases(root, rel string) bool {
	for _, l := range s.Workspaces[root].Leases {
		if covers(l, rel) {
			return true
		}
	}
	return false
}

func (s *Store) check(root string, leases []string) error {
	for _, l := range leases {
		if !valid(l) {
			return fmt.Errorf("lease %q is not a clean repository-relative path", l)
		}
		if r, h, ok := s.overlapping(root, l); ok {
			return fmt.Errorf("lease %s overlaps %s, held by row %s in %s", l, h, s.Workspaces[r].Row, r)
		}
	}
	return nil
}

func (s *Store) overlapping(root, l string) (holder, lease string, ok bool) {
	for _, r := range slices.Sorted(maps.Keys(s.Workspaces)) {
		if r == root {
			continue
		}
		for _, h := range s.Workspaces[r].Leases {
			if overlap(l, h) {
				return r, h, true
			}
		}
	}
	return "", "", false
}

func overlap(a, b string) bool {
	ab, bb := strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/")
	return ab == bb || isDir(a) && strings.HasPrefix(bb, ab+"/") || isDir(b) && strings.HasPrefix(ab, bb+"/")
}

func touches(l, rel string) bool {
	return rel == "." || overlap(l, rel+"/")
}

func covers(l, rel string) bool {
	b := strings.TrimSuffix(l, "/")
	return b == rel || isDir(l) && strings.HasPrefix(rel, b+"/")
}

func isDir(l string) bool { return strings.HasSuffix(l, "/") }

func valid(l string) bool {
	b := strings.TrimSuffix(l, "/")
	return b != "" && b != "." && b != ".." && !strings.HasPrefix(b, "/") &&
		!strings.HasPrefix(b, "../") && path.Clean(b) == b
}

func merge(have, add []string) []string {
	out := append(slices.Clone(have), add...)
	slices.Sort(out)
	return append([]string{}, slices.Compact(out)...)
}
