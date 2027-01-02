package slot

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
)

// darwin reports ru_maxrss in bytes; Linux reports it in KiB.
func maxRSSBytesPerUnit() int64 {
	if runtime.GOOS == "linux" {
		return 1024
	}
	return 1
}

// usage is what the kernel charges to the command and to every descendant it waited for.
type usage struct {
	cpu         time.Duration
	maxRSSBytes int64
}

func usageOf(ps *os.ProcessState) *usage {
	u := &usage{cpu: ps.UserTime() + ps.SystemTime()}
	if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
		u.maxRSSBytes = int64(ru.Maxrss) * maxRSSBytesPerUnit()
	}
	return u
}

func (u *usage) cpuSeconds() *float64 {
	if u == nil {
		return nil
	}
	s := u.cpu.Seconds()
	return &s
}

func (u *usage) maxRSSMB() *int {
	if u == nil {
		return nil
	}
	mb := int((u.maxRSSBytes + 1<<19) >> 20)
	return &mb
}

func (u *usage) logFields() string {
	if u == nil {
		return ""
	}
	return fmt.Sprintf("\tcpu=%.1fs\trss=%d", u.cpu.Seconds(), *u.maxRSSMB())
}
