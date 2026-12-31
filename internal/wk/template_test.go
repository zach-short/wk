package wk

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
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

func breakTemplate(t *testing.T, e *Env, step string) {
	t.Helper()
	broken := []string{"sh", "-c", "rm -rf node_modules web/.next .next; exit 3"}
	switch step {
	case "post_clone":
		e.Cfg.Template.PostClone[0].Run = broken
	case "build":
		e.Cfg.Template.Build[0].Run = broken
	}
	if err := e.RefreshTemplate(); err == nil {
		t.Fatalf("a refresh with a broken %s step passed", step)
	}
}

func TestNewRebuildsATemplateAfterAFailedRefresh(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"post_clone", "build"} {
		for name, moveBase := range map[string]bool{"same base": false, "moved base": true} {
			t.Run(step+" "+name, func(t *testing.T) {
				t.Parallel()
				f := testrepo.New(t)
				if err := open(t, f, io.Discard).RefreshTemplate(); err != nil {
					t.Fatal(err)
				}
				if moveBase {
					f.Write(t, "web/page.ts", "export const page = 2;\n")
					f.Commit(t, "move the base")
				}
				breakTemplate(t, open(t, f, io.Discard), step)

				var log bytes.Buffer
				dir := mustNew(t, open(t, f, &log), "7", false)

				for _, path := range []string{"node_modules/.installed-from", "web/.next/cache/built-with"} {
					if _, err := os.Stat(filepath.Join(dir, path)); err != nil {
						t.Errorf("the workspace has no %s", path)
					}
				}
				if want := "the last template refresh did not finish"; !strings.Contains(log.String(), want) {
					t.Errorf("log does not say %q:\n%s", want, log.String())
				}
				if state, _, err := open(t, f, io.Discard).readState(); err != nil || state.Unfinished {
					t.Errorf("state after the repair = %+v, err %v", state, err)
				}
			})
		}
	}
}

func TestRefusedRefreshKeepsTheTemplateState(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	e := open(t, f, io.Discard)
	if err := e.RefreshTemplate(); err != nil {
		t.Fatal(err)
	}
	before := read(t, e.statePath())
	writeFile(t, filepath.Join(e.TemplateDir(), "web/page.ts"), "someone's edit\n")

	if err := e.RefreshTemplate(); err == nil {
		t.Fatal("a refresh of a changed template passed")
	}
	if after := read(t, e.statePath()); after != before {
		t.Fatalf("a refused refresh changed the state from %s to %s", before, after)
	}
}
