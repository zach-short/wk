package slot

import (
	"errors"
	"syscall"

	"github.com/zach-short/wk/internal/disk"
)

// blocker names the rule that keeps a run from starting; empty means none does.
type blocker string

const (
	blockedByPlace blocker = "place"
	// blockedByQueue is a wait behind an earlier run while a place was free.
	blockedByQueue    blocker = "queue"
	blockedByCPU      blocker = "cpu"
	blockedByMemory   blocker = "memory"
	blockedByDisk     blocker = "disk"
	blockedByCheckout blocker = "checkout"
	blockedBySameRun  blocker = "same-run"
)

// Admission says whether a new run of a class would start now.
type Admission struct {
	StartsNow bool    `json:"starts_now"`
	BlockedBy blocker `json:"blocked_by,omitempty"`
}

type probes struct {
	memFree  func() (int, error)
	diskFree func() (int, error)
	cpu      cpuGate
}

// admission answers for a new run from a checkout that holds nothing and waits for nothing. It
// claims nothing.
func (q queue) admission(seen machineSeen, free int, st waitState, diskBlocks func(string) bool) Admission {
	b := q.blockedBy(seen, free, &st)
	if b == "" && diskBlocks(q.class) {
		b = blockedByDisk
	}
	return Admission{StartsNow: b == "", BlockedBy: b}
}

// diskRefuses admits on every fault but a full disk, as a run's own claim does.
func diskRefuses(home string, free func() (int, error)) func(class string) bool {
	return func(class string) bool {
		cfg, found, err := disk.Load(home)
		if err != nil || !found {
			return false
		}
		need := cfg.Need(class, 0)
		if cfg.NeverFits(need) {
			return true
		}
		ok, _, _, err := disk.NewLedger(cfg, free).Status(class, need)
		if err != nil {
			return errors.Is(err, syscall.ENOSPC)
		}
		return !ok
	}
}
