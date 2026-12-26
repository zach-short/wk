package wk

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/testrepo"
)

const gateRunTOML = "\n[landing]\nenabled = true\n\n[[gates.run]]\nname = \"unit\"\nrun = [\"true\"]\n"

func statusJSONFixture(t *testing.T, config string) (testrepo.Fixture, *Env) {
	t.Helper()
	f := testrepo.New(t)
	cfg := filepath.Join(f.Home, "demo.toml")
	if err := os.WriteFile(cfg, append([]byte(read(t, cfg)), config...), 0o644); err != nil {
		t.Fatal(err)
	}
	return f, open(t, f, io.Discard)
}

func decodeStatus(t *testing.T, e *Env) statusDoc {
	t.Helper()
	var out bytes.Buffer
	if err := e.StatusJSON(&out); err != nil {
		t.Fatalf("status --json: %v", err)
	}
	var doc statusDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("stdout %q is not one JSON object: %v", out.String(), err)
	}
	return doc
}

func TestStatusJSONWithLandingOff(t *testing.T) {
	_, e := statusJSONFixture(t, "")
	doc := decodeStatus(t, e)
	if doc.Landing.Enabled || doc.Landing.Gates == nil || len(doc.Landing.Gates) != 0 {
		t.Fatalf("landing = %+v; want disabled with an empty gates list", doc.Landing)
	}
	if doc.Changesets == nil || len(doc.Changesets) != 0 {
		t.Fatalf("changesets = %+v; want an empty list", doc.Changesets)
	}
}

func TestStatusJSONListsChangesets(t *testing.T) {
	t.Run("queued", func(t *testing.T) {
		_, e := statusJSONFixture(t, gateRunTOML)
		if err := e.queue().Append(changeset.Record{ID: "q1", State: changeset.Gated}); err != nil {
			t.Fatal(err)
		}
		doc := decodeStatus(t, e)
		if !doc.Landing.Enabled || len(doc.Landing.Gates) != 1 || doc.Landing.Gates[0] != "unit" {
			t.Fatalf("landing = %+v; want enabled with the gate unit", doc.Landing)
		}
		want := changesetDoc{ID: "q1", State: changeset.Gated}
		if len(doc.Changesets) != 1 || doc.Changesets[0] != want {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
	t.Run("landed", func(t *testing.T) {
		f, e := statusJSONFixture(t, gateRunTOML)
		head := gitOut(t, f.Repo, "rev-parse", "HEAD")
		if err := e.queue().Append(changeset.Record{ID: "l1", State: changeset.Landed, Commit: head}); err != nil {
			t.Fatal(err)
		}
		doc := decodeStatus(t, e)
		want := changesetDoc{ID: "l1", State: changeset.Landed, Commit: head, OnBase: true}
		if len(doc.Changesets) != 1 || doc.Changesets[0] != want {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
	t.Run("failed", func(t *testing.T) {
		_, e := statusJSONFixture(t, gateRunTOML)
		if err := e.queue().Append(changeset.Record{ID: "f1", State: changeset.Failed, Reason: "unit failed", Gate: "unit"}); err != nil {
			t.Fatal(err)
		}
		doc := decodeStatus(t, e)
		want := changesetDoc{ID: "f1", State: changeset.Failed, Reason: "unit failed"}
		if len(doc.Changesets) != 1 || doc.Changesets[0] != want {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
}
