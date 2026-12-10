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

// Launchd is where the gc agent goes and how launchctl is reached. The command line fills it
// with the real ~/Library/LaunchAgents and launchctl; the self-test with a directory and a
// recorder, so no test ever loads an agent into the owner's session. Print is the read-only
// twin of Control: it returns what `launchctl print <target>` writes and changes nothing.
type Launchd struct {
	AgentsDir string
	Domain    string
	Control   func(args ...string) error
	Print     func(target string) (string, error)
}

// AgentLabel names the one agent that cleans every scheduled repository. macOS lists each agent
// as its own row in Login Items, so one agent per repository filled that list.
const AgentLabel = "com.github.zach-short.wk.gc"

// scheduledFile, in a repository's state directory, holds its main checkout's path. Its presence
// is what puts the repository in the agent's run.
const scheduledFile = "scheduled"

// goneFile, in a repository's state directory, holds the time of the first agent pass that found
// its main checkout gone, so that the count survives a restart of the Mac.
const goneFile = "gone"

// forgetAfter is the owner's answer of 2026-12-08. A missing folder can be an external volume that
// is not mounted or a clone in progress, so one pass that finds it gone is not enough.
const forgetAfter = 7 * 24 * time.Hour

// legacyLabel is the per-repository agent of wk 0.1.x. install and uninstall remove it.
func (e *Env) legacyLabel() string { return AgentLabel + "." + e.Repo.Name }

func (e *Env) GCLogPath() string { return filepath.Join(e.State, "gc.log") }

func (l Launchd) plistPath(label string) string {
	return filepath.Join(l.AgentsDir, label+".plist")
}

// ScheduleInstall adds this repository to the scheduled ones, removes its per-repository agent
// of an older wk, and writes and loads the shared launchd agent that runs `wk gc scheduled`
// (D9, GATE 2 question 2). exe is the wk binary the agent runs, and must be an installed one: a
// `go run` binary lives in a build cache that is deleted under it.
func (e *Env) ScheduleInstall(exe string, l Launchd, out io.Writer) error {
	if err := checkInstalled(exe); err != nil {
		return err
	}
	if err := os.MkdirAll(e.State, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(e.State, scheduledFile), []byte(e.Repo.Primary+"\n"), 0o644); err != nil {
		return err
	}
	// A record left from an earlier absence would forget the repository on the next pass that
	// finds the folder gone, with no 7 days between.
	if err := removeIfThere(filepath.Join(e.State, goneFile)); err != nil {
		return err
	}
	if err := e.removeAgent(l, e.legacyLabel()); err != nil {
		return err
	}
	repos, err := scheduledRepos(e.home)
	if err != nil {
		return err
	}
	minutes := scheduleInterval(e.home, repos)
	path := l.plistPath(AgentLabel)
	body := agentPlist(exe, e.home, minutes)
	if err := e.loadAgent(l, path, body); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s: wk gc scheduled every %d minutes for %d repositories, log %s\n", path, minutes, len(repos), e.GCLogPath())
	return nil
}

// loadAgent writes the plist and loads it. An agent that is already loaded from the same plist
// and has not failed is left alone, because a reload would kill a gc run in progress.
func (e *Env) loadAgent(l Launchd, path string, body []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) && l.healthy() {
		return nil
	}
	if err := os.MkdirAll(l.AgentsDir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// bootout fails when the agent is not loaded, which is the usual case on a first install.
	_ = l.Control("bootout", l.Domain+"/"+AgentLabel)
	if err := l.Control("bootstrap", l.Domain, path); err != nil {
		return fmt.Errorf("launchctl bootstrap %s: %w; the plist is written but not loaded", path, err)
	}
	return nil
}

func (l Launchd) healthy() bool {
	if l.Print == nil {
		return false
	}
	text, err := l.Print(l.Domain + "/" + AgentLabel)
	if err != nil {
		return false
	}
	m := lastExit.FindStringSubmatch(text)
	return m == nil || m[1] == "0"
}

// removeAgent unloads an agent and deletes its plist. With no plist it does nothing.
func (e *Env) removeAgent(l Launchd, label string) error {
	path := l.plistPath(label)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	_ = l.Control("bootout", l.Domain+"/"+label)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ScheduleUninstall takes this repository out of the scheduled ones. The shared agent goes with
// the last of them.
func (e *Env) ScheduleUninstall(l Launchd, out io.Writer) error {
	return unschedule(e.home, e.Repo.Name, l, out)
}

// ScheduleUninstallGone is ScheduleUninstall for a main checkout that no longer exists, which Open
// cannot resolve: the repository is found by the path its scheduled file holds.
func ScheduleUninstallGone(home, dir string, l Launchd, out io.Writer) error {
	repos, err := scheduledRepos(home)
	if err != nil {
		return err
	}
	for _, r := range repos {
		if filepath.Clean(r.primary) == filepath.Clean(dir) {
			return unschedule(home, r.name, l, out)
		}
	}
	return fmt.Errorf("%s does not exist, and no scheduled repository has it as its main checkout", dir)
}

func unschedule(home, name string, l Launchd, out io.Writer) error {
	state := filepath.Join(home, name)
	for _, f := range []string{scheduledFile, goneFile} {
		if err := removeIfThere(filepath.Join(state, f)); err != nil {
			return err
		}
	}
	e := &Env{Repo: gitx.Repo{Name: name}, home: home}
	if err := e.removeAgent(l, e.legacyLabel()); err != nil {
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
	if err := e.removeAgent(l, AgentLabel); err != nil {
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

// scheduledRepos lists the repositories with a scheduled file under home, by name.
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

// scheduleInterval is the shortest gc.apply_interval_minutes of the repositories, so that none is
// cleaned less often than it asks. A config that cannot be read counts as the default. A
// repository whose folder is gone has nothing to clean, so it does not set the interval.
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

// GCScheduled is the agent's run: gc --apply in each scheduled repository, each writing to its
// own gc.log. One repository's failure does not stop the others. A repository whose folder is
// gone is skipped, and forgotten once it has been gone for forgetAfter (see passGone).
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
	if forgot > 0 && forgot == len(repos) {
		// Unloading the agent from inside its own run would kill this process before it exits.
		_, _ = fmt.Fprintf(out, "no repository is scheduled now; the agent stays and does nothing until wk init schedules one, or wk gc schedule uninstall in any checkout removes it\n")
	}
	if failed > 0 {
		return fmt.Errorf("scheduled gc failed in %d of %d repositories", failed, len(repos))
	}
	return nil
}

var errForgotten = errors.New("forgotten")

// passOne clears the gone record only on a stat that succeeds. Any other stat error is not a
// folder that is gone: gc runs, fails and reports it, and the count neither grows nor resets.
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

// passGone forgets a repository only on a pass at least forgetAfter after an earlier pass that
// found it gone. The time comes from the passes and not from the folder, so a Mac that was off
// for longer than forgetAfter still keeps the repository on its first pass after it starts.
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

// readGone reads a record that does not parse as no record, so the pass writes it again and the
// count starts over rather than forgetting on a time wk did not write.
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
	e, err := Open(home, r.primary, log)
	if err == nil {
		err = e.GCApply(log)
	}
	if err != nil {
		_, _ = fmt.Fprintf(log, "wk: %v\n", err)
	}
	return err
}

// lastExit reads the "last exit code = N" line of `launchctl print`. An agent that has never
// exited prints "(never exited)" there, which does not match.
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
