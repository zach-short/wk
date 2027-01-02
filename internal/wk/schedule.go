package wk

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

type Launchd struct {
	AgentsDir string
	Domain    string
	Control   func(args ...string) error
	Print     func(target string) (string, error)
}

const AgentLabel = "com.github.zach-short.wk.gc"

const scheduledFile = "scheduled"

const goneFile = "gone"

const forgetAfter = 7 * 24 * time.Hour

// `launchctl print` exits with this code when the domain holds no such job.
const launchctlNotLoadedExit = 113

func (e *Env) legacyLabel() string { return AgentLabel + "." + e.Repo.Name }

func (e *Env) GCLogPath() string { return filepath.Join(e.State, "gc.log") }

func (l Launchd) plistPath(label string) string {
	return filepath.Join(l.AgentsDir, label+".plist")
}

func (e *Env) ScheduleInstall(exe string, l Launchd, out io.Writer) (err error) {
	changed := &scheduleChanges{}
	defer func() { err = changed.explain(err) }()
	if err := checkInstalled(exe); err != nil {
		return err
	}
	jobs, err := refuseOtherHome(e.home, l, e.legacyLabel(), AgentLabel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.State, 0o755); err != nil {
		return err
	}
	record := filepath.Join(e.State, scheduledFile)
	if err := changed.write(record, []byte(e.Repo.Primary+"\n")); err != nil {
		return err
	}
	if err := changed.remove(filepath.Join(e.State, goneFile)); err != nil {
		return err
	}
	if err := changed.removeAgent(l, e.legacyLabel(), jobs[e.legacyLabel()]); err != nil {
		return err
	}
	repos, err := scheduledRepos(e.home)
	if err != nil {
		return err
	}
	minutes := scheduleInterval(e.home, repos)
	path := l.plistPath(AgentLabel)
	if err := changed.loadAgent(l, jobs[AgentLabel], agentPlist(exe, e.home, minutes)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s: wk gc scheduled every %d minutes for %d repositories, log %s\n", path, minutes, len(repos), e.GCLogPath())
	return nil
}

func (c *scheduleChanges) loadAgent(l Launchd, job launchdJob, body []byte) error {
	path := l.plistPath(AgentLabel)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) && job.healthy() {
		return nil
	}
	if err := os.MkdirAll(l.AgentsDir, 0o755); err != nil {
		return err
	}
	if err := c.write(path, body); err != nil {
		return err
	}
	c.bootout(l, AgentLabel, job)
	if err := l.Control("bootstrap", l.Domain, path); err != nil {
		return fmt.Errorf("launchctl bootstrap %s failed, so wk did not load the new job; run wk gc schedule install again: %w", path, err)
	}
	return nil
}

type launchdJob struct {
	loaded  bool
	printed string
}

func (j launchdJob) healthy() bool {
	if !j.loaded {
		return false
	}
	m := lastExit.FindStringSubmatch(j.printed)
	return m == nil || m[1] == "0"
}

func (j launchdJob) wkHome() (string, bool) {
	block := jobEnvironment.FindStringSubmatch(j.printed)
	if block == nil {
		return "", false
	}
	m := jobWKHome.FindStringSubmatch(block[1])
	if m == nil {
		return "", false
	}
	return m[1], true
}

var (
	jobEnvironment = regexp.MustCompile(`(?ms)^[ \t]*environment = \{$(.*?)^[ \t]*\}$`)
	jobWKHome      = regexp.MustCompile(`(?m)^[ \t]*WK_HOME => (.+)$`)
)

func (l Launchd) job(label string) (launchdJob, error) {
	if l.Print == nil {
		return launchdJob{}, nil
	}
	text, err := l.Print(l.Domain + "/" + label)
	if notLoaded(err) {
		return launchdJob{}, nil
	}
	if err != nil {
		return launchdJob{}, err
	}
	return launchdJob{loaded: true, printed: text}, nil
}

func notLoaded(err error) bool {
	var exit interface{ ExitCode() int }
	return errors.As(err, &exit) && exit.ExitCode() == launchctlNotLoadedExit
}

func sameHome(a, b string) bool { return sameFolder(filepath.Clean(a), filepath.Clean(b)) }

func refuseOtherHome(home string, l Launchd, labels ...string) (map[string]launchdJob, error) {
	jobs := map[string]launchdJob{}
	for _, label := range labels {
		job, err := l.job(label)
		if err != nil {
			return nil, fmt.Errorf("launchctl print %s/%s failed, so wk cannot tell which WK_HOME that job belongs to; run the command again when launchctl print answers: %w",
				l.Domain, label, err)
		}
		jobs[label] = job
		other, found := job.wkHome()
		if !found || sameHome(other, home) {
			continue
		}
		return nil, fmt.Errorf("the loaded launchd job %s belongs to WK_HOME %s, and this wk uses %s; run the command with WK_HOME=%s, or, if that folder's schedule is not wanted, unload the job with launchctl bootout %s/%s and run the command again",
			label, other, home, shellWord(other), l.Domain, label)
	}
	return jobs, nil
}

