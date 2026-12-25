package slot

import (
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
)

const programsShown = 15

type ProgramStats struct {
	Program     string  `json:"program"`
	Runs        int     `json:"runs"`
	RunSeconds  float64 `json:"run_seconds"`
	WaitSeconds float64 `json:"wait_seconds"`
	Nonzero     int     `json:"nonzero"`
}

type Programs []ProgramStats

func programStats(runs []timedRun) Programs {
	byName := map[string]*ProgramStats{}
	for _, tr := range runs {
		name := programName(tr.Command)
		p := byName[name]
		if p == nil {
			p = &ProgramStats{Program: name}
			byName[name] = p
		}
		p.Runs++
		p.RunSeconds += tr.RunSeconds
		p.WaitSeconds += tr.WaitSeconds
		if tr.failed() {
			p.Nonzero++
		}
	}
	out := Programs{}
	for _, p := range byName {
		out = append(out, *p)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].RunSeconds != out[b].RunSeconds {
			return out[a].RunSeconds > out[b].RunSeconds
		}
		return out[a].Program < out[b].Program
	})
	return out
}

func (ps Programs) text(b *strings.Builder) {
	shown := ps[:min(len(ps), programsShown)]
	fmt.Fprintf(b, "\nprograms by run time, %d of %d:\n", len(shown), len(ps))
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(tw, "runs\tnonzero\twait\trun\t  program\n")
	for _, p := range shown {
		_, _ = fmt.Fprintf(tw, "%d\t%d\t%s\t%s\t  %s\n", p.Runs, p.Nonzero, dur(p.WaitSeconds), dur(p.RunSeconds), clip(p.Program))
	}
	_ = tw.Flush()
}
