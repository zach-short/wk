package wk

import (
	"encoding/json"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/gitx"
)

var fullObjectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

type statusDoc struct {
	Leases     leasesDoc      `json:"leases"`
	Landing    landingDoc     `json:"landing"`
	Ref        refDoc         `json:"ref"`
	Changesets []changesetDoc `json:"changesets"`
	Pending    int            `json:"pending"`
	GateRun    *gateRunDoc    `json:"gate_run"`
}

type remoteDoc struct {
	Name   string `json:"name"`
	Commit string `json:"commit"`
	Behind bool   `json:"behind"`
	Note   string `json:"note"`
}

type gateRunDoc struct {
	State         string    `json:"state"`
	Batch         []string  `json:"batch"`
	Tree          string    `json:"tree"`
	At            time.Time `json:"at"`
	WorkerRunning bool      `json:"worker_running"`
	Gates         []string  `json:"gates"`
	Error         string    `json:"error"`
}

type leasesDoc struct {
	Enabled bool       `json:"enabled"`
	Claims  []claimDoc `json:"claims"`
}

type claimDoc struct {
	Root      string    `json:"root"`
	Row       string    `json:"row"`
	ClaimedAt time.Time `json:"claimed_at"`
	Leases    []string  `json:"leases"`
}

type landingDoc struct {
	Enabled bool     `json:"enabled"`
	FFMain  bool     `json:"ff_main"`
	Push    bool     `json:"push"`
	Gates   []string `json:"gates"`
}

type refDoc struct {
	Name       string    `json:"name"`
	Tip        string    `json:"tip"`
	Base       string    `json:"base"`
	BaseCommit string    `json:"base_commit"`
	Note       string    `json:"note"`
	BaseBehind string    `json:"base_behind"`
	Remote     remoteDoc `json:"remote"`
}

type changesetDoc struct {
	ID        string   `json:"id"`
	State     string   `json:"state"`
	Workspace string   `json:"workspace"`
	Message   string   `json:"message"`
	Commit    string   `json:"commit"`
	Reason    string   `json:"reason"`
	Gate      string   `json:"gate"`
	Paths     []string `json:"paths"`
	OnBase    bool     `json:"on_base"`
}

func (e *Env) StatusJSON(out io.Writer) error {
	doc, err := e.statusDoc()
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(doc)
}

func (e *Env) statusDoc() (statusDoc, error) {
	st, err := e.landingState()
	if err != nil {
		return statusDoc{}, err
	}
	claims, err := e.claimDocs()
	if err != nil {
		return statusDoc{}, err
	}
	records, err := e.queue().Load()
	if err != nil {
		return statusDoc{}, err
	}
	gates, err := e.readGateLog()
	if err != nil {
		return statusDoc{}, err
	}
	return statusDoc{
		Leases:     leasesDoc{Enabled: e.Cfg.Leases.Enabled, Claims: claims},
		Landing:    e.landingDoc(),
		Ref:        e.refDoc(st, gates),
		Changesets: e.changesetDocs(records),
		Pending:    countPending(records),
		GateRun:    gateRunStatus(gates),
	}, nil
}

func (e *Env) refDoc(st landingState, gates gateLog) refDoc {
	doc := refDoc{Name: e.Cfg.Landing.Ref, Tip: st.tip, Base: e.Cfg.Workspace.Base, BaseCommit: st.main, Note: st.note, Remote: e.remoteDoc(st)}
	if st.ahead {
		doc.BaseBehind = e.whyMainBehind(gates)
	}
	return doc
}

func (e *Env) remoteDoc(st landingState) remoteDoc {
	name := e.Cfg.Landing.Remote
	at, _ := gitx.Commit(e.Repo.Primary, "refs/remotes/"+name+"/"+e.Cfg.Workspace.Base)
	return remoteDoc{Name: name, Commit: at, Behind: st.remote != "", Note: strings.TrimSpace(st.remote)}
}

func gateRunStatus(l gateLog) *gateRunDoc {
	if l.State == "" {
		return nil
	}
	return &gateRunDoc{
		State:         l.State,
		Batch:         orEmpty(l.Batch),
		Tree:          l.Tree,
		At:            l.At,
		WorkerRunning: l.State == "gating" && processAlive(l.PID),
		Gates:         orEmpty(l.Gates),
		Error:         l.Error,
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (e *Env) claimDocs() ([]claimDoc, error) {
	f, err := loadLeases(e.State)
	if err != nil {
		return nil, err
	}
	claims := []claimDoc{}
	for _, root := range slices.Collect(maps.Keys(f.Workspaces)) {
		ws := f.Workspaces[root]
		claims = append(claims, claimDoc{Root: root, Row: ws.Row, ClaimedAt: ws.ClaimedAt, Leases: orEmpty(ws.Leases)})
	}
	slices.SortFunc(claims, func(a, b claimDoc) int { return a.ClaimedAt.Compare(b.ClaimedAt) })
	return claims, nil
}

func (e *Env) landingDoc() landingDoc {
	gates := []string{}
	for _, g := range e.Cfg.Gates.Run {
		gates = append(gates, g.Name)
	}
	return landingDoc{Enabled: e.Cfg.Landing.Enabled, FFMain: e.Cfg.Landing.FFMain, Push: e.Cfg.Landing.Push, Gates: gates}
}

func (e *Env) changesetDocs(records []changeset.Record) []changesetDoc {
	docs := []changesetDoc{}
	for _, r := range records {
		docs = append(docs, changesetDoc{
			ID: r.ID, State: r.State, Workspace: r.Workspace, Message: r.Message,
			Commit: r.Commit, Reason: r.Reason, Gate: r.Gate, Paths: orEmpty(r.Paths),
			OnBase: e.landedOnBase(r),
		})
	}
	return docs
}

func (e *Env) landedOnBase(r changeset.Record) bool {
	if r.State != changeset.Landed || !fullObjectID.MatchString(r.Commit) || !e.carriesChange(r) {
		return false
	}
	commit, err := gitx.Commit(e.Repo.Primary, r.Commit)
	return err == nil && commit == r.Commit && gitx.IsAncestor(e.Repo.Primary, commit, "refs/heads/"+e.Cfg.Workspace.Base)
}

func (e *Env) carriesChange(r changeset.Record) bool {
	if !fullObjectID.MatchString(r.Base) || !fullObjectID.MatchString(r.Tree) {
		return false
	}
	baseTree, err := gitx.Run(e.Repo.Primary, "rev-parse", "--verify", "--quiet", r.Base+"^{tree}")
	return err == nil && r.Tree != baseTree
}
