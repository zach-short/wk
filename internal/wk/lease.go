package wk

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/board"
	"github.com/zach-short/wk/internal/daemon"
	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/lease"
)

const ownsColumn = "Files it owns"

const noneRow = "none"

type leaseFile struct {
	Primary   string   `json:"primary"`
	CommonDir string   `json:"common_dir"`
	Roots     []string `json:"roots"`
	lease.Store
}

func leasesPath(state string) string { return filepath.Join(state, "leases.json") }

// loadLeases reads the store without a lock (files decision: readers take none, because every
// write is a rename) and drops every claim whose worktree root is gone.
func loadLeases(state string) (leaseFile, error) {
	var f leaseFile
	if _, err := daemon.LoadJSON(leasesPath(state), &f); err != nil {
		return leaseFile{}, err
	}
	f.reap()
	return f, nil
}

func (f *leaseFile) reap() {
	for root := range f.Workspaces {
		if !exists(root) {
			f.Release(root)
		}
	}
	f.Roots = slices.DeleteFunc(f.Roots, func(r string) bool { return !exists(r) })
}

func (e *Env) Claim(dir, row string, out io.Writer) error {
	root, err := workspaceRoot(dir)
	if err != nil {
		return err
	}
	leases, unread, err := e.rowLeases(root, row)
	if err != nil {
		return err
	}
	for _, u := range unread {
		_, _ = fmt.Fprintf(out, "unread: %s\n", u)
	}
	return e.claimLeases(root, row, leases, out)
}

func (e *Env) ClaimNone(dir string, out io.Writer) error {
	root, err := workspaceRoot(dir)
	if err != nil {
		return err
	}
	return e.claimLeases(root, noneRow, nil, out)
}

func (e *Env) claimLeases(root, row string, leases []string, out io.Writer) error {
	return e.admitLeases(root, func(f *leaseFile) error {
		if ws, ok := f.Workspaces[root]; ok && ws.Row == row && subset(leases, ws.Leases) {
			_, _ = fmt.Fprintf(out, "already claimed: row %s in %s\n", row, root)
			printLeases(out, ws.Leases)
			return nil
		}
		if err := f.Claim(root, row, "", leases); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "claimed: row %s in %s\n", row, root)
		printLeases(out, f.Workspaces[root].Leases)
		return nil
	})
}

func subset(some, all []string) bool {
	for _, s := range some {
		if !slices.Contains(all, s) {
			return false
		}
	}
	return true
}

func printLeases(out io.Writer, leases []string) {
	for _, l := range leases {
		_, _ = fmt.Fprintf(out, "lease: %s\n", l)
	}
}

func (e *Env) LeaseAdd(dir string, paths []string, out io.Writer) error {
	root, err := workspaceRoot(dir)
	if err != nil {
		return err
	}
	var rels []string
	for _, p := range paths {
		_, rel, ok := lease.Resolve([]string{root}, canonical(dir), p)
		if !ok || rel == "." {
			return fmt.Errorf("%s is not a path inside %s", p, root)
		}
		if strings.HasSuffix(p, "/") {
			rel += "/"
		}
		rels = append(rels, rel)
	}
	return e.admitLeases(root, func(f *leaseFile) error {
		if err := f.Add(root, rels); err != nil {
			return err
		}
		printLeases(out, rels)
		return nil
	})
}

func (e *Env) Release(dir string, out io.Writer) error {
	root, err := workspaceRoot(dir)
	if err != nil {
		return err
	}
	return e.changeLeases(root, func(f *leaseFile) error {
		f.Release(root)
		_, _ = fmt.Fprintf(out, "released: %s\n", root)
		return nil
	})
}

func (e *Env) LeaseStatus(out io.Writer) error {
	f, err := loadLeases(e.State)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "leases.enabled = %v\n", e.Cfg.Leases.Enabled)
	roots := slices.Collect(maps.Keys(f.Workspaces))
	slices.SortFunc(roots, func(a, b string) int { return f.Workspaces[a].ClaimedAt.Compare(f.Workspaces[b].ClaimedAt) })
	for _, r := range roots {
		ws := f.Workspaces[r]
		_, _ = fmt.Fprintf(out, "%s  row %s  since %s  %d leases\n", r, ws.Row, ws.ClaimedAt.Local().Format(time.DateTime), len(ws.Leases))
		printLeases(out, ws.Leases)
	}
	if len(roots) == 0 {
		_, _ = fmt.Fprintln(out, "no claims")
	}
	return nil
}

