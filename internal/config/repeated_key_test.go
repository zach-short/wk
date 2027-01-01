package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestKeyRepeatedInAnotherCaseIsRefused(t *testing.T) {
	const gate = "[[gates.run]]\nname = \"vet\"\nrun = [\"go\", \"vet\"]\n"
	for name, tc := range map[string]struct{ body, want string }{
		"one table":      {"[workspace]\nbase = \"trunk\"\nBase = \"dev\"\n", "workspace.base is set more than once: workspace.Base, workspace.base"},
		"two tables":     {"[workspace]\nbase = \"trunk\"\n[Workspace]\nbase = \"dev\"\n", "workspace.base is set more than once: Workspace.base, workspace.base"},
		"inline table":   {"workspace = { base = \"trunk\", BASE = \"dev\" }\n", "workspace.base is set more than once: workspace.BASE, workspace.base"},
		"list":           {"[template]\nclone_dirs = [\"a\"]\nClone_Dirs = [\"b\"]\n", "template.clone_dirs is set more than once: template.Clone_Dirs, template.clone_dirs"},
		"array element":  {gate + gate + "Name = \"test\"\n", "gates.run[1].name is set more than once: gates.run[1].Name, gates.run[1].name"},
		"inline element": {"[template]\nbuild = [{ run = [\"a\"], Run = [\"b\"] }]\n", "template.build[0].run is set more than once: template.build[0].Run, template.build[0].run"},
		"array":          {gate + strings.Replace(gate, "gates.run", "gates.Run", 1), "gates.run is set more than once: gates.Run, gates.run"},
		"variable":       {"[gates.env]\nA = \"1\"\n[gates.Env]\nA = \"2\"\n", "gates.env.A is set more than once: gates.Env.A, gates.env.A"},
	} {
		t.Run(name, func(t *testing.T) {
			path := write(t, tc.body)
			_, found, err := Load(path)
			if want := path + ": " + tc.want; err == nil || err.Error() != want || !found {
				t.Fatalf("found = %v, err = %v, want %q", found, err, want)
			}
		})
	}
}

func TestKeyInAnotherCaseAloneStillSetsItsField(t *testing.T) {
	cfg, _, err := Load(write(t, "[workspace]\nsparse = true\n[Workspace]\nBase = \"trunk\"\n"))
	if err != nil || cfg.Workspace.Base != "trunk" || !cfg.Workspace.Sparse {
		t.Fatalf("workspace = %+v, err = %v", cfg.Workspace, err)
	}
}

func TestRepeatedTablesOfAnArrayStayAllowed(t *testing.T) {
	cfg, _, err := Load(write(t, `
[[template.post_clone]]
dir = "web"
run = ["bun", "install"]

[[template.post_clone]]
dir = "api"
run = ["bun", "install"]

[[template.build]]
run = ["make"]

[[template.build]]
run = ["make"]

[[gates.run]]
name = "vet"
run = ["go", "vet"]

[[gates.run]]
name = "test"
run = ["go", "test"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []Command{{Dir: "web", Run: []string{"bun", "install"}}, {Dir: "api", Run: []string{"bun", "install"}}}; !reflect.DeepEqual(cfg.Template.PostClone, want) {
		t.Errorf("post_clone = %+v, want %+v", cfg.Template.PostClone, want)
	}
	if len(cfg.Template.Build) != 2 || len(cfg.Gates.Run) != 2 {
		t.Errorf("build = %+v, gates.run = %+v, want two of each", cfg.Template.Build, cfg.Gates.Run)
	}
}

func TestGateVariablesStayApartByCase(t *testing.T) {
	cfg, _, err := Load(write(t, "[gates.env]\nhttp_proxy = \"a\"\nHTTP_PROXY = \"b\"\n"))
	if want := map[string]string{"http_proxy": "a", "HTTP_PROXY": "b"}; err != nil || !reflect.DeepEqual(cfg.Gates.Env, want) {
		t.Fatalf("gates.env = %v, err = %v, want %v", cfg.Gates.Env, err, want)
	}
}
