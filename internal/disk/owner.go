package disk

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Owner names one process for good: macOS gives a pid out again, but not with the same start time.
type Owner struct {
	PID   int       `json:"pid"`
	Start time.Time `json:"start"`
}

// OwnerOf reads pid's start time from the kernel. ok is false when there is no such process.
func OwnerOf(pid int) (o Owner, ok bool) {
	if pid <= 0 {
		return Owner{}, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(kp.Proc.P_pid) != pid || kp.Proc.P_stat == zombie {
		return Owner{}, false
	}
	tv := kp.Proc.P_starttime
	return Owner{PID: pid, Start: time.Unix(tv.Sec, int64(tv.Usec)*1000)}, true
}

// zombie is SZOMB in <sys/proc.h>: the process has ended and only its exit status is left.
const zombie = 5

func self() Owner {
	o, _ := OwnerOf(os.Getpid())
	return o
}

// Alive is false for a dead process and for another process that was given the same pid.
func (o Owner) Alive() bool {
	now, ok := OwnerOf(o.PID)
	return ok && now.Start.Equal(o.Start)
}
