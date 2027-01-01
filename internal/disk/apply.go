package disk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
	"github.com/zach-short/wk/internal/procs"
)

type step string

const (
	stepMoving  step = "moving"  // about to be renamed to Trash
	stepErasing step = "erasing" // every check passed, and the delete may be half done
	stepRemoved step = "removed" // gone from the disk
	stepKept    step = "kept"    // a check failed at the last moment, and it is where it was
)

// entryLine is one line of <dir>/applied/<plan>.jsonl. A line is written before the rename it
// describes, so an interrupted cleanup can always be finished or undone from the journal.
type entryLine struct {
	N       int       `json:"n"`
	Step    step      `json:"step"`
	Path    string    `json:"path"`
	Kind    Kind      `json:"kind,omitempty"`
	Trash   string    `json:"trash,omitempty"`
	Ino     uint64    `json:"ino,omitempty"`
	Private int64     `json:"private,omitempty"`
	Files   int64     `json:"files,omitempty"`
	Newest  time.Time `json:"newest,omitzero"`
	Reason  string    `json:"reason,omitempty"`
	At      time.Time `json:"at"`
}

// Result is what one apply did. Freed sums the private bytes read just before each delete. The
// two free readings include what every other job wrote or removed meanwhile.
type Result struct {
	Plan       string   `json:"plan"`
	Removed    int      `json:"removed"`
	Kept       int      `json:"kept"`
	Finished   int      `json:"finished"` // left over from an interrupted apply
	FreedBytes int64    `json:"freed_bytes"`
	FreeBefore int      `json:"free_before_mb"`
	FreeAfter  int      `json:"free_after_mb"`
	Lines      []string `json:"lines"`
}

