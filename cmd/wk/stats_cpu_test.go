package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatsReportsCPUInTextAndJSON(t *testing.T) {
	isolated(t)
	slots := filepath.Join(os.Getenv("WK_HOME"), "slots")
	if err := os.MkdirAll(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	const head = "2026-12-28T10:00:00-05:00\tclass=check\tpid=1\texit=0\twait=0.0s\trun=1800.0s"
	const tail = "\tdir=/w\tcmd=go vet\n"
	log := head + tail + head + "\tcpu=3600.0s\trss=10" + tail + head + "\tcpu=7200.0s\trss=10" + tail
	if err := os.WriteFile(filepath.Join(slots, "runs.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"stats"}, "  cpu 3.00 h over 2 of 3 runs, mean cores 3.0\n"},
		{[]string{"stats", "--json"}, `"cpu":{"runs":2,"total_hours":3,"mean_cores":3}`},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(tc.args, &stdout, &stderr); code != exitOK {
			t.Fatalf("%v: exit %d\n%s", tc.args, code, stderr.String())
		}
		got := stdout.String()
		if tc.args[len(tc.args)-1] == "--json" {
			got = strings.Join(strings.Fields(got), "")
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%v does not have %q:\n%s", tc.args, tc.want, stdout.String())
		}
	}
}
