package slot

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// memoryPressure is the kernel's own level: 1 normal, 2 warning, 4 critical.
func memoryPressure() (int, error) {
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return 0, fmt.Errorf("kern.memorystatus_vm_pressure_level: %w", err)
	}
	return int(level), nil
}
