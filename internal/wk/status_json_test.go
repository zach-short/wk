package wk

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
		want := changesetDoc{ID: "q1", State: changeset.Gated, Paths: []string{}}
		if len(doc.Changesets) != 1 || !reflect.DeepEqual(doc.Changesets[0], want) {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
	t.Run("landed", func(t *testing.T) {
		f, e := statusJSONFixture(t, gateRunTOML)
		head := gitOut(t, f.Repo, "rev-parse", "HEAD")
		if err := e.queue().Append(changeset.Record{ID: "l1", State: changeset.Landed, Commit: head, Base: head, Tree: emptyTree(t, f.Repo)}); err != nil {
			t.Fatal(err)
		}
		doc := decodeStatus(t, e)
		want := changesetDoc{ID: "l1", State: changeset.Landed, Commit: head, Paths: []string{}, OnBase: true}
		if len(doc.Changesets) != 1 || !reflect.DeepEqual(doc.Changesets[0], want) {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
	t.Run("failed", func(t *testing.T) {
		_, e := statusJSONFixture(t, gateRunTOML)
		if err := e.queue().Append(changeset.Record{ID: "f1", State: changeset.Failed, Reason: "unit failed", Gate: "unit"}); err != nil {
			t.Fatal(err)
		}
		doc := decodeStatus(t, e)
		want := changesetDoc{ID: "f1", State: changeset.Failed, Reason: "unit failed", Gate: "unit", Paths: []string{}}
		if len(doc.Changesets) != 1 || !reflect.DeepEqual(doc.Changesets[0], want) {
			t.Fatalf("changesets = %+v; want %+v", doc.Changesets, want)
		}
	})
}

func TestStatusJSONOnBaseNeedsLandedFullCommitID(t *testing.T) {
	f, e := statusJSONFixture(t, gateRunTOML)
	head := gitOut(t, f.Repo, "rev-parse", "HEAD")
	gitOut(t, f.Repo, "tag", "-a", "-m", "v1", "v1", head)
	cases := []changeset.Record{
		{ID: "submitted", State: changeset.Submitted, Commit: head},
		{ID: "gated", State: changeset.Gated, Commit: head},
		{ID: "landing", State: changeset.Landing, Commit: head},
		{ID: "refused", State: changeset.Refused, Commit: head},
		{ID: "failed", State: changeset.Failed, Commit: head},
		{ID: "flag", State: changeset.Landed, Commit: "-h"},
		{ID: "branch", State: changeset.Landed, Commit: e.Cfg.Workspace.Base},
		{ID: "head", State: changeset.Landed, Commit: "HEAD"},
		{ID: "short", State: changeset.Landed, Commit: head[:7]},
		{ID: "expression", State: changeset.Landed, Commit: head + "^{commit}"},
		{ID: "tag_object", State: changeset.Landed, Commit: gitOut(t, f.Repo, "rev-parse", "v1")},
	}
	tree := emptyTree(t, f.Repo)
	for _, r := range cases {
		r.Base, r.Tree = head, tree
		if err := e.queue().Append(r); err != nil {
			t.Fatal(err)
		}
	}
	docs := decodeStatus(t, e).Changesets
	if len(docs) != len(cases) {
		t.Fatalf("changesets = %+v; want %d", docs, len(cases))
	}
	for _, d := range docs {
		if d.OnBase {
			t.Errorf("%s with commit %q: on_base = true", d.ID, d.Commit)
		}
	}
}

func TestStatusJSONReportsPushAndBaseBehind(t *testing.T) {
	f, e := statusJSONFixture(t, gateRunTOML)
	old := gitOut(t, f.Repo, "rev-parse", "HEAD")
	gitOut(t, f.Repo, "commit", "--allow-empty", "-m", "on base")
	main := gitOut(t, f.Repo, "rev-parse", "HEAD")
	ahead := gitOut(t, f.Repo, "commit-tree", "-p", main, "-m", "on landing", main+"^{tree}")
	gitOut(t, f.Repo, "update-ref", e.Cfg.Landing.Ref, ahead)
	gitOut(t, f.Repo, "update-ref", "refs/remotes/"+e.Cfg.Landing.Remote+"/"+e.Cfg.Workspace.Base, old)
	e.noteGates(func(l *gateLog) {
		l.State, l.Batch, l.Gates, l.Error = "red", []string{"f1"}, []string{"unit fail"}, "boom"
		l.Main, l.MainAt = "dirty blocker", e.clock()
	})

	doc := decodeStatus(t, e)

	if !doc.Ref.Remote.Behind || doc.Ref.Remote.Commit != old || doc.Ref.Remote.Note == "" {
		t.Fatalf("remote = %+v; want behind at %s", doc.Ref.Remote, old)
	}
	if !strings.Contains(doc.Ref.BaseBehind, "dirty blocker") {
		t.Fatalf("base_behind = %q; want the last move's reason", doc.Ref.BaseBehind)
	}
	if doc.GateRun == nil || doc.GateRun.State != "red" || doc.GateRun.Error != "boom" || len(doc.GateRun.Gates) != 1 {
		t.Fatalf("gate_run = %+v; want the red run", doc.GateRun)
	}
}

func emptyTree(t *testing.T, repo string) string {
	t.Helper()
	return gitOut(t, repo, "hash-object", "-t", "tree", "-w", "/dev/null")
}

func TestStatusJSONOnBaseIsFalseForAnEmptySubmit(t *testing.T) {
	t.Parallel()
	for name, config := range map[string]string{"gates_on": "\n[[gates.run]]\nname = \"unit\"\nrun = [\"true\"]\n", "gates_off": ""} {
		t.Run(name, func(t *testing.T) {
			f, e, a, _ := landingFixture(t, io.Discard, config)
			id := submit(t, e, a, "nothing new", "")
			loop(t, e)
			head := gitOut(t, f.Repo, "rev-parse", "refs/heads/"+e.Cfg.Workspace.Base)

			docs := decodeStatus(t, e).Changesets

			if len(docs) != 1 || docs[0].ID != id || docs[0].State != changeset.Landed || docs[0].Commit != head || docs[0].OnBase {
				t.Fatalf("changesets = %+v; want %s landed at %s with on_base false", docs, id, head)
			}
		})
	}
}
