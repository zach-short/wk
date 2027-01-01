package disk

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/zach-short/wk/internal/procs"
)

// Plan is one dry run, kept in <dir>/plans/<id>.json. Applying it re-checks every action, so an
// old plan can only do less than it says.
type Plan struct {
	ID     string    `json:"id"`
	Made   time.Time `json:"made"`
	Roots  []string  `json:"roots"`
	FreeMB int       `json:"free_mb"`
	Remove []Item    `json:"remove"`
	Kept   []Item    `json:"kept"`
}

// Item is one piece of build output and the verdict on it.
type Item struct {
	N      int    `json:"n,omitempty"`
	Path   string `json:"path"`
	Run    string `json:"run,omitempty"`
	Kind   Kind   `json:"kind"`
	Size   Size   `json:"size"`
	Reason string `json:"reason"`
	Dev    int64  `json:"dev,omitempty"`
	Ino    uint64 `json:"ino,omitempty"`
}

// inodeBytes is the metadata one file or folder of a clone costs: 32,220 KiB came back when a
// cloned node_modules of 96,631 entries was deleted from an empty APFS image (2026-12-22).
const inodeBytes = 341

// Estimate is what deleting the item should give back: blocks nothing shares, plus metadata.
func (i Item) Estimate() int64 { return i.Size.Private + (i.Size.Files+i.Size.Dirs)*inodeBytes }

// Cleaner plans and applies. Open and Now are replaced in tests.
type Cleaner struct {
	led    *Ledger
	Open   func() ([]procs.Proc, error)
	Now    func() time.Time
	last   []procs.Proc
	lastAt time.Time
}

func NewCleaner(l *Ledger) *Cleaner { return &Cleaner{led: l, Open: procs.Open, Now: time.Now} }

// evidence is what one pass reads once and asks about every item.
type evidence struct {
	protect []string
	runs    []Run
	open    []procs.Proc
	live    []Record
	links   []link
}

type link struct{ from, to string }

type found struct {
	path string
	kind Kind
}

// Plan finds build output under roots and judges each piece. It changes nothing but its own file.
func (c *Cleaner) Plan(roots []string) (Plan, error) {
	c.led.makeRoom()
	p := Plan{Made: c.Now()}
	var items []found
	var links []link
	var err error
	if p.Roots, err = outermost(roots); err != nil {
		return p, err
	}
	for _, root := range c.around(p.Roots) {
		f, l := discover(root)
		items, links = append(items, f...), append(links, l...)
	}
	items = slices.DeleteFunc(items, func(f found) bool {
		return !slices.ContainsFunc(p.Roots, func(r string) bool { return inside(r, f.path) })
	})
	ev, err := c.gather(links)
	if err != nil {
		return p, err
	}
	if p.FreeMB, err = c.led.free(); err != nil {
		return p, err
	}
	if err := c.placeAll(&p, items, ev); err != nil {
		return p, err
	}
	for _, list := range [][]Item{p.Remove, p.Kept} {
		sort.Slice(list, func(a, b int) bool {
			if x, y := list[a].Estimate(), list[b].Estimate(); x != y {
				return x > y
			}
			return list[a].Path < list[b].Path
		})
	}
	for i := range p.Remove {
		p.Remove[i].N = i + 1
	}
	return p, c.save(&p)
}

// outermost resolves roots and drops one inside another, whose output would be listed twice.
func outermost(roots []string) ([]string, error) {
	var out []string
	for _, r := range roots {
		root, err := realDir(r)
		if err != nil {
			return nil, err
		}
		out = append(out, root)
	}
	sort.Strings(out)
	out = slices.Compact(out)
	return slices.DeleteFunc(slices.Clone(out), func(r string) bool {
		return slices.ContainsFunc(out, func(o string) bool { return o != r && inside(o, r) })
	}), nil
}

// around widens each root to the registered run it is in, because another tree of the same run can
// link to the output. A link from anywhere else on the disk is not seen.
func (c *Cleaner) around(roots []string) []string {
	runs, err := c.led.allRuns()
	if err != nil {
		return roots // gather reads them again and reports it
	}
	var wide []string
	for _, root := range roots {
		for _, r := range runs {
			if inside(r.Root, root) {
				root = r.Root
			}
		}
		wide = append(wide, root)
	}
	sort.Strings(wide)
	return slices.Compact(wide)
}

// judgeWorkers keeps the size scans off most of the cores: a plan runs beside the jobs.
const judgeWorkers = 6

func (c *Cleaner) placeAll(p *Plan, items []found, ev evidence) error {
	parts := make([]Plan, judgeWorkers)
	errs := make([]error, judgeWorkers)
	next := make(chan found)
	var wg sync.WaitGroup
	for w := range judgeWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range next {
				if errs[w] == nil {
					errs[w] = c.place(&parts[w], f, ev)
				}
			}
		}()
	}
	for _, f := range items {
		next <- f
	}
	close(next)
	wg.Wait()
	for _, part := range parts {
		p.Remove, p.Kept = append(p.Remove, part.Remove...), append(p.Kept, part.Kept...)
	}
	return errors.Join(errs...)
}

