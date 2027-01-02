//go:build !darwin && !linux

package disk

import (
	"errors"
	"time"
)

var errUnsupported = errors.New("wk reads disk sizes only on macOS and Linux")

func readDir(string, []byte, func(entry)) error { return errUnsupported }

func volumeUUID(string) (string, error) { return "", errUnsupported }

func startOf(int) (time.Time, bool) { return time.Time{}, false }

func parentOf(int) int { return 0 }

func truePath(string) (string, error) { return "", errUnsupported }

func birth(string) (uint64, time.Time, error) { return 0, time.Time{}, errUnsupported }
