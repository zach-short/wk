package wk

import (
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestTemplateRefreshWaitsForAHalfMadeSibling(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	log := &lockedBuffer{}
	e := open(t, f, log)

	finish := halfMadeSibling(t, f)
	if err := raceHeld(t, e, log, e.RefreshTemplate, finish); err != nil {
		t.Fatalf("template refresh beside a half-made sibling: %v", err)
	}
	if ok, err := hasMarker(e.TemplateDir()); err != nil || !ok {
		t.Fatalf("the template has no marker (ok %v, err %v)", ok, err)
	}
}
