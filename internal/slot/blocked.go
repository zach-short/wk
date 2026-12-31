package slot

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type blockReason string

const (
	blockedByCheckout blockReason = "checkout"
	blockedByPlaces   blockReason = "places"
	// blockedByTurn is a wait behind an earlier run while a place was free.
	blockedByTurn    blockReason = "turn"
	blockedByMemory  blockReason = "memory"
	blockedByDisk    blockReason = "disk"
	blockedBySameRun blockReason = "same-run"
)

// blockReason names the first rule that refused a pass. The order is the order of queue.pass.
func (st waitState) blockReason() blockReason {
	switch {
	case st.checkoutBlocked():
		return blockedByCheckout
	case st.diskLow:
		return blockedByDisk
	case st.memLow:
		return blockedByMemory
	case st.free <= 0:
		return blockedByPlaces
	}
	return blockedByTurn
}

// waitClock divides a wait by the reason that held at the start of each part of it.
type waitClock struct {
	since  time.Time
	reason blockReason
	spent  map[blockReason]time.Duration
}

func (c *waitClock) blocked(now time.Time, reason blockReason) {
	c.stop(now)
	c.since, c.reason = now, reason
}

func (c *waitClock) stop(now time.Time) {
	if c.reason == "" {
		return
	}
	if c.spent == nil {
		c.spent = map[blockReason]time.Duration{}
	}
	c.spent[c.reason] += now.Sub(c.since)
	c.reason = ""
}

func (c *waitClock) seconds() map[blockReason]float64 {
	out := map[blockReason]float64{}
	for reason, d := range c.spent {
		out[reason] = d.Seconds()
	}
	return out
}

// logPrecision is one step of the times in runs.log. A shorter wait has no reason there.
const logPrecision = 100 * time.Millisecond

func (c *waitClock) logField() string {
	var parts []string
	for _, reason := range slices.Sorted(maps.Keys(c.spent)) {
		if c.spent[reason] >= logPrecision/2 {
			parts = append(parts, fmt.Sprintf("%s:%.1fs", reason, c.spent[reason].Seconds()))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\tblocked=" + strings.Join(parts, ",")
}

func parseBlocked(value string) map[blockReason]float64 {
	out := map[blockReason]float64{}
	for _, part := range strings.Split(value, ",") {
		if reason, spent, ok := strings.Cut(part, ":"); ok {
			out[blockReason(reason)] = durationSeconds(spent)
		}
	}
	return out
}

type BlockedStats struct {
	Reason  string  `json:"reason"`
	Runs    int     `json:"runs"`
	Seconds float64 `json:"seconds"`
}

// blockedStats also totals the waits of the lines that an older wk wrote, which have no reason.
func blockedStats(rs []timedRun) (byReason []BlockedStats, unrecorded float64) {
	var old []float64
	waits := map[blockReason][]float64{}
	for _, tr := range rs {
		if len(tr.Blocked) == 0 {
			old = append(old, tr.WaitSeconds)
		}
		for reason, spent := range tr.Blocked {
			waits[reason] = append(waits[reason], spent)
		}
	}
	byReason = []BlockedStats{}
	for reason, spent := range waits {
		byReason = append(byReason, BlockedStats{Reason: string(reason), Runs: len(spent), Seconds: Distribute(spent).Total})
	}
	slices.SortFunc(byReason, func(a, b BlockedStats) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.Reason, b.Reason))
	})
	return byReason, Distribute(old).Total
}

func (cs ClassStats) blockedText(b *strings.Builder) {
	var parts []string
	for _, r := range cs.Blocked {
		parts = append(parts, fmt.Sprintf("%s %s in %s", r.Reason, dur(r.Seconds), plural(r.Runs, "run")))
	}
	if cs.UnrecordedWait > 0 {
		parts = append(parts, "no reason recorded "+dur(cs.UnrecordedWait))
	}
	if len(parts) > 0 {
		fmt.Fprintf(b, "  waited for: %s\n", strings.Join(parts, "; "))
	}
}
