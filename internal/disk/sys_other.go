//go:build !darwin

package disk

import (
	"errors"
	"time"
)

var errDarwinOnly = errors.New("wk reads disk sizes from APFS, which only macOS has")

func readDir(string, []byte, func(entry)) error { return errDarwinOnly }

func volumeUUID(string) (string, error) { return "", errDarwinOnly }

func startOf(int) (time.Time, bool) { return time.Time{}, false }

func parentOf(int) int { return 0 }

func truePath(string) (string, error) { return "", errDarwinOnly }

func birth(string) (uint64, time.Time, error) { return 0, time.Time{}, errDarwinOnly }