func (c *scheduleChanges) removeAgent(l Launchd, label string, job launchdJob) error {
	path := l.plistPath(label)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	c.bootout(l, label, job)
	return c.remove(path)
}

func (e *Env) ScheduleUninstall(l Launchd, out io.Writer) error {
	return unschedule(e.home, e.Repo.Name, l, out)
}

func ScheduleUninstallGone(home, dir string, l Launchd, out io.Writer) error {
	unchanged := &scheduleChanges{}
	repos, err := scheduledRepos(home)
	if err != nil {
		return unchanged.explain(err)
	}
	for _, r := range repos {
		if filepath.Clean(r.primary) == filepath.Clean(dir) {
			return unschedule(home, r.name, l, out)
		}
	}
	return unchanged.explain(fmt.Errorf("%s does not exist, and no scheduled repository has it as its main checkout", dir))
}

func unschedule(home, name string, l Launchd, out io.Writer) (err error) {
	changed := &scheduleChanges{}
	defer func() { err = changed.explain(err) }()
	e := &Env{Repo: gitx.Repo{Name: name}, home: home}
	jobs, err := refuseOtherHome(home, l, e.legacyLabel(), AgentLabel)
	if err != nil {
		return err
	}
	state := filepath.Join(home, name)
	for _, f := range []string{scheduledFile, goneFile} {
		if err := changed.remove(filepath.Join(state, f)); err != nil {
			return err
		}
	}
	if err := changed.removeAgent(l, e.legacyLabel(), jobs[e.legacyLabel()]); err != nil {
		return err
	}
	repos, err := scheduledRepos(home)
	if err != nil {
		return err
	}
	if len(repos) > 0 {
		_, _ = fmt.Fprintf(out, "%s: no longer scheduled; the agent stays for %d repositories\n", name, len(repos))
		return nil
	}
	if err := changed.removeAgent(l, AgentLabel, jobs[AgentLabel]); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s: removed\n", l.plistPath(AgentLabel))
	return nil
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

type scheduledRepo struct{ name, primary string }

func scheduledRepos(home string) ([]scheduledRepo, error) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, err
	}
	var repos []scheduledRepo
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(home, d.Name(), scheduledFile))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		repos = append(repos, scheduledRepo{name: d.Name(), primary: strings.TrimSuffix(string(b), "\n")})
	}
	return repos, nil
}

func scheduleInterval(home string, repos []scheduledRepo) int {
	minutes := 0
	for _, r := range repos {
		if checkoutGone(r.primary) {
			continue
		}
		cfg, _, err := config.Load(filepath.Join(home, r.name+".toml"))
		if err != nil {
			cfg = config.Defaults()
		}
		if minutes == 0 || cfg.GC.ApplyIntervalMinutes < minutes {
			minutes = cfg.GC.ApplyIntervalMinutes
		}
	}
	if minutes == 0 {
		return config.Defaults().GC.ApplyIntervalMinutes
	}
	return minutes
}

func GCScheduled(home string, now time.Time, out io.Writer) error {
	repos, err := scheduledRepos(home)
	if err != nil {
		return err
	}
	failed, forgot := 0, 0
	for _, r := range repos {
		err := passOne(home, r, now, out)
		if errors.Is(err, errForgotten) {
			forgot++
			continue
		}
		if err != nil {
			failed++
			_, _ = fmt.Fprintf(out, "%s: %v\n", r.name, err)
		}
	}
	if err := boundDefaultGoCache(home, now, out); err != nil {
		_, _ = fmt.Fprintf(out, "default go cache not trimmed: %v\n", err)
	}
	if forgot > 0 && forgot == len(repos) {
		_, _ = fmt.Fprintf(out, "no repository is scheduled now; the agent stays and does nothing until wk init schedules one, or wk gc schedule uninstall in any checkout removes it\n")
	}
	if failed > 0 {
		return fmt.Errorf("scheduled gc failed in %d of %d repositories", failed, len(repos))
	}
	return nil
}

var errForgotten = errors.New("forgotten")

func passOne(home string, r scheduledRepo, now time.Time, out io.Writer) error {
	_, err := os.Stat(r.primary)
	if errors.Is(err, fs.ErrNotExist) {
		return passGone(home, r, now, out)
	}
	if err == nil {
		if err := removeIfThere(filepath.Join(home, r.name, goneFile)); err != nil {
			return err
		}
	}
	return gcOne(home, r)
}

