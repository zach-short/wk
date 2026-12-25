package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/wk"
)

func TestDoctorCoverage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WK_HOME", home)
	for _, file := range []string{"disk.toml", "machine.toml", "only.slots.toml", "slots/other", "history/git-admin.lock", "warm/template.json", "hooks/hook.log", "scheduled/scheduled"} {
		path := filepath.Join(home, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(home), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := run([]string{"doctor"}, &out, &out); code != exitOK {
		t.Fatalf("default exit %d: %s", code, out.String())
	}
	out.Reset()
	if code := run([]string{"doctor", "--coverage", "--json"}, &out, &out); code != exitError {
		t.Fatalf("coverage exit %d: %s", code, out.String())
	}
	var d wk.Doctor
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	want := []string{"history", "hooks", "scheduled", "warm"}
	if len(d.Repos) != len(want) {
		t.Fatalf("unexpected coverage: %+v", d)
	}
	for i, r := range d.Repos {
		if r.Name != want[i] || r.Fix == "" || r.Scheduled != (r.Name == "scheduled") {
			t.Errorf("unexpected state: %+v", r)
		}
	}
}
