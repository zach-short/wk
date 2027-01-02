//go:build !darwin && !linux

package wk

import (
	"io/fs"
	"time"
)

// A file whose change time is unknown counts as changed now, so wk deletes nothing.
func changeTime(fs.FileInfo) time.Time { return time.Now() }
