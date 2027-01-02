package slot

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/zach-short/wk/internal/proctree"
)

const (
	// The first look comes soon, because a command often starts its servers and leaves at once.
	ownFirst = 100 * time.Millisecond
	ownEvery = time.Second
	// leftGrace is shorter than the 5 s an assignment harness gives a stopped run before it kills
	// the run's whole process group.
	leftGrace   = 3 * time.Second
	namedAtMost = 5
)

// ownership is what one run knows about the processes its command started.
type ownership struct {
	mark      string
	tree      *proctree.Tree
	cancelled syscall.Signal
	fault     error
	ended     int
	left      []proctree.Process
}

func newOwnership() ownership {
	return ownership{mark: fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())}
}

func cancels(s os.Signal) bool {
	switch s {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT:
		return true
	}
	return false
}

func (r *runner) processHost() proctree.Host {
	if r.opts.Processes != nil {
		return r.opts.Processes
	}
	return proctree.System{}
}

func (r *runner) follow(child *os.Process) {
	r.own.tree = proctree.New(r.processHost(), child.Pid, r.own.mark, os.Getuid())
	r.look()
}

func (r *runner) look() {
	if err := r.own.tree.Observe(); err != nil {
		r.own.fault = err
	}
}

// supervise passes signals to the command and keeps watching what it starts, until done. It looks
// before it relays a cancel, while the command is still the parent of what it started.
func (r *runner) supervise(p *os.Process, sigs <-chan os.Signal, done <-chan struct{}) {
	timer := time.NewTimer(ownFirst)
	defer timer.Stop()
	for {
		select {
		case <-done:
			return
		case <-timer.C:
			r.look()
			timer.Reset(ownEvery)
		case s := <-sigs:
			r.signaled = r.signaled || s != syscall.SIGPIPE
			if cancels(s) {
				r.own.cancelled = s.(syscall.Signal)
				r.look()
			}
			if relays(s, r.opts.Stdin) {
				_ = p.Signal(s)
			}
		}
	}
}

// settle deals with what the command left running. A cancelled run ends it, and so does --reap;
// any other run only says what still runs, because a command may start a server on purpose.
func (r *runner) settle(o outcome, sigs <-chan os.Signal) {
	if s := pendingSignal(sigs); s != 0 {
		r.signaled = true
		if cancels(s) {
			r.own.cancelled = s
		}
	}
	r.look()
	if err := r.own.tree.Adopt(); err != nil {
		r.own.fault = err
	}
	cancelled := r.own.cancelled != 0 && o != (outcome{})
	if cancelled || r.opts.Reap {
		r.end(sigs)
	}
	r.noteLeft()
	if r.own.fault != nil {
		r.warn("processes of this run not all followed: " + r.own.fault.Error())
	}
}

// end stops what outlived the command. A second signal kills what has not stopped yet.
func (r *runner) end(sigs <-chan os.Signal) {
	hurry, stop := make(chan struct{}), make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case s := <-sigs:
				if cancels(s) {
					close(hurry)
					return
				}
			}
		}
	}()
	ending, err := r.own.tree.End(proctree.Choice{Detached: r.opts.Reap}, leftGrace, hurry)
	if err != nil {
		r.own.fault = err
		return
	}
	r.own.ended = ending.Count()
	if r.own.ended > 0 {
		r.say("ended %s that outlived the command: %s", processCount(r.own.ended),
			nameProcesses(append(ending.Stopped, ending.Killed...)))
	}
}

func (r *runner) noteLeft() {
	left, err := r.own.tree.Survivors()
	if err != nil {
		r.own.fault = err
		return
	}
	r.own.left = left
	if len(left) > 0 {
		r.say("still running after the command: %s: %s", processCount(len(left)), nameProcesses(left))
	}
}

func processCount(n int) string {
	if n == 1 {
		return "1 process"
	}
	return fmt.Sprintf("%d processes", n)
}

func nameProcesses(list []proctree.Process) string {
	names := make([]string, 0, namedAtMost+1)
	for i, p := range list {
		if i == namedAtMost {
			names = append(names, fmt.Sprintf("and %d more", len(list)-i))
			break
		}
		names = append(names, fmt.Sprintf("pid %d (%s)", p.PID, p.Name))
	}
	return strings.Join(names, ", ")
}

func (o ownership) logFields() string {
	var b strings.Builder
	if o.ended > 0 {
		fmt.Fprintf(&b, "\tended=%d", o.ended)
	}
	if len(o.left) > 0 {
		fmt.Fprintf(&b, "\tleft=%d", len(o.left))
	}
	return b.String()
}
