package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestGCScheduledRefusesRepo(t *testing.T) {
	isolated(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--repo", t.TempDir(), "gc", "scheduled"}, &stdout, &stderr); code != exitUsage {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestSubmitRefusesARepeatedOption(t *testing.T) {
	for _, args := range [][]string{
		{"-m", "a", "-m", "b"},
		{"-m", "a", "--row", "7", "--row", "8"},
		{"-m", "a", "--review", "x", "--review", "x"},
	} {
		if flags, err := parseSubmit(args); err == nil {
			t.Errorf("%q: %v", args, flags)
		}
	}
}

func TestDiskApplyRefusesARepeatedOnly(t *testing.T) {
	code, err := diskCmd{}.apply([]string{"no-such-plan", "--only", "1", "--only", "2"})
	var usage usageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "given twice") {
		t.Errorf("code %d, error %v", code, err)
	}
}
