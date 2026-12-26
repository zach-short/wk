package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestStatusJSONPrintsOneObject(t *testing.T) {
	f := testrepo.New(t)
	t.Setenv("WK_HOME", f.Home)
	var out bytes.Buffer
	if code := run([]string{"--repo", f.Repo, "status", "--json"}, &out, &out); code != exitOK {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("stdout %q is not one JSON object: %v", out.String(), err)
	}
	for _, key := range []string{"leases", "landing", "ref", "changesets"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("stdout has no %q: %s", key, out.String())
		}
	}
}
