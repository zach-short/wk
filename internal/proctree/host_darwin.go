package proctree

import (
	"fmt"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// From <sys/proc.h>.
const (
	statZombie = 5
	flagTraced = 0x00000800
)

// System is the Mac's own process table.
type System struct{}

func (System) Processes() ([]Process, error) {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, fmt.Errorf("kern.proc.all: %w", err)
	}
	out := make([]Process, len(rows))
	for i, r := range rows {
		started := r.Proc.P_starttime
		out[i] = Process{
			PID:    int(r.Proc.P_pid),
			PPID:   int(r.Eproc.Ppid),
			UID:    int(r.Eproc.Ucred.Uid),
			Start:  time.Unix(started.Sec, int64(started.Usec)*int64(time.Microsecond)),
			Name:   unix.ByteSliceToString(r.Proc.P_comm[:]),
			Zombie: r.Proc.P_stat == statZombie,
			Traced: r.Proc.P_flag&flagTraced != 0,
		}
	}
	return out, nil
}

// Environ gives no error and no entries for a program whose environment macOS keeps to itself.
func (System) Environ(pid int) ([]string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, fmt.Errorf("kern.procargs2 %d: %w", pid, err)
	}
	return parseArgs(raw)
}

func (System) Session(pid int) (int, error) { return unix.Getsid(pid) }

func (System) Signal(pid int, sig syscall.Signal) error { return unix.Kill(pid, sig) }
