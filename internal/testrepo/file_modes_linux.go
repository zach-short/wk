package testrepo

import (
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

var modeCapabilities = []uintptr{unix.CAP_DAC_OVERRIDE, unix.CAP_DAC_READ_SEARCH}

// obeyFileModes starts a test binary that runs as root again without the two capabilities that let
// root pass a file's mode, so that a test which closes a folder tests the same as for a user.
func obeyFileModes() {
	if !IgnoresFileModes() {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, c := range modeCapabilities {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, c, 0, 0, 0); err != nil {
			return
		}
	}
	_ = syscall.Exec("/proc/self/exe", os.Args, os.Environ())
}

func IgnoresFileModes() bool {
	if os.Geteuid() != 0 {
		return false
	}
	for _, c := range modeCapabilities {
		if has, err := unix.PrctlRetInt(unix.PR_CAPBSET_READ, c, 0, 0, 0); err != nil || has != 0 {
			return true
		}
	}
	return false
}
