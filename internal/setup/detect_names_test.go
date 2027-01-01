package setup

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/testrepo"
)

func TestBranchesKeepTheirNamesBesideTags(t *testing.T) {
	f := testrepo.New(t)
	for _, name := range []string{"feature", "wk/3", "worktree-agent"} {
		f.Git(t, "branch", name)
	}
	for _, name := range []string{"main", "feature", "wk/3", "worktree-agent"} {
		f.Git(t, "tag", name)
	}
	for current, want := range map[string][]string{
		"main":    {"main", "feature"},
		"feature": {"feature", "main"},
	} {
		t.Run("on "+current, func(t *testing.T) {
			f.Git(t, "switch", "--quiet", current)
			found := Detect(f.Repo)
			if !reflect.DeepEqual(found.Branches, want) {
				t.Errorf("branches = %q, want %q", found.Branches, want)
			}
			choices := Defaults(found)
			if choices.Base != "main" {
				t.Errorf("base = %q, want main", choices.Base)
			}
			path := filepath.Join(t.TempDir(), "demo.toml")
			text := Render("demo", choices) + "\n[landing]\nref = \"refs/heads/main\"\n"
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := config.Load(path); err == nil || !strings.Contains(err.Error(), "is the base branch") {
				t.Errorf("load with the base as landing.ref: %v, want a refusal", err)
			}
		})
	}
}

func lockfileRepo(t *testing.T, paths ...string) string {
	t.Helper()
	f := testrepo.New(t)
	if err := os.Remove(filepath.Join(f.Repo, "bun.lock")); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		f.Write(t, p, "")
	}
	return f.Repo
}

func TestNestedLockfileOffersItsInstall(t *testing.T) {
	bun := []string{"bun", "install", "--frozen-lockfile"}
	web := Install{Dir: "web", Run: bun, Lockfile: "web/bun.lock"}

	t.Run("beside a top lockfile", func(t *testing.T) {
		found := Detect(lockfileRepo(t, "go.sum", "web/package.json", "web/bun.lock"))
		want := []Install{{Dir: ".", Run: []string{"go", "mod", "download"}, Lockfile: "go.sum"}, web}
		if !reflect.DeepEqual(found.installs, want) {
			t.Errorf("installs = %+v, want %+v", found.installs, want)
		}
	})

	t.Run("alone", func(t *testing.T) {
		found := Detect(lockfileRepo(t, "web/package.json", "web/bun.lock"))
		choices := Defaults(found)
		if want := []Install{web}; !reflect.DeepEqual(choices.Installs, want) {
			t.Fatalf("installs = %+v, want %+v", choices.Installs, want)
		}
		if got := strings.Join(Describe(choices), "\n"); !strings.Contains(got, "(rebuilds on web/bun.lock)") {
			t.Errorf("describe lacks web/bun.lock:\n%s", got)
		}
		path := filepath.Join(t.TempDir(), "demo.toml")
		if err := Write(path, Render("demo", choices)); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := []config.Command{{Dir: "web", Run: bun}}; cfg.Template.RefreshOn != "web/bun.lock" || !reflect.DeepEqual(cfg.Template.PostClone, want) {
			t.Errorf("template = %+v, want refresh_on web/bun.lock and post_clone %+v", cfg.Template, want)
		}
		m := New(Plan{Repo: "demo", Found: found}, Actions{})
		m.step = stepInstall
		if view := m.View(); strings.Contains(view, "no lockfile") || !strings.Contains(view, "web: bun install --frozen-lockfile") {
			t.Errorf("install view:\n%s", view)
		}
	})
}

func TestTopLockfilesComeFirstAndOnlyTheFirstInstallIsOn(t *testing.T) {
	found := Detect(lockfileRepo(t,
		"bun.lock", "go.sum", "package.json",
		"apps/package.json", "apps/pyproject.toml", "apps/bun.lock", "apps/bun.lockb", "apps/uv.lock",
		"apps/api/package.json", "apps/api/bun.lock",
	))
	want := []string{
		"bun install --frozen-lockfile=true",
		"go mod download=false",
		"apps: bun install --frozen-lockfile=false",
		"apps: uv sync --frozen=false",
		"apps/api: bun install --frozen-lockfile=false",
	}
	if got := values(found.Installs); !reflect.DeepEqual(got, want) {
		t.Errorf("installs = %q, want %q", got, want)
	}
}

func TestLockfilesOutsideTheOfferedFoldersAreIgnored(t *testing.T) {
	var paths []string
	for _, dir := range []string{"node_modules/react", "web/node_modules/react", "vendor", "web/dist", ".claude", "deep/a/b"} {
		paths = append(paths, dir+"/package.json", dir+"/bun.lock")
	}
	found := Detect(lockfileRepo(t, append(paths, "web/package.json", "docs/bun.lock")...))
	if got, want := values(found.CloneDirs), []string{"web/node_modules=true"}; !reflect.DeepEqual(got, want) {
		t.Errorf("clone dirs = %q, want %q", got, want)
	}
	if len(found.Installs) != 0 {
		t.Errorf("installs = %q, want none", values(found.Installs))
	}
}
