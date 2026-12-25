package wk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func coverageFixes(t *testing.T, home string) map[string]string {
	t.Helper()
	d, err := ReadDoctorCoverage(home, true)
	if err != nil {
		t.Fatal(err)
	}
	fixes := map[string]string{}
	for _, r := range d.Repos {
		fixes[r.Name] = r.Fix
	}
	return fixes
}

func TestDoctorRetiresABrokenConfigLink(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home, gone := t.TempDir(), filepath.Join(f.Root, "gone")
	config := filepath.Join(home, "gone.toml")
	if err := os.Symlink(filepath.Join(home, "absent"), config); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "gone", scheduledFile), gone+"\n")
	want := gone + " is gone: clone it there again and run wk --repo " + gone + " init, or retire it: mkdir -p " +
		home + "/archive && mv " + config + " " + home + "/gone " + home + "/archive"
	if got := doctorRows(t, home)["gone"].Fix; got != want {
		t.Fatalf("fix = %q, want %q", got, want)
	}
}

func TestPlainDoctorKeepsThePushedTableAndRules(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "demo.toml"), "")
	openedRepo(t, home, f.Repo)
	linkWorktree(t, f.Repo)
	d, err := ReadDoctor(home)
	if err != nil {
		t.Fatal(err)
	}
	want := "NAME  CHECKOUT  FOLDER   HOOKS    SCHEDULED  TEMPLATE REFRESHED  LAST HOOK CALL  SLOTS FILE\n" +
		"demo  unknown   unknown  unknown  no         never               never           no\n" +
		"\n" +
		"demo: not scheduled, so its checkout is unknown: wk --repo <main checkout of demo> init\n"
	if got := d.Text(); got != want {
		t.Fatalf("text =\n%q\nwant\n%q", got, want)
	}
}

func TestDoctorCoverageKeepsEveryPlainFailure(t *testing.T) {
	t.Parallel()
	for name, breakFile := range map[string]func(*testing.T, testrepo.Fixture){
		"as built": func(*testing.T, testrepo.Fixture) {},
		"config": func(t *testing.T, f testrepo.Fixture) {
			writeFile(t, filepath.Join(f.Home, "demo.toml"), "nope = 1\n")
		},
		"settings": func(t *testing.T, f testrepo.Fixture) {
			writeFile(t, filepath.Join(f.Repo, settingsFile), "{")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := doctorFixture(t)
			breakFile(t, f)
			fixes := coverageFixes(t, f.Home)
			for repo, row := range doctorRows(t, f.Home) {
				if row.Fix != "" && fixes[repo] != row.Fix {
					t.Errorf("%s coverage fix = %q, want %q", repo, fixes[repo], row.Fix)
				}
			}
		})
	}
}

func TestDoctorCoverageReportsStateWithoutAConfig(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	for name, c := range map[string]struct {
		scheduled bool
		want      string
	}{
		"unscheduled": {false, "repository state without a project config: verify the checkout and whether it needs scheduled cleanup"},
		"scheduled":   {true, "scheduled without a project config: verify the checkout and cleanup defaults"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			openedRepo(t, home, f.Repo)
			writeFile(t, filepath.Join(home, "demo", "hook.log"), "")
			if c.scheduled {
				writeFile(t, filepath.Join(home, "demo", scheduledFile), f.Repo+"\n")
			}
			if got := coverageFixes(t, home)["demo"]; got != c.want {
				t.Fatalf("fix = %q, want %q", got, c.want)
			}
		})
	}
}
