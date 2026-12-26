package wk

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

type scheduleFixture struct {
	env           *Env
	launchd       Launchd
	calls         []string
	fail          map[string]error
	record, plist string
}

func newScheduleFixture(t *testing.T) *scheduleFixture {
	f := testrepo.New(t)
	s := &scheduleFixture{env: open(t, f, io.Discard), fail: map[string]error{}}
	s.launchd = Launchd{AgentsDir: filepath.Join(f.Root, "LaunchAgents"), Domain: "gui/501", Control: func(args ...string) error {
		s.calls = append(s.calls, args[0])
		return s.fail[args[0]]
	}}
	s.record = filepath.Join(s.env.State, scheduledFile)
	s.plist = s.launchd.plistPath(AgentLabel)
	return s
}

func (s *scheduleFixture) install() error {
	return s.env.ScheduleInstall("/opt/wk/bin/wk", s.launchd, io.Discard)
}

func (s *scheduleFixture) loaded() {
	s.launchd.Print = func(target string) (string, error) {
		if target != "gui/501/"+AgentLabel {
			return "", launchctlExit(launchctlNotLoadedExit)
		}
		return printedJob("environment", s.env.home), nil
	}
}

func wantMessage(t *testing.T, err error, has []string, lacks []string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, part := range has {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("err = %v, want %q in it", err, part)
		}
	}
	for _, part := range lacks {
		if strings.Contains(err.Error(), part) {
			t.Errorf("err = %v, want no %q in it", err, part)
		}
	}
}

func TestScheduleInstallAsksAboutEachJobOnce(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{"exit 1": launchctlExit(1), "killed": launchctlExit(-1)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScheduleFixture(t)
			if err := s.install(); err != nil {
				t.Fatal(err)
			}
			s.calls = nil
			s.loaded()
			answer, asked := s.launchd.Print, map[string]int{}
			s.launchd.Print = func(target string) (string, error) {
				asked[target]++
				if asked[target] > 1 {
					return "", failure
				}
				return answer(target)
			}
			if err := s.install(); err != nil {
				t.Fatal(err)
			}
			if len(s.calls) != 0 || asked["gui/501/"+AgentLabel] != 1 {
				t.Fatalf("calls %q, asked %v", s.calls, asked)
			}
		})
	}
}

func TestBootstrapErrorSaysWhatChanged(t *testing.T) {
	t.Parallel()
	s := newScheduleFixture(t)
	s.loaded()
	s.fail["bootstrap"] = errors.New("boom")
	wantMessage(t, s.install(), []string{"boom", "wrote " + s.record, "wrote " + s.plist, "unloaded the launchd job gui/501/" + AgentLabel}, nil)

	s.fail["bootout"] = errors.New("busy")
	answer := s.launchd.Print
	s.launchd.Print = func(target string) (string, error) {
		text, err := answer(target)
		return strings.Replace(text, "last exit code = 0", "last exit code = 78", 1), err
	}
	wantMessage(t, s.install(), []string{"bootout gui/501/" + AgentLabel + ", which failed (busy)", "can still be loaded"},
		[]string{"wrote ", "unloaded", "not loaded"})
}

func TestUninstallErrorSaysWhatChanged(t *testing.T) {
	t.Parallel()
	s := newScheduleFixture(t)
	if err := s.install(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.launchd.AgentsDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.launchd.AgentsDir, 0o755) })
	uninstall := func() error { return s.env.ScheduleUninstall(s.launchd, io.Discard) }
	wantMessage(t, uninstall(), []string{"permission denied", "removed " + s.record, "unloaded the launchd job gui/501/" + AgentLabel},
		[]string{"removed " + s.plist, "did not change"})
	s.fail["bootout"] = errors.New("not loaded")
	wantMessage(t, uninstall(), []string{"permission denied", "wk did not change a launchd job, a plist or the schedule"}, nil)
}
