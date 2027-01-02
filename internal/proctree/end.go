package proctree

import (
	"slices"
	"syscall"
	"time"
)

const (
	endPoll = 50 * time.Millisecond
	// killWait is how long a process may take to leave the table after SIGKILL.
	killWait = time.Second
)

// Ending is what became of the processes that End asked to stop.
type Ending struct {
	Stopped []Process // gone after SIGTERM
	Killed  []Process // needed SIGKILL
	Left    []Process // still there after SIGKILL
}

// Count is how many processes End found and stopped.
func (e Ending) Count() int { return len(e.Stopped) + len(e.Killed) }

// Choice says which owned processes End acts on.
type Choice struct {
	Root     bool // also the root, for a root that nothing waits for
	Detached bool // also those in a session of their own
}

// End asks the chosen processes to stop, and kills those that still run after grace or as soon as
// now is closed or sent on.
func (t *Tree) End(which Choice, grace time.Duration, now <-chan struct{}) (Ending, error) {
	var asked []Process
	left, err := t.sweep(which, syscall.SIGTERM, &asked, grace, now)
	if err != nil {
		return Ending{}, err
	}
	var e Ending
	var killed []Process
	if len(left) > 0 {
		if e.Left, err = t.sweep(which, syscall.SIGKILL, &killed, killWait, nil); err != nil {
			return Ending{}, err
		}
	}
	for _, p := range asked {
		switch {
		case contains(e.Left, p):
		case contains(killed, p):
			e.Killed = append(e.Killed, p)
		default:
			e.Stopped = append(e.Stopped, p)
		}
	}
	return e, nil
}

// sweep sends sig once to each owned process, including one that appears while it waits, until
// none is left or wait is over. Each signal follows a reading of the table that showed the same
// process.
func (t *Tree) sweep(which Choice, sig syscall.Signal, sent *[]Process, wait time.Duration, now <-chan struct{}) ([]Process, error) {
	deadline := time.After(wait)
	for {
		if err := t.Observe(); err != nil {
			return nil, err
		}
		if err := t.Adopt(); err != nil {
			return nil, err
		}
		left, err := t.chosen(which)
		if err != nil || len(left) == 0 {
			return nil, err
		}
		for _, p := range left {
			if contains(*sent, p) {
				continue
			}
			// A process that ended since the reading is what was asked for.
			_ = t.host.Signal(p.PID, sig)
			*sent = append(*sent, p)
		}
		select {
		case <-time.After(endPoll):
		case <-deadline:
			return t.chosen(which)
		case <-now:
			return t.chosen(which)
		}
	}
}

func (t *Tree) chosen(which Choice) ([]Process, error) {
	all, err := t.living(which.Root)
	if which.Detached || err != nil {
		return all, err
	}
	// The root is the run itself, whatever session it has moved to.
	return slices.DeleteFunc(all, func(p Process) bool { return p.PID != t.root && t.Detached(p) }), nil
}

func contains(list []Process, p Process) bool {
	for _, q := range list {
		if q.same(p) {
			return true
		}
	}
	return false
}
