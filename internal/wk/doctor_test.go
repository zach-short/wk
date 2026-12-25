package wk

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zach-short/wk/internal/settings"
	"github.com/zach-short/wk/internal/testrepo"
)

const doctorExe = "/opt/homebrew/opt/wk/bin/wk"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func doctorFixture(t *testing.T) testrepo.Fixture {
	t.Helper()
	f := testrepo.New(t)
	for _, name := range []string{"gone", "bare", "loose"} {
		writeFile(t, filepath.Join(f.Home, name+".toml"), "")
	}
	writeFile(t, filepath.Join(f.Home, "machine.toml"), "")
	writeFile(t, filepath.Join(f.Home, "demo.slots.toml"), "")
	if err := os.MkdirAll(filepath.Join(f.Root, "bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"demo", "gone", "bare"} {
		writeFile(t, filepath.Join(f.Home, name, scheduledFile), filepath.Join(f.Root, name)+"\n")
	}
	if _, err := settings.Install(filepath.Join(f.Repo, settingsFile), doctorExe); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.Home, "demo", "template.json"), `{"refreshed_at":"2026-12-01T10:00:00Z"}`)
	writeFile(t, filepath.Join(f.Home, "demo", "hook.log"),
		"2026-12-02T09:00:00Z WorktreeCreate name=a\n2026-12-02T09:00:01Z warm /p/a in 1.00s\nwk: progress with no stamp\n")
	return f
}

func doctorRows(t *testing.T, home string) map[string]RepoHealth {
	t.Helper()
	d, err := ReadDoctor(home)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]RepoHealth{}
	for _, r := range d.Repos {
		rows[r.Name] = r
	}
	return rows
}

func TestDoctorReadsEachRepository(t *testing.T) {
	t.Parallel()
	f := doctorFixture(t)
	rows := doctorRows(t, f.Home)
	if len(rows) != 4 {
		t.Fatalf("rows = %v", rows)
	}
	cells := func(r RepoHealth) string {
		return strings.Join([]string{r.Path, yesNo(r.FolderExists), yesNo(r.HooksInstalled), yesNo(&r.Scheduled), yesNo(&r.SlotsFile)}, " ")
	}
	for name, want := range map[string]string{
		"demo":  f.Repo + " yes yes yes yes",
		"gone":  filepath.Join(f.Root, "gone") + " no unknown yes no",
		"bare":  filepath.Join(f.Root, "bare") + " yes no yes no",
		"loose": " unknown unknown no no",
	} {
		if got := cells(rows[name]); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	demo := rows["demo"]
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC); demo.TemplateRefreshed == nil || !demo.TemplateRefreshed.Equal(want) {
		t.Errorf("template refreshed = %v, want %v", demo.TemplateRefreshed, want)
	}
	if want := time.Date(2026, 12, 2, 9, 0, 1, 0, time.UTC); demo.LastHookCall == nil || !demo.LastHookCall.Equal(want) {
		t.Errorf("last hook call = %v, want %v", demo.LastHookCall, want)
	}
}

func TestDoctorNamesEachFix(t *testing.T) {
	t.Parallel()
	f := doctorFixture(t)
	rows := doctorRows(t, f.Home)
	gone := filepath.Join(f.Root, "gone")
	for name, want := range map[string]string{
		"demo": "",
		"gone": gone + " is gone: clone it there again and run wk --repo " + gone + " init, or retire it: mkdir -p " +
			f.Home + "/archive && mv " + f.Home + "/gone.toml " + f.Home + "/gone " + f.Home + "/archive",
		"bare":  "no hooks and no template: wk --repo " + filepath.Join(f.Root, "bare") + " init",
		"loose": "not scheduled, so its checkout is unknown: wk --repo <main checkout of loose> init",
	} {
		if got := rows[name].Fix; got != want {
			t.Errorf("%s fix = %q, want %q", name, got, want)
		}
	}
}

func TestDoctorNamesAFileItCannotRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ path, content, want string }{
		"settings": {"repo", "{", "the hooks cannot be read"},
		"config":   {"home", "nope = 1\n", "the config does not load"},
	} {
		t.Run(name, func(t *testing.T) {
			f := doctorFixture(t)
			path := filepath.Join(f.Repo, settingsFile)
			if c.path == "home" {
				path = filepath.Join(f.Home, "demo.toml")
			}
			writeFile(t, path, c.content)
			if got := doctorRows(t, f.Home)["demo"].Fix; !strings.HasPrefix(got, c.want) {
				t.Fatalf("fix = %q, want it to start with %q", got, c.want)
			}
		})
	}
}

func TestDoctorWantsAllFourHooks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.local.json")
	writeFile(t, path, `{"hooks":{"WorktreeCreate":[{"hooks":[{"command":"`+doctorExe+` hook worktree-create"}]}]}}`)
	if installed, err := hooksInstalled(path); err != nil || installed {
		t.Fatalf("one hook of four: installed = %v, err = %v", installed, err)
	}
}

func TestDoctorWritesNothing(t *testing.T) {
	t.Parallel()
	f := doctorFixture(t)
	snapshot := func() string {
		var b strings.Builder
		err := filepath.WalkDir(f.Root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			b.WriteString(path + " " + info.ModTime().String() + "\n")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	before := snapshot()
	doctorRows(t, f.Home)
	if after := snapshot(); after != before {
		t.Fatalf("doctor changed the tree:\n%s\nwas\n%s", after, before)
	}
}

func TestDoctorWithNoHome(t *testing.T) {
	t.Parallel()
	d, err := ReadDoctorCoverage(filepath.Join(t.TempDir(), "absent"), true)
	if err != nil || d.NeedsAction() || d.Text() != "no repository is configured or recorded\n" {
		t.Fatalf("doctor = %+v, %v", d, err)
	}
}

func TestPlainDoctorSaysWhenNoRepositoryIsConfigured(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "old", "hook.log"), "")
	d, err := ReadDoctor(home)
	if err != nil || d.NeedsAction() || d.Text() != "no repository is configured\n" {
		t.Fatalf("doctor = %+v, %v", d, err)
	}
}
