package slot

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/zach-short/wk/internal/proctree"
)

// StopOptions is one `wk stop`.
type StopOptions struct {
	Home, Dir   string
	PID         int           // the wk run, as wk slots shows it
	AnyCheckout bool          // also stop a run of another checkout than Dir's
	Processes   proctree.Host // nil means the Mac's own process table
}

// Stop ends one run that wk itself recorded and that still is the process it recorded. It gives
// what it did.
func Stop(o StopOptions) (string, error) {
	rec, orphaned, err := findRun(o.Home, o.PID)
	if err != nil {
		return "", err
	}
	if err := o.mayStop(rec); err != nil {
		return "", err
	}
	if !orphaned {
		if err := syscall.Kill(rec.PID, syscall.SIGTERM); err != nil {
			return "", fmt.Errorf("pid %d: %w", rec.PID, err)
		}
		return fmt.Sprintf("asked wk run pid %d to stop", rec.PID), nil
	}
	return o.endCommand(rec)
}

func (o StopOptions) mayStop(rec record) error {
	checkout := rec.Checkout
	if checkout == "" {
		checkout = checkoutOf(rec.Workspace)
	}
	if o.AnyCheckout || checkout == checkoutOf(o.Dir) {
		return nil
	}
	return fmt.Errorf("pid %d belongs to another checkout, %s; --any-checkout stops it all the same", rec.PID, rec.Workspace)
}

// findRun looks for the wk run with that pid among the holders and the waiters of every class.
// orphaned means that it is gone and only its command still runs.
func findRun(home string, pid int) (rec record, orphaned bool, err error) {
	m, found, err := LoadMachine(home)
	if err != nil {
		return record{}, false, err
	}
	if !found {
		return record{}, false, fmt.Errorf("no machine file at %s, so wk recorded no run", machinePath(home))
	}
	for _, name := range m.classNames() {
		q := newQueue(m, name, nil)
		if rec, found, err := q.findSameRunWaiter(pid); err != nil || found {
			return rec, false, err
		}
		paths, err := q.recordPaths()
		if err != nil {
			return record{}, false, err
		}
		for _, path := range paths {
			rec := readRecord(path)
			if rec.PID != pid || pid == os.Getpid() {
				continue
			}
			held, err := heldElsewhere(path)
			switch {
			case err != nil:
				return record{}, false, err
			case held && rec.writerAlive():
				return rec, false, nil
			case !held && rec.commandAlive():
				return rec, true, nil
			}
		}
	}
	return record{}, false, fmt.Errorf("no run with pid %d holds a place or waits for one", pid)
}

func (q queue) recordPaths() ([]string, error) {
	indices, err := q.placeIndices()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, i := range indices {
		paths = append(paths, q.placePath(i))
	}
	tickets, err := q.tickets()
	for _, t := range tickets {
		paths = append(paths, t.path)
	}
	return paths, err
}

// endCommand stops the command of a run whose wk run is gone, and what that command started.
func (o StopOptions) endCommand(rec record) (string, error) {
	host := o.Processes
	if host == nil {
		host = proctree.System{}
	}
	tree := proctree.New(host, rec.Child.PID, rec.Mark, os.Getuid())
	if err := tree.Observe(); err != nil {
		return "", err
	}
	tree.UseSession(rec.Session)
	// Alive now means the tree's root is the recorded process, not a later one with its number.
	if !rec.commandAlive() {
		return "", errors.New("the command ended on its own")
	}
	ending, err := tree.End(proctree.Choice{Root: true}, leftGrace, nil)
	if err != nil {
		return "", err
	}
	if len(ending.Left) > 0 {
		return "", fmt.Errorf("still running: %s", nameProcesses(ending.Left))
	}
	if ending.Count() == 0 {
		return "", errors.New("the command ended on its own")
	}
	said := fmt.Sprintf("ended %s of the gone wk run pid %d: %s", processCount(ending.Count()), rec.PID,
		nameProcesses(append(ending.Stopped, ending.Killed...)))
	spared, err := tree.Survivors()
	if err != nil {
		return "", err
	}
	if len(spared) > 0 {
		said += "\nstill running in a session of their own: " + nameProcesses(spared)
	}
	return said, nil
}
