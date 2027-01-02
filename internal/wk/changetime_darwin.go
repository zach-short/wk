package wk

import (
	"io/fs"
	"syscall"
	"time"
)

// changeTime is the time at which the file, its name or its attributes last changed. A program can
// set the modification time to an old value, but not this one.
func changeTime(info fs.FileInfo) time.Time {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Now()
	}
	return time.Unix(stat.Ctimespec.Unix())
}
