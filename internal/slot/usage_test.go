package slot

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// burn keeps one shell busy, then holds it idle, so that CPU time and wall time differ.
const burn = "i=0; while [ $i -lt 200000 ]; do i=$((i+1)); done; sleep 0.2"

func TestRunRecordsWhatTheCommandCost(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	start(t, receiptSpec(f, "heavy"), "sh", "-c", "sh -c '"+burn+"'; true").waitCode(0)

	rc := readReceipt(t, f.path("receipt.json"))
	if rc.CPUSeconds == nil || rc.MaxRSSMB == nil {
		t.Fatalf("no usage in the receipt: %+v", rc)
	}
	if *rc.CPUSeconds < 0.05 || *rc.CPUSeconds > rc.RunSeconds {
		t.Fatalf("cpu %v of run %v: want the grandchild's work and not the sleep", *rc.CPUSeconds, rc.RunSeconds)
	}
	if *rc.MaxRSSMB < 1 || *rc.MaxRSSMB > 512 {
		t.Fatalf("max_rss_mb %d, want a shell's size in MiB", *rc.MaxRSSMB)
	}
	line := strings.Join(f.logLines(runsLog), "\n")
	m := regexp.MustCompile(`\trun=[0-9.]+s\tcpu=([0-9]+\.[0-9])s\trss=([0-9]+)\t`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("runs.log: %q", line)
	}
	cpu, _ := strconv.ParseFloat(m[1], 64)
	if math.Abs(cpu-*rc.CPUSeconds) > 0.05 || m[2] != strconv.Itoa(*rc.MaxRSSMB) {
		t.Fatalf("runs.log %q does not match the receipt %v, %d", line, *rc.CPUSeconds, *rc.MaxRSSMB)
	}
}

func TestRunThatStartsNothingRecordsNoCost(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	start(t, receiptSpec(f, "heavy"), "./bad-interpreter-that-is-not-there").waitCode(exitNotFound)
	rc := readReceipt(t, f.path("receipt.json"))
	if rc.CPUSeconds != nil || rc.MaxRSSMB != nil {
		t.Fatalf("usage for a command that did not start: %+v", rc)
	}
	if log := readFile(t, f.path("receipt.json")); !strings.Contains(log, `"cpu_seconds":null,"max_rss_mb":null`) {
		t.Fatalf("receipt %s", log)
	}
}

func TestRunLogLineReadsWithAndWithoutCost(t *testing.T) {
	t.Parallel()
	old, ok := parseRun("2026-10-20T10:00:00-04:00\tclass=check\tpid=1\texit=0\twait=1.0s\trun=4.0s\tdir=/w\tcmd=go vet")
	if !ok || old.CPUSeconds != nil || old.MaxRSSMB != nil || old.Command != "go vet" {
		t.Fatalf("old line: %+v, %v", old, ok)
	}
	cur, ok := parseRun("2026-12-28T10:00:00-05:00\tclass=check\tpid=1\texit=0\twait=1.0s\trun=4.0s\tcpu=10.0s\trss=812\tdir=/w\tcmd=go vet")
	if !ok || cur.CPUSeconds == nil || *cur.CPUSeconds != 10 || cur.MaxRSSMB == nil || *cur.MaxRSSMB != 812 || cur.RunSeconds != 4 {
		t.Fatalf("new line: %+v, %v", cur, ok)
	}
}

func TestCPUStatsLeaveUnknownRunsOut(t *testing.T) {
	t.Parallel()
	with := func(run, cpu float64) timedRun {
		return timedRun{RunRecord: RunRecord{RunSeconds: run, CPUSeconds: &cpu}}
	}
	old := timedRun{RunRecord: RunRecord{RunSeconds: 1000}}

	got := cpuStats([]timedRun{old, with(1800, 3600), with(1800, 7200)})
	if got.Runs != 2 || got.TotalHours == nil || *got.TotalHours != 3 || got.MeanCores == nil || *got.MeanCores != 3 {
		t.Fatalf("%+v", got)
	}
	if text := got.text(3); text != "cpu 3.00 h over 2 of 3 runs, mean cores 3.0" {
		t.Fatalf("text %q", text)
	}
	none := cpuStats([]timedRun{old})
	if none.Runs != 0 || none.TotalHours != nil || none.MeanCores != nil || !strings.Contains(none.text(1), "unknown") {
		t.Fatalf("%+v", none)
	}
}