func passGone(home string, r scheduledRepo, now time.Time, out io.Writer) error {
	record := filepath.Join(home, r.name, goneFile)
	first, seen, err := readGone(record)
	if err != nil {
		return err
	}
	if !seen {
		if err := os.WriteFile(record, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			return err
		}
	}
	if !seen || now.Sub(first) < forgetAfter {
		_, _ = fmt.Fprintf(out, "%s: skipped, %s is gone\n", r.name, r.primary)
		return nil
	}
	for _, f := range []string{scheduledFile, goneFile} {
		if err := removeIfThere(filepath.Join(home, r.name, f)); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(out, "%s: no longer scheduled, %s has been gone since %s; its config and state stay, and wk --repo %s init (or wk gc schedule install) in a checkout there schedules it again\n",
		r.name, r.primary, first.UTC().Format(time.DateOnly), shellWord(r.primary))
	return errForgotten
}

func readGone(path string) (time.Time, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	first, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return first, err == nil, nil
}

func checkoutGone(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func gcOne(home string, r scheduledRepo) (err error) {
	log, err := os.OpenFile(filepath.Join(home, r.name, "gc.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	e, err := OpenForGC(home, r.primary, log)
	if err == nil {
		err = e.GCApply(log)
	}
	if err != nil {
		_, _ = fmt.Fprintf(log, "wk: %v\n", err)
	}
	return err
}

var lastExit = regexp.MustCompile(`(?m)^\s*last exit code = (-?\d+)(?::[ \t]*(.*\S))?\s*$`)

// ScheduleCheck prints one line when the gc agent is loaded and its last run exited
// non-zero. Exit 78 (EX_CONFIG) is launchd refusing to start the program, which an install
// fixes; any other code is a gc run that failed, whose cause is in gc.log. A missing agent, a
// failing launchctl or a last exit of 0 prints nothing. It only reads.
//
// Known gap: a job killed by a signal is reported by launchctl print on other lines (such as
// "last terminating signal" or "last exit reason"), not as "last exit code". That format was
// not captured on this machine when this was written (the read was refused), so such a job
// prints nothing here rather than a line parsed from a guessed format.
func (e *Env) ScheduleCheck(l Launchd, out io.Writer) {
	if l.Print == nil {
		return
	}
	text, err := l.Print(l.Domain + "/" + AgentLabel)
	if err != nil {
		return
	}
	m := lastExit.FindStringSubmatch(text)
	if m == nil || m[1] == "0" {
		return
	}
	code := m[1]
	if m[2] != "" {
		code += ": " + m[2]
	}
	if m[1] == "78" {
		_, _ = fmt.Fprintf(out, "gc agent %s: last exit code %s, so scheduled gc is not running; fix: wk gc schedule install\n", AgentLabel, code)
		return
	}
	_, _ = fmt.Fprintf(out, "gc agent %s: the last scheduled gc failed with exit code %s; see %s and %s\n", AgentLabel, code, filepath.Join(e.home, "gc.log"), e.GCLogPath())
}

// agentPlist names wk itself as the program, so Login Items shows the developer who signed the
// release. launchd infers a code requirement for that program. A Developer ID signature keeps it
// across releases; an ad-hoc signed wk would be refused with EX_CONFIG (78) after an upgrade, so
// releases are signed (scripts/release.sh). The agent runs from /, so that its cwd is inside no
// worktree, with the PATH of the shell that installed it, because launchd's own PATH holds no
// Homebrew git.
func agentPlist(exe, home string, minutes int) []byte {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	key := func(k string) { fmt.Fprintf(&b, "\t<key>%s</key>\n", k) }
	str := func(indent, v string) {
		fmt.Fprintf(&b, "%s<string>", indent)
		_ = xml.EscapeText(&b, []byte(v))
		b.WriteString("</string>\n")
	}
	key("Label")
	str("\t", AgentLabel)
	key("ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, a := range []string{exe, "gc", "scheduled"} {
		str("\t\t", a)
	}
	b.WriteString("\t</array>\n")
	key("EnvironmentVariables")
	b.WriteString("\t<dict>\n")
	for _, kv := range [][2]string{{"PATH", path}, {"WK_HOME", home}} {
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n", kv[0])
		str("\t\t", kv[1])
	}
	b.WriteString("\t</dict>\n")
	key("WorkingDirectory")
	str("\t", "/")
	key("StartInterval")
	fmt.Fprintf(&b, "\t<integer>%d</integer>\n", minutes*60)
	key("RunAtLoad")
	b.WriteString("\t<false/>\n")
	key("ProcessType")
	str("\t", "Background")
	key("StandardOutPath")
	str("\t", filepath.Join(home, "gc.log"))
	key("StandardErrorPath")
	str("\t", filepath.Join(home, "gc.log"))
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}
