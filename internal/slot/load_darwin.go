package slot

import (
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// loadAverage decodes struct loadavg: three fixed-point uint32 averages, padding, a long scale.
func loadAverage() (float64, error) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return 0, fmt.Errorf("vm.loadavg: %w", err)
	}
	if len(raw) != 24 {
		return 0, fmt.Errorf("vm.loadavg: %d bytes, not 24", len(raw))
	}
	scale := binary.NativeEndian.Uint64(raw[16:])
	if scale == 0 {
		return 0, errors.New("vm.loadavg: scale 0")
	}
	return float64(binary.NativeEndian.Uint32(raw)) / float64(scale), nil
}
