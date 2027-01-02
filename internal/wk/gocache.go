package wk

import (
	"fmt"
	"io"
	"time"

	"github.com/zach-short/wk/internal/disk"
)

// boundDefaultGoCache runs on the schedule and not after a run, because a scan of a large cache
// takes seconds that a slot should not wait for.
func boundDefaultGoCache(home string, now time.Time, out io.Writer) error {
	cfg, found, err := disk.Load(home)
	if err != nil || !found || cfg.GoCache.DefaultMaxMB == 0 {
		return err
	}
	dir, err := disk.DefaultGoCache()
	if err != nil {
		return err
	}
	freed, err := disk.NewLedger(cfg, nil).BoundDefaultGoCache(dir, now)
	if freed > 0 {
		_, _ = fmt.Fprintf(out, "evicted %s of old entries from %s\n", disk.GiB(freed), dir)
	}
	return err
}
