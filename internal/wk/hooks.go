package wk

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/settings"
	"github.com/zach-short/wk/internal/slot"
)

const (
	settingsFile        = ".claude/settings.local.json"
	trackedSettingsFile = ".claude/settings.json"
)

func TransientBinary(exe string) bool {
	return strings.Contains(exe, string(filepath.Separator)+"go-build")
}

// StablePath maps a Homebrew keg path, <prefix>/Cellar/<formula>/<version>/<rest>, to the
// formula's opt link, <prefix>/opt/<formula>/<rest>, which brew upgrade moves to the new version.
// The keg path is deleted by the next upgrade's cleanup, so hooks and the launchd agent written
// with it would stop running. Any other path is returned unchanged.
func StablePath(exe string) string {
	parts := strings.Split(exe, string(filepath.Separator))
	for i := len(parts) - 4; i >= 1; i-- {
		if parts[i] == "Cellar" {
			opt := append(append(slices.Clone(parts[:i]), "opt", parts[i+1]), parts[i+3:]...)
			return strings.Join(opt, string(filepath.Separator))
		}
	}
	return exe
}

func checkInstalled(exe string) error {
	if !filepath.IsAbs(exe) {
		return fmt.Errorf("%q is relative; wk installs only the wk binary's absolute path", exe)
	}
	if TransientBinary(exe) {
		return fmt.Errorf("%s is a go run build; run `go install ./cmd/wk` and install from that binary", exe)
	}
	return nil
}

func (e *Env) HooksInstall(exe string, out io.Writer) error {
	if err := checkInstalled(exe); err != nil {
		return err
	}
	twins, err := e.slotTwins(exe)
	if err != nil {
		return err
	}
	shared, err := e.sharedSources()
	if err != nil {
		return err
	}
	leases, err := e.leaseEntries()
	if err != nil {
		return err
	}
	return e.eachSettingsFile(out, func(path string) (bool, error) {
		return installWithTwins(path, exe, shared, twins, leases...)
	})
}

func (e *Env) leaseEntries() ([]settings.Entry, error) {
	if !e.Cfg.Leases.Enabled {
		return nil, nil
	}
	if base := filepath.Base(e.Repo.Primary); base != e.Repo.Name {
		return nil, fmt.Errorf("the main checkout's name %q is not the repository's name %q; the lease hook cannot find its state", base, e.Repo.Name)
	}
	return settings.LeaseEntries(e.Repo.Primary), nil
}

func installWithTwins(path, exe string, shared [][]byte, twins []settings.Twin, leases ...settings.Entry) (bool, error) {
	local, err := readSource(path)
	if err != nil {
		return false, err
	}
	twinsChanged, err := settings.InstallTwins(path, append(slices.Clone(shared), local), twins)
	if err != nil {
		return false, err
	}
	hooksChanged, err := settings.Install(path, exe, leases...)
	return twinsChanged || hooksChanged, err
}

func (e *Env) slotTwins(exe string) ([]settings.Twin, error) {
	sf, _, err := slot.LoadSlotsFile(filepath.Join(e.home, e.Repo.Name+".slots.toml"))
	if err != nil {
		return nil, err
	}
	twins := make([]settings.Twin, 0, len(sf.Match))
	for _, m := range sf.Match {
		prefix, ok := slot.Prefix(exe, m)
		if !ok {
			return nil, fmt.Errorf("spelling %q: the wk path or the entry cannot be quoted for the shell", m.Spelling)
		}
		twins = append(twins, settings.Twin{Spelling: m.Spelling, Prefix: prefix})
	}
	return twins, nil
}

func (e *Env) sharedSources() ([][]byte, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var sources [][]byte
	for _, path := range []string{filepath.Join(home, ".claude", "settings.json"), e.inPrimary(trackedSettingsFile)} {
		src, err := readSource(path)
		if err != nil {
			return nil, err
		}
		sources = append(sources, src)
	}
	return sources, nil
}

func readSource(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (e *Env) HooksUninstall(out io.Writer) error {
	return e.eachSettingsFile(out, settings.Uninstall)
}

func (e *Env) eachSettingsFile(out io.Writer, change func(string) (bool, error)) error {
	roots := []string{e.Repo.Primary}
	if _, err := os.Stat(e.TemplateDir()); err == nil {
		roots = append(roots, e.TemplateDir())
	} else {
		e.say("skip the template's settings: there is no template yet")
	}
	for _, root := range roots {
		path := filepath.Join(root, filepath.FromSlash(settingsFile))
		changed, err := change(path)
		if err != nil {
			return err
		}
		what := "unchanged"
		if changed {
			what = "updated"
		}
		_, _ = fmt.Fprintf(out, "%s: %s\n", path, what)
	}
	return nil
}
