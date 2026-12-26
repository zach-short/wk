package wk

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

const (
	StepConfig   = "config"
	StepTemplate = "template"
	StepHooks    = "hooks"
	StepSchedule = "schedule"
)

// MissingSteps only reads. It does not use Open or Resolve, which make the state directory and
// record the checkout.
func MissingSteps(home, dir string, l Launchd, log io.Writer) ([]string, error) {
	repo, err := gitx.Resolve(dir)
	if err != nil {
		return nil, err
	}
	cfg, found, err := config.Load(filepath.Join(home, repo.Name+".toml"))
	if err != nil {
		return nil, err
	}
	e := &Env{Repo: repo, Cfg: cfg, State: filepath.Join(home, repo.Name), home: home, log: &syncWriter{w: log}, clock: time.Now, sleep: time.Sleep}
	template, err := e.hasTemplate()
	if err != nil {
		return nil, err
	}
	hooks, err := e.hasHooks(template)
	if err != nil {
		return nil, err
	}
	scheduled, err := e.isScheduled(l)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, step := range []struct {
		name string
		done bool
	}{{StepConfig, found}, {StepTemplate, template}, {StepHooks, hooks}, {StepSchedule, scheduled}} {
		if !step.done {
			missing = append(missing, step.name)
		}
	}
	return missing, nil
}

func (e *Env) hasTemplate() (bool, error) {
	_, made, err := e.readState()
	if err != nil || !made || checkoutGone(e.TemplateDir()) {
		return false, err
	}
	return hasMarker(e.TemplateDir())
}

func (e *Env) hasHooks(template bool) (bool, error) {
	if !template {
		return false, nil
	}
	leases, err := e.leaseEntries()
	if err != nil {
		return false, err
	}
	for _, root := range []string{e.Repo.Primary, e.TemplateDir()} {
		installed, err := hooksInstalled(filepath.Join(root, filepath.FromSlash(settingsFile)), leases...)
		if err != nil || !installed {
			return false, err
		}
	}
	return true, nil
}

func (e *Env) isScheduled(l Launchd) (bool, error) {
	path, err := readSource(filepath.Join(e.State, scheduledFile))
	if err != nil || path == nil {
		return false, err
	}
	if !holdsSchedule(e.Repo.Primary, strings.TrimSuffix(string(path), "\n")) {
		return false, nil
	}
	if _, err := os.Stat(l.plistPath(AgentLabel)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return l.loadedFor(e.home), nil
}

func (l Launchd) loadedFor(home string) bool {
	if l.Print == nil {
		return true
	}
	job, err := l.job(AgentLabel)
	if err != nil || !job.loaded {
		return false
	}
	other, found := job.wkHome()
	return !found || sameHome(other, home)
}
