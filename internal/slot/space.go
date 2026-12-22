package slot

import (
	"fmt"
	"os"
	"time"

	"github.com/zach-short/wk/internal/disk"
)

// space is a run's claim on the disk. It is nil when disk.toml is missing or cannot be used, and
// the run is then admitted by its slot alone, as SB-9 has it for the slots themselves.
type space struct {
	ledger  *disk.Ledger
	cfg     disk.Config
	class   string
	need    int
	claim   *disk.Reservation
	freeWas int
}

// ScratchEnv names the scratch folder to the command, only under wk run --scratch.
const ScratchEnv = "WK_SCRATCH"

// needScratch comes before every other check, also for a run inside a run. A scratch volume that
// is not there is the one disk problem that does not fail open: running on would write to the
// internal disk what the owner sent elsewhere.
func (r *runner) needScratch() (code int, ended bool) {
	if !r.opts.Scratch {
		return 0, false
	}
	cfg, _, err := disk.Load(r.opts.Home)
	if err == nil && cfg.Scratch.Path == "" {
		err = fmt.Errorf("--scratch needs a [scratch] table in %s/disk.toml", r.opts.Home)
	}
	if err == nil {
		err = cfg.Scratch.Check()
	}
	if err != nil {
		r.say("not started: %v", err)
		return exitTempFail, true
	}
	r.env = append(r.env, ScratchEnv+"="+cfg.Scratch.Path)
	return 0, false
}

func (r *runner) openSpace() {
	cfg, found, err := disk.Load(r.opts.Home)
	switch {
	case err != nil:
		r.warn("disk space not reserved: " + err.Error())
	case found:
		r.space = &space{ledger: disk.NewLedger(cfg, r.opts.DiskFree), cfg: cfg, class: r.opts.Class, need: cfg.Need(r.opts.Class, r.opts.DiskMB)}
	}
}

// take claims the run's space, or puts the reading that refused it in st. An error admits the run
// without a claim, and notePass reports it once.
func (s *space) take(rec record, st *waitState) bool {
	if s == nil || s.claim != nil {
		return true
	}
	claim, reading, err := s.ledger.Reserve(s.class, s.need, rec.Workspace, rec.Command)
	if err != nil {
		st.diskErr = err
		return true
	}
	s.claim, s.freeWas = claim, reading.FreeMB
	st.diskLow, st.disk, st.diskNeed = claim == nil, reading, s.need
	return claim != nil
}

func (s *space) release() error {
	if s == nil || s.claim == nil {
		return nil
	}
	claim := s.claim
	s.claim = nil
	return claim.Release()
}

// started ties the claim to the command, so that it outlives a wk run that is killed alone.
func (r *runner) started(p *os.Process) {
	if r.space == nil || r.space.claim == nil {
		return
	}
	if err := r.space.claim.SetChild(p.Pid); err != nil {
		r.warn("disk claim not tied to the command: " + err.Error())
	}
}

// spaceOnly waits for disk space alone, for a run with no slot class of its own.
func (r *runner) spaceOnly(maxWait time.Duration, sigs <-chan os.Signal) (int, bool) {
	if r.space == nil {
		return 0, false
	}
	q := queue{class: "disk"}
	rec, start := r.record(), time.Now()
	for pass := 0; ; pass++ {
		var st waitState
		ok := r.space.take(rec, &st)
		r.waited = time.Since(start)
		r.notePass(q, st, pass, ok)
		if ok {
			return 0, false
		}
		if end := r.pause(q, st, start, maxWait, sigs); end != nil {
			return end.exit(), true
		}
	}
}

// boundGoCache keeps the Go build cache the command named under go_cache.max_mb.
func (r *runner) boundGoCache() {
	if r.space == nil || r.space.cfg.GoCache.MaxMB == 0 {
		return
	}
	dir := disk.GoCacheOf(r.argv, r.env)
	freed, err := disk.TrimGoCache(dir, r.space.cfg.GoCache.MaxMB, time.Now())
	if err != nil {
		r.warn("go cache not trimmed: " + err.Error())
	}
	if freed > 0 {
		r.say("evicted %s of old entries from %s", disk.GiB(freed), dir)
	}
}

// spaceFields is what runs.log keeps about the disk: the claim, and free space before and after,
// from which a class's reserve can be set again later.
func (r *runner) spaceFields() string {
	if r.space == nil || r.space.freeWas == 0 {
		return ""
	}
	after, err := r.space.ledger.Free()
	if err != nil {
		return ""
	}
	return fmt.Sprintf("\tdisk=%d\tfree=%d>%d", r.space.need, r.space.freeWas, after)
}
