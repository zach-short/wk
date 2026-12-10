package wk

import (
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

// Row 45: the template's first add, and the list right before it, meet a half-made sibling the
// way a wk new does, so the refresh waits for the admin lock instead of dying.
func TestTemplateRefreshWaitsForAHalfMadeSibling(t *testing.T) {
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
