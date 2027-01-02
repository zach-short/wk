package slot

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

const (
	sameRunPoll = 100 * time.Millisecond
	// sameRunLimit bounds what a run can lose by waiting for another one that then fails.
	sameRunLimit = 10 * time.Minute
)

// sameRun marks the one run of a cache key. The lock decides, and the kernel drops it when the
// process ends in any way. The file's text only names that process.
type sameRun struct {
	path string
	lock *flock.Lock
}

func (c *gateCache) sameRunPath() string { return filepath.Join(c.dir, c.key+".lock") }

func (c *gateCache) trySameRun() (*sameRun, error) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return nil, err
	}
	lock, ok, err := flock.TryTake(c.sameRunPath(), true)
	if err != nil || !ok {
		return nil, err
	}
	s := &sameRun{path: c.sameRunPath(), lock: lock}
	return s, os.WriteFile(s.path, []byte(strconv.Itoa(os.Getpid())), privateMode)
}

func (c *gateCache) sameRunPID() int {
	data, _ := os.ReadFile(c.sameRunPath())
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

// release removes the file first. A run that opened it just before then locks a file nobody else
// can find, and runs beside the next one, which costs time and nothing else.
func (s *sameRun) release() {
	if s == nil {
		return
	}
	_ = os.Remove(s.path)
	_ = s.lock.Release()
}

// joinSameRun waits while another process runs the same cached command on the same files, so that
// its pass can answer for this run too. A run that did not pass answers for nobody: each run that
// waited for it then runs, and none of them waits a second time.
func (r *runner) joinSameRun(sigs <-chan os.Signal) (code int, ended bool) {
	if r.cache == nil || r.nested() {
		return 0, false
	}
	mine, err := r.cache.trySameRun()
	if mine != nil || err != nil {
		r.leading = mine
		return 0, false
	}
	waiting := r.recordSameRunWait()
	end := r.waitForSameRun(sigs)
	if end == nil {
		r.cache = r.cacheLookup()
		if sig := pendingSignal(sigs); sig != 0 {
			o := signalOutcome(sig)
			end = &o
		}
	}
	waiting.cancel()
	if end != nil {
		r.slotsDir = r.logDir()
		r.logRun(*end, 0)
		return r.endBy(*end), true
	}
	if r.cache != nil && r.cache.hit != nil {
		return r.cachedPass(r.cache.hit), true
	}
	return 0, false
}

func (r *runner) waitForSameRun(sigs <-chan os.Signal) *outcome {
	pid, start := r.cache.sameRunPID(), time.Now()
	r.say("waiting for another run of the same command on the same files; set %s=1 to run it now", NoCacheEnv)
	r.clock.blocked(start, blockedBySameRun)
	defer func() {
		r.clock.stop(time.Now())
		r.joined = time.Since(start)
	}()
	for time.Since(start) < sameRunLimit {
		if end := rest(sameRunPoll, sigs); end != nil {
			return end
		}
		free, err := r.cache.trySameRun()
		if free != nil || err != nil {
			free.release()
			return nil
		}
		if now := r.cache.sameRunPID(); pid == 0 {
			pid = now
		} else if now != 0 && now != pid {
			return nil
		}
	}
	return nil
}

// rest returns early, with the outcome, when a signal ends the run.
func rest(d time.Duration, sigs <-chan os.Signal) *outcome {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return nil
		case s := <-sigs:
			if s != syscall.SIGPIPE {
				o := signalOutcome(s.(syscall.Signal))
				return &o
			}
		}
	}
}
