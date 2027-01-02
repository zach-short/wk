package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Report is wk disk.
type Report struct {
	Volume     string    `json:"volume"`
	State      State     `json:"state"`
	OpenNow    bool      `json:"open"` // a default-sized job would start now
	Claims     []Record  `json:"claims"`
	Runs       []Run     `json:"runs"`
	WriteMBh   int       `json:"write_mb_per_hour"` // falls in free space over the last 3 hours
	SampleSpan float64   `json:"sample_hours"`
	Unfinished []string  `json:"unfinished_cleanups"`
	Scratch    string    `json:"scratch"`
	At         time.Time `json:"at"`
}

const reportWindow = 3 * time.Hour

func (l *Ledger) Report(now time.Time) (Report, error) {
	r := Report{Volume: l.cfg.Path, At: now, Scratch: "internal disk; no scratch volume is configured"}
	var err error
	if r.OpenNow, r.State, r.Claims, err = l.Status("", l.cfg.DefaultMB); err != nil {
		return r, err
	}
	if err := l.withLock(func() (err error) { r.Runs, err = l.allRuns(); return err }); err != nil {
		return r, err
	}
	mb, span := written(l.samples(now.Add(-reportWindow), now))
	if r.SampleSpan = span.Hours(); span >= 10*time.Minute {
		r.WriteMBh = int(float64(mb) / span.Hours())
	}
	if s := l.cfg.Scratch; s.Path != "" {
		r.Scratch = s.Path
		if err := s.Check(); err != nil {
			r.Scratch = scratchFault(err)
		}
	}
	r.Unfinished, err = l.unfinished()
	return r, err
}

func scratchFault(err error) string {
	if errors.Is(err, ErrScratchUnusable) {
		return "UNUSABLE: " + err.Error()
	}
	return "MISSING: " + err.Error()
}

func (l *Ledger) unfinished() ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(l.cfg.Dir, "applied", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	c := NewCleaner(l)
	var ids []string
	for _, p := range paths {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		last, err := c.readJournal(id)
		if err != nil {
			return nil, err
		}
		for _, line := range last {
			if line.Step != stepMoving && line.Step != stepErasing {
				continue
			}
			if _, err := os.Lstat(line.Trash); err == nil {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids, nil
}

func (r Report) Text() string {
	var b strings.Builder
	p := func(format string, args ...any) { _, _ = fmt.Fprintf(&b, format+"\n", args...) }
	s := r.State
	gate := "open"
	if !r.OpenNow {
		gate = "shut"
	}
	p("%s: %s free, gate %s for a new job", r.Volume, mbText(s.FreeMB), gate)
	p("  reserved by %d jobs     %s", s.Live, mbText(s.ReservedMB))
	p("  set aside              %s", mbText(s.SetAsideMB))
	p("  for jobs outside wk    %s", mbText(s.OutsideMB))
	p("  left for a new job     %s (its claim must fit above %s)", mbText(s.HeadroomMB), mbText(s.FloorMB))
	p("scratch: %s", r.Scratch)
	if r.WriteMBh > 0 {
		p("written in the last %.1f h: %s an hour; at that rate the floor is %.1f h away", r.SampleSpan, mbText(r.WriteMBh),
			max(0, float64(s.FreeMB-s.FloorMB))/float64(r.WriteMBh))
	}
	for _, c := range r.Claims {
		p("  claim %s %s %s pid %d for %s: %s", c.ID, orDash(c.Class), mbText(c.MB), c.Holder.PID, r.At.Sub(c.Made).Round(time.Second), c.Command)
	}
	for _, run := range r.Runs {
		p("  run %s %s, owner %s", run.State, run.Root, run.Owner)
	}
	for _, id := range r.Unfinished {
		p("an interrupted cleanup is not finished: wk disk apply %s", id)
	}
	return b.String()
}

func mbText(mb int) string { return fmt.Sprintf("%.1f GiB", float64(mb)/1024) }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Text lists the plan largest first. Only the first keptShown kept items are listed; the saved
// file has them all.
func (p Plan) Text() string {
	var b strings.Builder
	line := func(it Item) {
		n := "    -"
		if it.N > 0 {
			n = fmt.Sprintf("%5d", it.N)
		}
		size := fmt.Sprintf("%9s of %9s", GiB(it.Estimate()), GiB(it.Size.Allocated))
		if it.Size.Dirs == 0 {
			size = "       size not read"
		}
		_, _ = fmt.Fprintf(&b, "%s %s  %-19s %s\n      %s\n", n, size, it.Kind, it.Path, it.Reason)
	}
	_, _ = fmt.Fprintf(&b, "plan %s, dry run: nothing was removed\n", p.ID)
	_, _ = fmt.Fprintf(&b, "remove: %d items, about %s back (estimate: blocks nothing shares, plus metadata)\n", len(p.Remove), GiB(sum(p.Remove)))
	for _, it := range p.Remove {
		line(it)
	}
	_, _ = fmt.Fprintf(&b, "keep: %d items, about %s\n", len(p.Kept), GiB(sum(p.Kept)))
	for _, it := range p.Kept[:min(len(p.Kept), keptShown)] {
		line(it)
	}
	if more := len(p.Kept) - keptShown; more > 0 {
		_, _ = fmt.Fprintf(&b, "      and %d more in the saved plan\n", more)
	}
	if len(p.Remove) > 0 {
		_, _ = fmt.Fprintf(&b, "to carry it out: wk disk apply %s [--only 1,2]\n", p.ID)
	}
	return b.String()
}

const keptShown = 20

func sum(items []Item) (n int64) {
	for _, it := range items {
		n += it.Estimate()
	}
	return n
}

func (r Result) Text() string {
	return fmt.Sprintf("%s\nplan %s: %d removed, %d finished from an interrupted cleanup, %d kept\nfreed %s (private bytes read before each delete)\nvolume free went from %s to %s, with every other job's writes in it\n",
		strings.Join(r.Lines, "\n"), r.Plan, r.Removed, r.Finished, r.Kept, GiB(r.FreedBytes), mbText(r.FreeBefore), mbText(r.FreeAfter))
}