// Apply carries out a saved plan. only, when it is not empty, names the actions to take.
func (c *Cleaner) Apply(id string, only []int) (res Result, err error) {
	res.Plan = id
	var p Plan
	if err := readJSON(filepath.Join(c.led.cfg.Dir, "plans", filepath.Base(id)+recordSuffix), &p); err != nil {
		return res, err
	}
	c.led.makeRoom()
	if err := os.MkdirAll(filepath.Join(c.led.cfg.Dir, "applied"), 0o755); err != nil {
		return res, err
	}
	lock, ok, err := flock.TryTake(filepath.Join(c.led.cfg.Dir, "apply.lock"), true)
	if err != nil {
		return res, err
	}
	if !ok {
		return res, errors.New("another cleanup is running")
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	if res.FreeBefore, err = c.led.free(); err != nil {
		return res, err
	}
	err = c.applyAll(p, wanted(only), &res)
	after, freeErr := c.led.free()
	res.FreeAfter = after
	return res, errors.Join(err, freeErr)
}

func wanted(only []int) func(int) bool {
	set := map[int]bool{}
	for _, n := range only {
		set[n] = true
	}
	return func(n int) bool { return len(set) == 0 || set[n] }
}

func (c *Cleaner) applyAll(p Plan, want func(int) bool, res *Result) error {
	done, err := c.finishInterrupted(p.ID, res)
	if err != nil {
		return err
	}
	links := c.linksUnder(p.Roots)
	var errs []error
	for _, it := range p.Remove {
		if !want(it.N) || done[it.N] {
			continue
		}
		if err := c.applyOne(p.ID, it, links, res); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Cleaner) linksUnder(roots []string) []link {
	var all []link
	for _, r := range c.around(roots) {
		_, l := discover(r)
		all = append(all, l...)
	}
	return all
}

// applyOne judges the item again from fresh evidence, moves it aside in its own folder, asks once
// more whether a job claimed, registered or opened it in between, and only then deletes. The move
// is atomic, so no job ever sees half a tree under the real name.
func (c *Cleaner) applyOne(id string, it Item, links []link, res *Result) error {
	now, why, err := c.recheck(it, links)
	if err != nil {
		why = "it could not be checked again: " + err.Error()
	}
	if why != "" {
		return c.keep(id, it, why, res)
	}
	line := entryLine{N: it.N, Step: stepMoving, Path: it.Path, Kind: it.Kind, Ino: it.Ino, Private: now.Size.Private,
		Files: now.Size.Files, Newest: now.Size.Newest,
		Trash: filepath.Join(filepath.Dir(it.Path), fmt.Sprintf(".wk-trash-%s-%d", id, it.N))}
	if err := c.log(id, line); err != nil {
		return err
	}
	if err := os.Rename(it.Path, line.Trash); err != nil {
		return c.keep(id, it, "it could not be moved: "+err.Error(), res)
	}
	if why := c.stillWanted(line); why != "" {
		return c.putBack(id, line, why, res)
	}
	return c.erase(id, line, res)
}

func (c *Cleaner) recheck(it Item, links []link) (Item, string, error) {
	real, err := truePath(it.Path)
	if err != nil {
		return it, "", err
	}
	if real != it.Path {
		return it, "a symlink now leads to it", nil
	}
	if kindOf(it.Path, readNames(it.Path)) != it.Kind {
		return it, "it is no longer a " + string(it.Kind), nil
	}
	ev, err := c.gather(links)
	if err != nil {
		return it, "", err
	}
	now, keep, err := c.judge(found{it.Path, it.Kind}, ev)
	switch {
	case err != nil:
		return now, "", err
	case keep:
		return now, now.Reason, nil
	case now.Dev != it.Dev || now.Ino != it.Ino || now.Size.Files != it.Size.Files || !now.Size.Newest.Equal(it.Size.Newest):
		return now, "it changed after the plan was made", nil
	}
	return now, "", nil
}

// changed compares the folder that was moved with the one that was judged, because another job can
// put a new build under the name between the two. A journal from before Newest was written has none.
func (line entryLine) changed() string {
	_, ino, err := identity(line.Trash)
	if err != nil {
		return "it could not be checked again: " + err.Error()
	}
	if ino != line.Ino {
		return "another folder took its place during the cleanup"
	}
	if line.Newest.IsZero() {
		return ""
	}
	size, err := Scan(line.Trash)
	if err != nil {
		return "it could not be checked again: " + err.Error()
	}
	if size.Files != line.Files || !size.Newest.Equal(line.Newest) {
		return "it changed during the cleanup"
	}
	return ""
}

func (c *Cleaner) openedSince(line entryLine) string {
	open, err := c.openFiles(0)
	if err != nil {
		return "open files could not be listed: " + err.Error()
	}
	for _, dir := range []string{line.Trash, line.Path, projectOf(found{line.Path, line.Kind})} {
		if live := procs.In(open, dir); len(live) > 0 {
			return fmt.Sprintf("process %s opened %s during the cleanup", live[0], live[0].Cwd)
		}
	}
	return ""
}

func (c *Cleaner) erase(id string, line entryLine, res *Result) error {
	line.Step = stepErasing
	if err := c.log(id, line); err != nil {
		return err
	}
	if err := os.RemoveAll(line.Trash); err != nil {
		return fmt.Errorf("%s is partly deleted; apply plan %s again to finish: %w", line.Trash, id, err)
	}
	line.Step = stepRemoved
	res.FreedBytes += line.Private
	res.Removed++
	res.Lines = append(res.Lines, fmt.Sprintf("removed %d %s (%s)", line.N, line.Path, GiB(line.Private)))
	return c.log(id, line)
}

func (c *Cleaner) keep(id string, it Item, why string, res *Result) error {
	res.Kept++
	res.Lines = append(res.Lines, fmt.Sprintf("kept %d %s: %s", it.N, it.Path, why))
	return c.log(id, entryLine{N: it.N, Step: stepKept, Path: it.Path, Reason: why})
}

func (c *Cleaner) journal(id string) string {
	return filepath.Join(c.led.cfg.Dir, "applied", filepath.Base(id)+".jsonl")
}

func (c *Cleaner) log(id string, line entryLine) error {
	line.At = c.Now()
	data, err := json.Marshal(line)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(c.journal(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	// A crash can leave half a line at the end. The blank line keeps this one readable after it.
	_, err = f.Write(append(append([]byte{'\n'}, data...), '\n'))
	return errors.Join(err, f.Sync(), f.Close())
}

// finishInterrupted completes what an earlier apply of this plan left behind. The inode proves that
// a folder moved aside is still that folder. The rest is asked again, because the crash may have
// come before the look for a process that opened it, and its owner may have taken the run back.
func (c *Cleaner) finishInterrupted(id string, res *Result) (map[int]bool, error) {
	last, err := c.readJournal(id)
	if err != nil {
		return nil, err
	}
	done := map[int]bool{}
	for n, line := range last {
		if line.Step == stepRemoved {
			done[n] = true
		}
		if line.Step != stepMoving && line.Step != stepErasing {
			continue
		}
		_, ino, err := identity(line.Trash)
		if errors.Is(err, fs.ErrNotExist) {
			// Either the move never happened, and the item is judged as usual, or the delete had
			// finished and only its last line is missing.
			_, _, err := identity(line.Path)
			done[n] = errors.Is(err, fs.ErrNotExist)
			continue
		}
		if err != nil || ino != line.Ino {
			return nil, fmt.Errorf("%s is not the folder plan %s moved there; look at it by hand", line.Trash, id)
		}
		// Once the delete has begun, what is left is no build any more, and putting it back would
		// hand a broken one to the next job.
		if why := c.stillWanted(line); line.Step == stepMoving && why != "" {
			done[n] = true
			if err := c.putBack(id, line, why, res); err != nil {
				return nil, err
			}
			continue
		}
		if err := c.erase(id, line, res); err != nil {
			return nil, err
		}
		res.Removed--
		res.Finished++
		done[n] = true
	}
	return done, nil
}

// stillWanted looks for open files last: a job that claims after gather has read the claims can
// then still be seen by the folder that it opens.
func (c *Cleaner) stillWanted(line entryLine) string {
	if why := line.changed(); why != "" {
		return why
	}
	ev, err := c.gather(nil)
	if err != nil {
		return "it could not be checked again: " + err.Error()
	}
	f := found{line.Path, line.Kind}
	run, reasons := c.ownership(f, ev)
	if reasons = append(reasons, c.inUse(f, run, ev)...); len(reasons) > 0 {
		return strings.Join(reasons, "; ")
	}
	return c.openedSince(line)
}

// putBack returns a folder to its place, unless something new is there. Then both stay, and the
// journal still says moving, so a later apply asks again.
func (c *Cleaner) putBack(id string, line entryLine, why string, res *Result) error {
	if _, _, err := identity(line.Path); !errors.Is(err, fs.ErrNotExist) {
		res.Kept++
		res.Lines = append(res.Lines, fmt.Sprintf("kept %d %s, and a new %s is in its place: %s", line.N, line.Trash, line.Path, why))
		return nil
	}
	if err := os.Rename(line.Trash, line.Path); err != nil {
		return fmt.Errorf("%s is at %s and could not be put back: %w", line.Path, line.Trash, err)
	}
	return c.keep(id, Item{N: line.N, Path: line.Path}, why, res)
}

func (c *Cleaner) readJournal(id string) (map[int]entryLine, error) {
	data, err := os.ReadFile(c.journal(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	last := map[int]entryLine{}
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var line entryLine
		// A torn last line is a write that a crash cut short, before the rename it announces.
		if json.Unmarshal([]byte(raw), &line) == nil {
			last[line.N] = line
		}
	}
	return last, nil
}

// GiB prints bytes the way every size in the report is printed.
func GiB(b int64) string { return fmt.Sprintf("%.2f GiB", float64(b)/(1<<30)) }
