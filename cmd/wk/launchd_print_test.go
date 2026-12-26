package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestPrintFailureKeepsTheExitCodeAndSaysWhy(t *testing.T) {
	failed := exec.Command("sh", "-c", "echo 'Could not find service' >&2; exit 113")
	_, err := failed.Output()
	explained := explainPrintFailure(context.Background(), err)
	var exit *exec.ExitError
	if !errors.As(explained, &exit) || exit.ExitCode() != 113 || !strings.Contains(explained.Error(), "Could not find service") {
		t.Fatalf("err = %v", explained)
	}
	if err := explainPrintFailure(context.Background(), nil); err != nil {
		t.Fatalf("a success became %v", err)
	}
	expired, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if err := explainPrintFailure(expired, errors.New("signal: killed")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
