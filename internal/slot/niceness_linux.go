package slot

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// lowerPriority lowers every thread of wk run, because Linux keeps a niceness for each thread and a
// command inherits that of the thread that starts it. It never raises a priority. A new thread has
// the niceness of the thread that made it, so a pass that changes nothing has seen them all.
func lowerPriority(niceness int) error {
	if niceness == 0 {
		return nil
	}
	for {
		threads, err := os.ReadDir("/proc/self/task")
		if err != nil {
			return err
		}
		changed := false
		for _, thread := range threads {
			id, err := strconv.Atoi(thread.Name())
			if err != nil {
				return err
			}
			lowered, err := lowerThread(id, niceness)
			if err != nil && !errors.Is(err, unix.ESRCH) {
				return err
			}
			changed = changed || lowered
		}
		if !changed {
			return nil
		}
	}
}

func lowerThread(id, niceness int) (lowered bool, err error) {
	raw, err := unix.Getpriority(unix.PRIO_PROCESS, id)
	// The system call gives 20 minus the niceness, which leaves negative numbers to errors.
	if current := 20 - raw; err != nil || current >= niceness {
		return false, err
	}
	return true, unix.Setpriority(unix.PRIO_PROCESS, id, niceness)
}
