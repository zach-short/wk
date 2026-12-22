package disk

import (
	"os"
	"time"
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
	start, ok := startOf(pid)
	return Owner{PID: pid, Start: start}, ok
}

func self() Owner {
	o, _ := OwnerOf(os.Getpid())
	return o
}

// Alive is false for a dead process and for another process that was given the same pid.
func (o Owner) Alive() bool {
	now, ok := OwnerOf(o.PID)
	return ok && now.Start.Equal(o.Start)
}

func (o Owner) is(pid int) bool { return o.PID == pid && o.Alive() }
