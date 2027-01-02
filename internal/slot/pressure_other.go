//go:build !darwin

package slot

import "errors"

func memoryPressure() (int, error) { return 0, errors.New("memory pressure needs macOS") }
