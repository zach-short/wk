package slot

import "fmt"

// CPUStats covers only the runs whose line carries cpu=. The rest are unknown, not zero, so
// TotalHours and MeanCores are null when no run carries it.
type CPUStats struct {
	Runs       int      `json:"runs"`
	TotalHours *float64 `json:"total_hours"`
	MeanCores  *float64 `json:"mean_cores"`
}

func cpuStats(rs []timedRun) CPUStats {
	var known int
	var cpu, ran float64
	for _, tr := range rs {
		if tr.CPUSeconds == nil {
			continue
		}
		known++
		cpu += *tr.CPUSeconds
		ran += tr.RunSeconds
	}
	s := CPUStats{Runs: known}
	if known == 0 {
		return s
	}
	hours := cpu / 3600
	s.TotalHours = &hours
	if ran > 0 {
		cores := cpu / ran
		s.MeanCores = &cores
	}
	return s
}

func (s CPUStats) text(runs int) string {
	if s.TotalHours == nil {
		return "cpu unknown: no run records it"
	}
	cores := "unknown"
	if s.MeanCores != nil {
		cores = fmt.Sprintf("%.1f", *s.MeanCores)
	}
	return fmt.Sprintf("cpu %.2f h over %d of %d runs, mean cores %s", *s.TotalHours, s.Runs, runs, cores)
}
