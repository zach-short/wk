package slot

import (
	"context"
	"fmt"
	"os"
	"syscall"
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
	goCache string
	claim   *disk.Reservation
	freeWas int
}

// ScratchEnv names the scratch folder to the command, only under wk run --scratch.
const ScratchEnv = "WK_SCRATCH"

// needScratch comes before every other check, also for a run inside a run. A scratch volume that
// is not there is the one disk problem that does not fail open: running on would write to the
// internal disk what the owner sent elsewhere.
//
// It is asked twice, before the wait and again right before the command starts, because a drive can
// be unplugged while the run is in the queue.
func (r *runner) needScratch(testWrite bool) (code int, ended bool) {
	if !r.opts.Scratch {
		return 0, false
	}
	cfg, _, err := disk.Load(r.opts.Home)
	if err == nil && cfg.Scratch.Path == "" {
		err = fmt.Errorf("--scratch needs a [scratch] table in %s/disk.toml", r.opts.Home)
	}
	if err == nil {
		err = cfg.Scratch.CheckVolume()
	}
	if err == nil && testWrite {
		var sig syscall.Signal
		if sig, err = r.probeScratch(cfg.Scratch); sig != 0 {
			o := signalOutcome(sig)
			r.logRun(o, 0)
			return r.endBy(o), true
		}
	}
	if err != nil {
		r.say("not started: %v", err)
		return exitTempFail, true
	}
	if v, _ := envValue(r.env, ScratchEnv); v != cfg.Scratch.Path {
		r.env = append(r.env, ScratchEnv+"="+cfg.Scratch.Path)
	}
	return 0, false
}

// probeScratch tests a write on the scratch volume, which can block, and stops the test as soon as
// a signal ends the run. It returns that signal.
func (r *runner) probeScratch(s disk.Scratch) (syscall.Signal, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Probe(ctx, r.opts.ScratchProbe) }()
	for {
		select {
		case err := <-done:
			return pendingSignal(r.sigs), err
		case sig := <-r.sigs:
			if sig != syscall.SIGPIPE {
				cancel()
				<-done
				return sig.(syscall.Signal), nil
			}
		}
	}
}

// pendingSignal is a signal that arrived while no command could receive it. supervise would read it
// later and not send on a terminal's SIGINT, which came before the command was running.
func pendingSignal(sigs <-chan os.Signal) syscall.Signal {
	for {
		select {
		case sig := <-sigs:
			if sig != syscall.SIGPIPE {
				return sig.(syscall.Signal)
			}
		default:
			return 0
		}
	}
}

// openSpace refuses only a request that no cleanup could ever make fit. It would keep its turn in
// the queue for good, and every later run of its class would wait behind it.
func (r *runner) openSpace() (code int, ended bool) {
	cfg, found, err := disk.Load(r.opts.Home)
	switch {
	case err != nil:
		r.warn("disk space not reserved: " + err.Error())
	case found:
		r.space = &space{ledger: disk.NewLedger(cfg, r.opts.DiskFree), cfg: cfg, class: r.opts.Class, need: cfg.Need(r.opts.Class, r.opts.DiskMB),
			goCache: disk.GoCacheOf(r.argv, r.env)}
		if cfg.NeverFits(r.space.need) {
			r.say("not started: %d MB and the %d MB floor are more than the whole volume", r.space.need, cfg.FloorMB)
			return exitTempFail, true
		}
	}
	return 0, false
}

// take claims the run's space, or puts the reading that refused it in st. An error admits the run
// without a claim, and notePass reports it once.
func (s *space) take(rec record, st *waitState) bool {
	if s == nil || s.claim != nil {
		return true
	}
	claim, reading, err := s.ledger.Reserve(disk.Job{Class: s.class, NeedMB: s.need, Workspace: rec.Workspace, Command: rec.Command, GoCache: s.goCache})
	if err != nil {
		st.diskErr = err
		return true
	}
	s.claim, s.freeWas = claim, reading.FreeMB
	st.diskLow, st.disk, st.diskNeed = claim == nil, reading, s.need
	if st.diskLow {
		st.blocked = blockedByDisk
	}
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

// started ties the place and the claim to the command, so that both outlive a wk run that is
// killed alone.
func (r *runner) started(p *os.Process) {
	if r.held != nil {
		if err := r.held.noteCommand(p.Pid, r.own.mark); err != nil {
			r.warn("slot place not tied to the command: " + err.Error())
		}
	}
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
		r.noteBlocked(st, ok)
		r.notePass(q, st, pass, ok)
		if ok {
			return 0, false
		}
		if end := r.pause(q, st, start, maxWait, sigs); end != nil {
			return r.endBy(*end), true
		}
	}
}

// boundGoCache keeps the Go build cache the command named under go_cache.max_mb.
func (r *runner) boundGoCache() {
	if r.space == nil {
		return
	}
	freed, err := r.space.ledger.BoundGoCache(r.space.goCache, time.Now())
	if err != nil {
		r.warn("go cache not trimmed: " + err.Error())
	}
	if freed > 0 {
		r.say("evicted %s of old entries from %s", disk.GiB(freed), r.space.goCache)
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