// admitLeases keeps a removal out while the claim is written, because a removal reads the claims.
func (e *Env) admitLeases(root string, change func(*leaseFile) error) error {
	return e.underAdmission(func() error {
		if !exists(root) {
			return fmt.Errorf("%s was set aside by a cleanup; wk gc set-aside lists it", root)
		}
		return e.changeLeases(root, change)
	})
}

func (e *Env) changeLeases(root string, change func(*leaseFile) error) error {
	lock, err := flock.Take(filepath.Join(e.State, "leases.lock"), true, func() { e.say("waiting for leases.lock") })
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	f, err := loadLeases(e.State)
	if err != nil {
		return err
	}
	if f.CommonDir != "" && f.CommonDir != e.Repo.CommonDir {
		return fmt.Errorf("%s belongs to the repository at %s, not %s; two repositories share the name %s", leasesPath(e.State), f.CommonDir, e.Repo.CommonDir, e.Repo.Name)
	}
	if f.Roots, err = worktreeRoots(root); err != nil {
		return err
	}
	f.Primary, f.CommonDir = e.Repo.Primary, e.Repo.CommonDir
	if err := change(&f); err != nil {
		return err
	}
	reapTemps(e.State)
	return daemon.SaveJSON(leasesPath(e.State), f)
}

const staleTemp = time.Minute

func reapTemps(state string) {
	temps, _ := filepath.Glob(filepath.Join(state, ".leases.json.*.tmp"))
	for _, t := range temps {
		if info, err := os.Stat(t); err == nil && time.Since(info.ModTime()) > staleTemp {
			_ = os.Remove(t)
		}
	}
}

func (e *Env) rowLeases(root, row string) (leases, unread []string, err error) {
	path := e.inPrimary(e.Cfg.Leases.Board)
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("leases.board: %w", err)
	}
	cell, err := board.Column(string(text), row, ownsColumn)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	paths, unread := board.Parse(cell)
	var globs []string
	for _, p := range paths {
		if board.IsGlob(p) {
			globs = append(globs, p)
		} else {
			leases = append(leases, p)
		}
	}
	if len(globs) == 0 {
		return leases, unread, nil
	}
	files, err := gitx.Run(root, "ls-files", "-z")
	if err != nil {
		return nil, nil, err
	}
	matched, unmatched := board.Expand(globs, strings.Split(strings.TrimRight(files, "\x00"), "\x00"))
	for _, g := range unmatched {
		unread = append(unread, g+" (matches no tracked file)")
	}
	return append(leases, matched...), unread, nil
}

func workspaceRoot(dir string) (string, error) {
	top, err := gitx.Run(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return canonical(top), nil
}

func worktreeRoots(dir string) ([]string, error) {
	list, err := gitx.Worktrees(dir)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, w := range list {
		if !w.Bare && w.Path != "" {
			roots = append(roots, canonical(w.Path))
		}
	}
	return roots, nil
}

func canonical(p string) string {
	c, _ := kernelPath(p)
	return c
}

const maxLinks = 32

func kernelPath(p string) (string, bool) {
	if !filepath.IsAbs(p) {
		return p, true
	}
	cur, rest, links := "/", strings.Split(p, "/"), 0
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		next, target, isLink := step(cur, c)
		if !isLink {
			cur = next
			continue
		}
		if links++; target == "" || links > maxLinks {
			return p, false
		}
		if !filepath.IsAbs(target) {
			target = cur + "/" + target
		}
		cur, rest = "/", append(strings.Split(target, "/"), rest...)
	}
	return cur, true
}

func step(cur, c string) (next, target string, isLink bool) {
	switch c {
	case "", ".":
		return cur, "", false
	case "..":
		return filepath.Dir(cur), "", false
	}
	next = filepath.Join(cur, c)
	if info, err := os.Lstat(next); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return next, "", false
	}
	target, _ = os.Readlink(next)
	return next, target, true
}