// place judges f and lists it. A build that must stay can still have a cache that may go, so its
// cache is judged alone then, and only then: a build that goes takes its cache with it.
func (c *Cleaner) place(p *Plan, f found, ev evidence) error {
	it, keep, err := c.judge(f, ev)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // a job removed it while this pass ran
	}
	if err != nil {
		return err
	}
	if !keep {
		p.Remove = append(p.Remove, it)
		return nil
	}
	cache := found{filepath.Join(f.path, "cache"), KindNextCache}
	if f.kind != KindNextBuild || !isDir(cache.path) {
		p.Kept = append(p.Kept, it)
		return nil
	}
	if err := c.place(p, cache, ev); err != nil {
		return err
	}
	if sub, err := Scan(cache.path); err == nil {
		it.Size.subtract(sub) // the cache has its own line, so no byte is listed twice
	}
	p.Kept = append(p.Kept, it)
	return nil
}

// discover walks root for build output and for symlinks. It follows no symlink, crosses no mount
// and does not look inside a piece it recognized.
func discover(root string) (items []found, links []link) {
	dev := deviceOf(root)
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		n := make(names, len(entries))
		for _, e := range entries {
			n[e.Name()] = e
		}
		if k := kindOf(dir, n); k != "" {
			items = append(items, found{dir, k})
			continue
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				if to, err := truePath(path); err == nil {
					links = append(links, link{path, to})
				}
			case e.IsDir() && e.Name() != ".git" && deviceOf(path) == dev:
				stack = append(stack, path)
			}
		}
	}
	return items, links
}

func deviceOf(path string) int64 {
	dev, _, _ := identity(path)
	return dev
}

func identity(path string) (dev int64, ino uint64, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("%s: no inode", path)
	}
	return int64(st.Dev), st.Ino, nil
}

func (c *Cleaner) gather(links []link) (evidence, error) {
	ev := evidence{links: links}
	var err error
	if ev.protect, err = c.protected(); err != nil {
		return ev, err
	}
	if ev.open, err = c.openFiles(openStale); err != nil {
		return ev, err
	}
	err = c.led.withLock(func() error {
		if ev.live, err = c.led.sweep(); err != nil {
			return err
		}
		ev.runs, err = c.led.allRuns()
		return err
	})
	return ev, err
}

// protected resolves disk.toml's protect list as every other path is resolved. A path that is not
// there stops the cleanup, because a typing mistake would otherwise protect nothing and say nothing.
func (c *Cleaner) protected() ([]string, error) {
	var out []string
	for _, p := range c.led.cfg.Protect {
		real, err := truePath(p)
		if err != nil {
			return nil, fmt.Errorf("disk.toml protects a path that cannot be read; correct it or take it out: %w", err)
		}
		out = append(out, real)
	}
	return out, nil
}

// openStale is how old a list of open files may be for the first check of an item. The check after
// the move always takes a new one, so this only saves a second lsof for the next item.
const openStale = 5 * time.Second

func (c *Cleaner) openFiles(maxAge time.Duration) ([]procs.Proc, error) {
	if c.last != nil && maxAge > 0 && time.Since(c.lastAt) < maxAge {
		return c.last, nil
	}
	at := time.Now()
	list, err := c.Open()
	if err == nil {
		c.last, c.lastAt = list, at
	}
	return list, err
}

func (l *Ledger) allRuns() ([]Run, error) {
	paths, err := filepath.Glob(filepath.Join(l.cfg.Dir, "runs", "*"+recordSuffix))
	if err != nil {
		return nil, err
	}
	var runs []Run
	for _, p := range paths {
		var r Run
		if err := readJSON(p, &r); err != nil {
			return nil, err
		}
		if r.current() {
			runs = append(runs, r)
		}
	}
	return runs, nil
}

// judge collects every reason to keep f. A kept item is sized too, because that is what tells the
// owner where the disk went, except a node_modules: it is nearly all clones, and sizing the 629 of
// one night took four of the plan's four and a half minutes (2026-12-22).
func (c *Cleaner) judge(f found, ev evidence) (it Item, keep bool, err error) {
	it = Item{Path: f.path, Kind: f.kind}
	if it.Dev, it.Ino, err = identity(f.path); err != nil {
		return it, true, err
	}
	run, reasons := c.ownership(f, ev)
	it.Run = run
	reasons = append(reasons, c.inUse(f, run, ev)...)
	if odd := stranger(f.path, f.kind); odd != "" {
		reasons = append(reasons, "it also holds "+odd+", which is not part of a "+string(f.kind))
	}
	if why := gitKeeps(f.path, f.kind); why != "" {
		reasons = append(reasons, why)
	}
	if len(reasons) == 0 || f.kind != KindNodeModules {
		if it.Size, err = Scan(f.path); err != nil {
			return it, true, err
		}
		reasons = append(reasons, c.contents(f.kind, it.Size)...)
	}
	if len(reasons) > 0 {
		it.Reason = strings.Join(reasons, "; ")
		return it, true, nil
	}
	it.Reason = "its run is done or lets caches go, nothing has it open, and " + remake[f.kind]
	return it, false, nil
}

