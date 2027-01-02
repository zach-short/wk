//go:build !linux

package slot

import "golang.org/x/sys/unix"

// lowerPriority changes wk run itself, which the command and all it starts inherit from their
// first instruction. It never raises a priority.
func lowerPriority(niceness int) error {
	if niceness == 0 {
		return nil
	}
	current, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil || current >= niceness {
		return err
	}
	return unix.Setpriority(unix.PRIO_PROCESS, 0, niceness)
}
