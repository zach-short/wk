package batch

import (
	"time"

	"github.com/zach-short/wk/internal/changeset"
)

func Pick(records []changeset.Record, max int, idle time.Duration, now time.Time) []changeset.Record {
	if max < 1 {
		return nil
	}
	var picked []changeset.Record
	var newest time.Time
	for _, r := range records {
		if len(picked) == max {
			break
		}
		if r.State != changeset.Submitted {
			continue
		}
		picked = append(picked, r)
		if r.At.After(newest) {
			newest = r.At
		}
	}
	if len(picked) == 0 || (len(picked) < max && now.Sub(newest) < idle) {
		return nil
	}
	return picked
}

func Halves(batch []changeset.Record) (first, second []changeset.Record, ok bool) {
	if len(batch) < 2 {
		return batch, nil, false
	}
	mid := (len(batch) + 1) / 2
	return batch[:mid:mid], batch[mid:], true
}
