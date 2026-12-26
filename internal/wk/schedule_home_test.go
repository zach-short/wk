package wk

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

type launchctlExit int

func (e launchctlExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func (e launchctlExit) ExitCode() int { return int(e) }

func printedJob(blockName, home string) string {
	return "gui/501/job = {\n\tinherited environment = {\n\t\tSSH_AUTH_SOCK => /tmp/sock\n\t}\n\n\t" +
		blockName + " = {\n\t\tPATH => /usr/bin\n\t\tWK_HOME => " + home + "\n\t}\n\n\tlast exit code = 0\n}\n"
}

func TestScheduleRefusesAJobOfAnotherHome(t *testing.T) {
	t.Parallel()
	const other = "/somewhere/else/.wk"
	for _, label := range []string{AgentLabel, AgentLabel + ".demo"} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			e := open(t, f, io.Discard)
			record := filepath.Join(e.State, "scheduled")
			write(t, record, f.Repo+"\n")
			agents := filepath.Join(f.Root, "LaunchAgents")
			plist := filepath.Join(agents, label+".plist")
			write(t, plist, "theirs")
			r := &recorder{}
			l := Launchd{AgentsDir: agents, Domain: "gui/501", Control: r.control, Print: func(target string) (string, error) {
				if target != "gui/501/"+label {
					return "", launchctlExit(launchctlNotLoadedExit)
				}
				return printedJob("environment", other), nil
			}}
			for name, run := range map[string]func() error{
				"install":        func() error { return e.ScheduleInstall("/opt/wk/bin/wk", l, io.Discard) },
				"uninstall":      func() error { return e.ScheduleUninstall(l, io.Discard) },
				"uninstall gone": func() error { return ScheduleUninstallGone(f.Home, f.Repo, l, io.Discard) },
			} {
				err := run()
				if err == nil || !strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), f.Home) {
					t.Errorf("%s: err = %v, want both folders named", name, err)
				}
			}
			if err := e.ScheduleUninstall(l, io.Discard); strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("err = %v, but wk had already opened the repository and written its state folder", err)
			}
			if len(r.calls) != 0 || read(t, plist) != "theirs" || read(t, record) != f.Repo+"\n" {
				t.Fatalf("a refused command changed something: calls %q", r.calls)
			}
		})
	}
}

func TestScheduleInstallGoesOnWithoutAnotherHome(t *testing.T) {
	t.Parallel()
	for name, print := range map[string]func(home string) (string, error){
		"not loaded":        func(string) (string, error) { return "", launchctlExit(launchctlNotLoadedExit) },
		"same home":         func(home string) (string, error) { return printedJob("environment", home+"/"), nil },
		"inherited only":    func(string) (string, error) { return printedJob("inherited environment", "/elsewhere"), nil },
		"default only":      func(string) (string, error) { return printedJob("default environment", "/elsewhere"), nil },
		"no WK_HOME at all": func(string) (string, error) { return "\tenvironment = {\n\t\tPATH => /bin\n\t}\n", nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			e := open(t, f, io.Discard)
			l := Launchd{AgentsDir: filepath.Join(f.Root, "LaunchAgents"), Domain: "gui/501", Control: (&recorder{}).control,
				Print: func(string) (string, error) { return print(f.Home) }}
			if err := e.ScheduleInstall("/opt/wk/bin/wk", l, io.Discard); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestScheduleRefusesWhenLaunchctlPrintFails(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{
		"other exit code": launchctlExit(1),
		"killed":          launchctlExit(-1),
		"not started":     errors.New("executable file not found"),
	} {
		for _, label := range []string{AgentLabel, AgentLabel + ".demo"} {
			t.Run(name+" "+label, func(t *testing.T) {
				t.Parallel()
				f := testrepo.New(t)
				e := open(t, f, io.Discard)
				record := filepath.Join(e.State, scheduledFile)
				gone := filepath.Join(e.State, goneFile)
				agents := filepath.Join(f.Root, "LaunchAgents")
				plist := filepath.Join(agents, label+".plist")
				write(t, record, f.Repo+"\n")
				write(t, gone, "since")
				write(t, plist, "loaded")
				r := &recorder{}
				l := Launchd{AgentsDir: agents, Domain: "gui/501", Control: r.control, Print: func(target string) (string, error) {
					if target != "gui/501/"+label {
						return "", launchctlExit(launchctlNotLoadedExit)
					}
					return "", failure
				}}
				for command, run := range map[string]func() error{
					"install":        func() error { return e.ScheduleInstall("/opt/wk/bin/wk", l, io.Discard) },
					"uninstall":      func() error { return e.ScheduleUninstall(l, io.Discard) },
					"uninstall gone": func() error { return ScheduleUninstallGone(f.Home, f.Repo, l, io.Discard) },
				} {
					err := run()
					if !errors.Is(err, failure) || !strings.Contains(err.Error(), "launchctl print gui/501/"+label+" failed") {
						t.Errorf("%s: err = %v, want the print failure", command, err)
					}
				}
				if len(r.calls) != 0 || read(t, plist) != "loaded" || read(t, record) != f.Repo+"\n" || read(t, gone) != "since" {
					t.Fatalf("a refused command changed something: calls %q", r.calls)
				}
			})
		}
	}
}
