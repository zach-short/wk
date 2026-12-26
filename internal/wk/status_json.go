package wk

import (
	"encoding/json"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/gitx"
)

type statusDoc struct {
	Leases     leasesDoc      `json:"leases"`
	Landing    landingDoc     `json:"landing"`
	Ref        refDoc         `json:"ref"`
	Changesets []changesetDoc `json:"changesets"`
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
	Name       string `json:"name"`
	Tip        string `json:"tip"`
	Base       string `json:"base"`
	BaseCommit string `json:"base_commit"`
	Note       string `json:"note"`
}

type changesetDoc struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Commit string `json:"commit"`
	Reason string `json:"reason"`
	OnBase bool   `json:"on_base"`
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
	return statusDoc{
		Leases:     leasesDoc{Enabled: e.Cfg.Leases.Enabled, Claims: claims},
		Landing:    e.landingDoc(),
		Ref:        refDoc{Name: e.Cfg.Landing.Ref, Tip: st.tip, Base: e.Cfg.Workspace.Base, BaseCommit: st.main, Note: st.note},
		Changesets: e.changesetDocs(records),
	}, nil
}

func (e *Env) claimDocs() ([]claimDoc, error) {
	f, err := loadLeases(e.State)
	if err != nil {
		return nil, err
	}
	claims := []claimDoc{}
	for _, root := range slices.Collect(maps.Keys(f.Workspaces)) {
		ws := f.Workspaces[root]
		leases := ws.Leases
		if leases == nil {
			leases = []string{}
		}
		claims = append(claims, claimDoc{Root: root, Row: ws.Row, ClaimedAt: ws.ClaimedAt, Leases: leases})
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
	base := "refs/heads/" + e.Cfg.Workspace.Base
	for _, r := range records {
		onBase := r.Commit != "" && gitx.IsAncestor(e.Repo.Primary, r.Commit, base)
		docs = append(docs, changesetDoc{ID: r.ID, State: r.State, Commit: r.Commit, Reason: r.Reason, OnBase: onBase})
	}
	return docs
}
