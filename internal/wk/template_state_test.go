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

func twoCheckoutsOfOneName(t *testing.T) (first, second testrepo.Fixture, update func()) {
	t.Helper()
	first, second = testrepo.New(t), testrepo.New(t)
	update = func() {
		second.Git(t, "fetch", "--quiet", first.Repo, "main")
		second.Git(t, "reset", "--quiet", "--hard", "FETCH_HEAD")
	}
	update()
	return first, second, update
}

func openCheckout(t *testing.T, home string, f testrepo.Fixture, log io.Writer) *Env {
	t.Helper()
	e, err := Open(home, f.Repo, log)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func mustRefresh(t *testing.T, e *Env) {
	t.Helper()
	if err := e.RefreshTemplate(); err != nil {
		t.Fatal(err)
	}
}

// moveToSharedState leaves the files of an earlier version of wk, which had one state for a name.
func moveToSharedState(t *testing.T, e *Env) {
	t.Helper()
	if err := os.Rename(e.statePath(), filepath.Join(e.State, sharedTemplateState)); err != nil {
		t.Fatal(err)
	}
}

func TestTwoCheckoutsOfOneNameHaveTheirOwnTemplateState(t *testing.T) {
	t.Parallel()
	first, second, update := twoCheckoutsOfOneName(t)
	a, b := openCheckout(t, first.Home, first, io.Discard), openCheckout(t, first.Home, second, io.Discard)
	mustRefresh(t, a)
	mustRefresh(t, b)
	first.Write(t, "bun.lock", "lock v2\n")
	first.Commit(t, "lock v2")
	update()
	mustRefresh(t, a)
	dir := mustNew(t, b, "31", false)
	if got := read(t, filepath.Join(dir, "node_modules/.installed-from")); got != "lock v2\n" {
		t.Fatalf("installed from %q", got)
	}
}

func TestTheSharedTemplateStateOfAnEarlierVersion(t *testing.T) {
	t.Parallel()
	const noTemplate = "no template has been made yet"
	for _, c := range []struct {
		name, reason string
		change       func(t *testing.T, f testrepo.Fixture, e *Env)
	}{
		{"is used when it is about this checkout", "", func(*testing.T, testrepo.Fixture, *Env) {}},
		{"is not used when two checkouts have the name", noTemplate, func(t *testing.T, f testrepo.Fixture, _ *Env) {
			openCheckout(t, f.Home, testrepo.New(t), io.Discard)
		}},
		{"is not used when the template is at another commit", noTemplate, func(t *testing.T, f testrepo.Fixture, e *Env) {
			f.Write(t, "web/page.ts", "export const page = 2;\n")
			f.Commit(t, "page 2")
			testrepo.Git(t, e.TemplateDir(), "checkout", "--quiet", "--detach", "main")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			e := open(t, f, io.Discard)
			mustRefresh(t, e)
			moveToSharedState(t, e)
			c.change(t, f, e)
			if why, _, err := e.staleNow(); err != nil || why != c.reason {
				t.Fatalf("stale: %q, %v; want %q", why, err, c.reason)
			}
		})
	}
}

func TestARefreshRemovesTheSharedTemplateState(t *testing.T) {
	t.Parallel()
	e := open(t, testrepo.New(t), io.Discard)
	mustRefresh(t, e)
	moveToSharedState(t, e)
	mustRefresh(t, e)
	if exists(filepath.Join(e.State, sharedTemplateState)) || !exists(e.statePath()) {
		t.Fatal("the shared state stayed, or the checkout has none of its own")
	}
}

func TestDoctorShowsTheTemplateOfEachCheckout(t *testing.T) {
	t.Parallel()
	first, second, _ := twoCheckoutsOfOneName(t)
	var log bytes.Buffer
	a := openCheckout(t, first.Home, first, &log)
	openCheckout(t, first.Home, second, io.Discard)
	mustRefresh(t, a)
	for checkout, want := range map[string]bool{first.Repo: true, second.Repo: false, "": true} {
		at, err := lastRefresh(a.State, checkout)
		if err != nil || (at != nil) != want {
			t.Errorf("%q: refreshed %v, %v; want %v\n%s", strings.TrimPrefix(checkout, first.Root), at, err, want, log.String())
		}
	}
}
