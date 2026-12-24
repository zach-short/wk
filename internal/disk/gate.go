package disk

import "fmt"

// State is the gate's reading for one request. All sizes are MB.
type State struct {
	FreeMB     int  `json:"free_mb"`
	ReservedMB int  `json:"reserved_mb"`
	SetAsideMB int  `json:"set_aside_mb"`
	OutsideMB  int  `json:"outside_mb"`
	HeadroomMB int  `json:"headroom_mb"`
	FloorMB    int  `json:"floor_mb"`
	ResumeMB   int  `json:"resume_mb"`
	Held       bool `json:"held"`
	Live       int  `json:"live"`
	Full       bool `json:"full,omitempty"`
}

// decide is the whole admission rule, with no clock, file or volume in it. held is the gate's
// remembered side of the hysteresis; the caller stores next.
//
// A reservation counts in full for as long as its job lives, although part of it may already be
// written. That claims too much late in a job, and never too little.
func decide(c Config, class string, need, freeMB int, live []Record, held bool) (ok, next bool, st State) {
	st = State{FreeMB: freeMB, OutsideMB: c.OutsideMB, FloorMB: c.FloorMB, ResumeMB: c.ResumeMB, Live: len(live)}
	byClass := map[string]int{}
	for _, r := range live {
		st.ReservedMB += r.MB
		byClass[r.Class] += r.MB
	}
	for name, cl := range c.Classes {
		if cl.SetAside {
			st.SetAsideMB += max(0, cl.ReserveMB-byClass[name])
		}
	}
	base := freeMB - st.ReservedMB - c.OutsideMB
	st.HeadroomMB = base - st.SetAsideMB
	next = nextHeld(c, st.HeadroomMB, need, held)
	if c.Classes[class].SetAside {
		// The set-aside is this job's own, and a gate shut for the others does not shut it out. The
		// margin for jobs outside wk is there to make the others stop early, so that this one can
		// still start; it does not stop this one too.
		own := max(0, c.Classes[class].ReserveMB-byClass[class])
		next = held && st.HeadroomMB < c.ResumeMB
		st.Held = next
		return base+c.OutsideMB-(st.SetAsideMB-own)-need >= c.FloorMB, next, st
	}
	st.Held = next
	return !next && st.HeadroomMB-need >= c.FloorMB, next, st
}

// nextHeld shuts the gate when a normal-sized job no longer fits above the floor and opens it
// only at resume_mb. A request larger than the whole band waits without shutting the gate, so one
// outsized job cannot stop the small ones.
func nextHeld(c Config, headroom, need int, held bool) bool {
	if held {
		return headroom < c.ResumeMB
	}
	if headroom < c.FloorMB {
		return true
	}
	return need <= c.ResumeMB-c.FloorMB && headroom-need < c.FloorMB
}

// Why is the reason a waiter prints.
func (st State) Why(need int) string {
	if st.Full {
		return fmt.Sprintf("%d MB free, and no space to write the claim down", st.FreeMB)
	}
	s := fmt.Sprintf("%d MB free less %d MB reserved by %d jobs, %d MB set aside and %d MB for jobs outside wk leaves %d MB",
		st.FreeMB, st.ReservedMB, st.Live, st.SetAsideMB, st.OutsideMB, st.HeadroomMB)
	if st.Held {
		return s + fmt.Sprintf("; the gate opens at %d MB", st.ResumeMB)
	}
	return s + fmt.Sprintf("; this job needs %d MB above the %d MB floor", need, st.FloorMB)
}