// contents is the reasons that only a full read of the item can give.
func (c *Cleaner) contents(kind Kind, s Size) (reasons []string) {
	quiet := c.quiet()
	if kind == KindGoCache {
		quiet += goMarkEvery // a build that used an entry may have left its time an hour old
	}
	if age := c.Now().Sub(s.Newest); age < quiet {
		reasons = append(reasons, fmt.Sprintf("it changed %d minutes ago, under the %d it must be quiet", int(age.Minutes()), int(quiet.Minutes())))
	}
	if s.Repos > 0 {
		reasons = append(reasons, "there is a git checkout in it")
	}
	if s.Bundles > 0 && kind != KindNodeModules {
		reasons = append(reasons, "there is a built app or archive in it")
	}
	if s.Work > 0 && kind != KindNodeModules {
		reasons = append(reasons, "there is a patch, a database or a signing key in it")
	}
	if s.Mounts > 0 {
		reasons = append(reasons, "another volume is mounted in it")
	}
	if s.Unread > 0 {
		reasons = append(reasons, fmt.Sprintf("%d entries in it could not be read", s.Unread))
	}
	return reasons
}

func (c *Cleaner) quiet() time.Duration { return time.Duration(c.led.cfg.QuietMin) * time.Minute }

// ownership finds every registered run around path. A nested run answers for its own files, and a
// run around it can still keep them.
func (c *Cleaner) ownership(f found, ev evidence) (root string, reasons []string) {
	path := f.path
	for _, p := range ev.protect {
		if overlaps(p, path) {
			reasons = append(reasons, "disk.toml protects "+p)
		}
	}
	for _, r := range ev.runs {
		if !overlaps(r.Root, path) {
			continue
		}
		if inside(r.Root, path) && len(r.Root) > len(root) {
			root = r.Root
		}
		if why := r.protectedBy(f); why != "" {
			reasons = append(reasons, why)
		}
	}
	if root == "" {
		reasons = append(reasons, "no registered run owns it")
	}
	return root, reasons
}

// inUse asks about the project around the output as well as the output: a server that was started
// from web/ reads .next only when a request comes, and holds nothing in it open until then.
func (c *Cleaner) inUse(f found, run string, ev evidence) []string {
	var reasons []string
	project := projectOf(f)
	if !lsofPrints(project) {
		reasons = append(reasons, "its path has characters lsof does not print as they are, so nothing can show that it is unused")
	}
	if live := procs.In(ev.open, project); len(live) > 0 {
		reasons = append(reasons, fmt.Sprintf("process %s has %s open", live[0], live[0].Cwd))
	}
	for _, r := range ev.live {
		if r.Unreadable {
			reasons = append(reasons, "the live claim "+r.ID+" cannot be read, so its job may use it")
		} else if r.uses(f, project, run) {
			reasons = append(reasons, fmt.Sprintf("job %d has disk reserved for %s", r.Holder.PID, r.Workspace))
		}
	}
	for _, l := range ev.links {
		if inside(f.path, l.to) {
			reasons = append(reasons, l.from+" links to it")
			break
		}
	}
	return reasons
}

// uses is wide for a Go cache: go keeps no file in it open between two steps, and a script can name
// it where wk does not see it. So any job in the same run keeps it.
func (r Record) uses(f found, project, run string) bool {
	if f.kind == KindGoCache && (r.GoCache == f.path || run != "" && inside(run, r.Workspace)) {
		return true
	}
	return r.Workspace != "" && overlaps(project, r.Workspace)
}

// lsofPrints is false for the characters lsof writes as an escape, such as \n or \xNN.
func lsofPrints(path string) bool {
	return !strings.ContainsFunc(path, func(r rune) bool {
		return r == '\\' || r == unicode.ReplacementChar || !unicode.IsPrint(r) || r > unicode.MaxLatin1 && !unicode.In(r, unicode.L, unicode.M, unicode.N)
	})
}

func projectOf(f found) string {
	switch f.kind {
	case KindGoCache:
		return f.path
	case KindXcodeInter:
		if dd := derivedDataOf(f.path); dd != "" {
			return dd
		}
	}
	if top, err := gitRead(filepath.Dir(f.path), "rev-parse", "--show-toplevel"); err == nil && top != "" {
		return top
	}
	if f.kind == KindNextCache {
		return filepath.Dir(filepath.Dir(f.path)) // web/ of web/.next/cache
	}
	return filepath.Dir(f.path)
}

func (c *Cleaner) save(p *Plan) error {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	p.ID = p.Made.Format("20060102-150405-") + hex.EncodeToString(b[:])
	dir := filepath.Join(c.led.cfg.Dir, "plans")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, p.ID+recordSuffix), p)
}
