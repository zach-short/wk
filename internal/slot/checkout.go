package slot

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// checkoutOf names a checkout by its root folder's device and inode, because one folder has many
// paths: letter case on APFS, /System/Volumes/Data, and whatever $PWD says.
func checkoutOf(dir string) string {
	root := checkoutRoot(dir)
	if fi, err := os.Stat(root); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
		}
	}
	return root
}

// checkoutRoot gives the git worktree root that holds dir, or dir itself outside git, with
// symlinks resolved.
func checkoutRoot(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			return dir
		}
	}
}

type standing struct {
	ahead      int
	ownHolder  *record
	ownWaiting bool
}

func (s standing) checkoutBlocked() bool { return s.ownHolder != nil || s.ownWaiting }

// standingOf leaves out of the count ahead every earlier waiter that cannot take a place now, so
// it does not hold back the other checkouts. A record with no checkout, from an older wk, always
// counts.
func standingOf(checkout string, holders, earlier []record) standing {
	var s standing
	taken := map[string]bool{}
	for _, h := range holders {
		if h.Checkout == "" {
			continue
		}
		taken[h.Checkout] = true
		if h.Checkout == checkout {
			s.ownHolder = &h
		}
	}
	for _, w := range earlier {
		if w.Checkout == "" || !taken[w.Checkout] {
			s.ahead++
		}
		if w.Checkout != "" {
			taken[w.Checkout] = true
		}
	}
	s.ownWaiting = s.ownHolder == nil && taken[checkout]
	return s
}
