package main

import (
	"bytes"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestGCSetAsideAndRestoreCommands(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"gc", "set-aside"}, exitOK, "no set-aside folders"},
		{[]string{"gc", "restore", "../x"}, exitError, "is not the name of a set-aside entry"},
		{[]string{"gc", "restore", "/"}, exitError, "is not the name of a set-aside entry"},
		{[]string{"gc", "restore <entry>"}, exitUsage, "unexpected arguments to wk gc"},
		{[]string{"gc", "restore"}, exitUsage, "unexpected arguments to wk gc"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"--repo", f.Repo}, c.args...), &stdout, &stderr)
		if code != c.code || !bytes.Contains(append(stdout.Bytes(), stderr.Bytes()...), []byte(c.out)) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", c.args, code, stdout.String(), stderr.String())
		}
	}
}
