//go:build !darwin

package slot

import "errors"

func loadAverage() (float64, error) { return 0, errors.New("no load average on this system") }
