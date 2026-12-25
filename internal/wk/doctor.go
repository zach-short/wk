package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/settings"
)

type Doctor struct {
	Repos    []RepoHealth `json:"repos"`
	coverage bool
}

type RepoHealth struct {
	Name string `json:"name"`
	Path string `json:"path"`
	*CheckoutDetail
	FolderExists      *bool      `json:"folder_exists"`
	HooksInstalled    *bool      `json:"hooks_installed"`
	Scheduled         bool       `json:"scheduled"`
	TemplateRefreshed *time.Time `json:"template_refreshed"`
	LastHookCall      *time.Time `json:"last_hook_call"`
	SlotsFile         bool       `json:"slots_file"`
	Fix               string     `json:"fix"`
}

func ReadDoctor(home string) (Doctor, error) {
	return ReadDoctorCoverage(home, false)
}

func ReadDoctorCoverage(home string, includeState bool) (Doctor, error) {
	d := Doctor{Repos: []RepoHealth{}, coverage: includeState}
	listed, err := listedRepos(home, includeState)
	if err != nil {
		return d, err
	}
	names := slices.Collect(maps.Keys(listed))
	if includeState {
		recorded, err := reposWithState(home)
		if err != nil {
			return d, err
		}
		names = append(names, recorded...)
	}
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		rows, err := readRows(home, name, listed, includeState)
		if err != nil {
			return d, fmt.Errorf("%s: %w", name, err)
		}
		d.Repos = append(d.Repos, rows...)
	}
	return d, nil
}

func readRows(home, name string, listed map[string]bool, coverage bool) ([]RepoHealth, error) {
	configured, isListed := listed[name]
	scheduled, err := readScheduledHealth(home, name)
	if err != nil {
		return nil, err
	}
	if isListed && !configured {
		scheduled.Fix = scheduled.unconfiguredFix()
	}
	switch {
	case !coverage:
		return []RepoHealth{scheduled}, nil
	case !isListed:
		scheduled.Fix = ""
	}
	return coverageRows(home, scheduled)
}

func (d Doctor) NeedsAction() bool {
	return slices.ContainsFunc(d.Repos, func(r RepoHealth) bool { return r.Fix != "" })
}

func listedRepos(home string, includeState bool) (map[string]bool, error) {
	entries, err := readHome(home)
	if err != nil {
		return nil, err
	}
	configured := make(map[string]bool)
	for _, entry := range entries {
		if name, ok := configuredRepo(entry); ok {
			configured[name] = true
		} else if includeState && entry.IsDir() && hasRepoState(filepath.Join(home, entry.Name())) {
			configured[entry.Name()] = false
		}
	}
	return configured, nil
}

func readHome(home string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func hasRepoState(state string) bool {
	for _, path := range []string{adminLockFile(state), filepath.Join(state, scheduledFile), filepath.Join(state, "hook.log"), filepath.Join(state, "template.json")} {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func configuredRepo(entry fs.DirEntry) (string, bool) {
	name, ok := strings.CutSuffix(entry.Name(), ".toml")
	return name, ok && !entry.IsDir() && !isMachineConfig(name) && !strings.HasSuffix(name, ".slots")
}

func isMachineConfig(name string) bool { return name == "machine" || name == "disk" }

func readScheduledHealth(home, name string) (RepoHealth, error) {
	r := RepoHealth{Name: name}
	state := filepath.Join(home, name)
	var err error
	if r.Path, r.Scheduled, err = readScheduled(state); err != nil {
		return r, err
	}
	if r.TemplateRefreshed, err = lastRefresh(state); err != nil {
		return r, err
	}
	if r.LastHookCall, err = lastHookCall(state); err != nil {
		return r, err
	}
	r.SlotsFile = exists(filepath.Join(home, name+".slots.toml"))
	hooksErr := r.readCheckout()
	r.Fix = r.fix(home, hooksErr)
	return r, nil
}

func readScheduled(state string) (primary string, scheduled bool, err error) {
	b, err := os.ReadFile(filepath.Join(state, scheduledFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSuffix(string(b), "\n"), true, nil
}

func lastRefresh(state string) (*time.Time, error) {
	b, err := os.ReadFile(filepath.Join(state, "template.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s templateState
	if json.Unmarshal(b, &s) != nil || s.RefreshedAt.IsZero() {
		return nil, nil
	}
	return &s.RefreshedAt, nil
}

func lastHookCall(state string) (*time.Time, error) {
	b, err := os.ReadFile(filepath.Join(state, "hook.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range slices.Backward(strings.Split(string(b), "\n")) {
		stamp, _, _ := strings.Cut(line, " ")
		if at, err := time.Parse(time.RFC3339, stamp); err == nil {
			return &at, nil
		}
	}
	return nil, nil
}

func (r *RepoHealth) readCheckout() error {
	if !filepath.IsAbs(r.Path) {
		r.Path = ""
		return nil
	}
	info, err := os.Stat(r.Path)
	there := err == nil && info.IsDir()
	r.FolderExists = &there
	if !there {
		return nil
	}
	installed, err := hooksInstalled(filepath.Join(r.Path, filepath.FromSlash(settingsFile)))
	if err != nil {
		return err
	}
	r.HooksInstalled = &installed
	return nil
}

type hookGroups map[string][]struct {
	Hooks []struct {
		Command string `json:"command"`
	} `json:"hooks"`
}

func hooksInstalled(path string, extra ...settings.Entry) (bool, error) {
	b, err := readSource(path)
	if err != nil || len(b) == 0 {
		return false, err
	}
	var file struct {
		Hooks hookGroups `json:"hooks"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	for _, en := range append(slices.Clone(settings.Entries), extra...) {
		if !file.Hooks.runs(en) {
			return false, nil
		}
	}
	return true, nil
}

func (g hookGroups) runs(en settings.Entry) bool {
	for _, group := range g[en.Event] {
		for _, h := range group.Hooks {
			verb := strings.TrimSuffix(strings.TrimSpace(h.Command), " || true")
			if settings.IsWK(h.Command) && strings.HasSuffix(verb, " "+en.Verb) {
				return true
			}
		}
	}
	return false
}

func (r RepoHealth) fix(home string, hooksErr error) string {
	if broken := r.configFix(home); broken != "" {
		return broken
	}
	switch {
	case r.Path == "":
		return fmt.Sprintf("not scheduled, so its checkout is unknown: wk --repo <main checkout of %s> init", r.Name)
	case !*r.FolderExists:
		return r.goneFix(home)
	}
	return r.setupFix(hooksErr)
}

func (r RepoHealth) configFix(home string) string {
	configPath := filepath.Join(home, r.Name+".toml")
	if _, _, err := config.Load(configPath); err != nil {
		return fmt.Sprintf("the config does not load (%v): edit %s", err, shellWord(configPath))
	}
	return ""
}

func (r RepoHealth) unconfiguredFix() string {
	if r.Scheduled && r.Path != "" {
		return "scheduled without a project config: verify the checkout and cleanup defaults"
	}
	return "repository state without a project config: verify the checkout and whether it needs scheduled cleanup"
}

func (r RepoHealth) setupFix(hooksErr error) string {
	if hooksErr != nil {
		return fmt.Sprintf("the hooks cannot be read (%v): repair the file, then %s", hooksErr, r.initCommand())
	}
	var missing []string
	if !*r.HooksInstalled {
		missing = append(missing, "no hooks")
	}
	if r.TemplateRefreshed == nil {
		missing = append(missing, "no template")
	}
	if len(missing) == 0 {
		return ""
	}
	return strings.Join(missing, " and ") + ": " + r.initCommand()
}

func (r RepoHealth) initCommand() string {
	return "wk --repo " + shellWord(r.Path) + " init"
}

func (r RepoHealth) goneFix(home string) string {
	archive := filepath.Join(home, "archive")
	var moved []string
	configPath := filepath.Join(home, r.Name+".toml")
	if _, err := os.Lstat(configPath); err == nil && !isMachineConfig(r.Name) {
		moved = append(moved, shellWord(configPath))
	}
	for _, file := range []string{r.Name, r.Name + ".slots.toml"} {
		if p := filepath.Join(home, file); exists(p) {
			moved = append(moved, shellWord(p))
		}
	}
	return fmt.Sprintf("%s is gone: clone it there again and run %s, or retire it: mkdir -p %s && mv %s %s",
		r.Path, r.initCommand(), shellWord(archive), strings.Join(moved, " "), shellWord(archive))
}

func shellWord(s string) string {
	if !strings.ContainsAny(s, " \t\n'\"\\$`&|;<>()*?[]#~!{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (d Doctor) Text() string {
	if len(d.Repos) == 0 {
		if d.coverage {
			return "no repository is configured or recorded\n"
		}
		return "no repository is configured\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, strings.Join(d.header(), "\t"))
	for _, r := range d.Repos {
		_, _ = fmt.Fprintln(w, strings.Join(r.cells(), "\t"))
	}
	_ = w.Flush()
	if d.NeedsAction() {
		b.WriteString("\n")
	}
	for _, r := range d.Repos {
		if r.Fix != "" {
			fmt.Fprintf(&b, "%s: %s\n", r.Name, r.Fix)
		}
	}
	return b.String()
}

func (d Doctor) header() []string {
	columns := []string{"NAME", "CHECKOUT", "FOLDER", "HOOKS", "SCHEDULED", "TEMPLATE REFRESHED", "LAST HOOK CALL", "SLOTS FILE"}
	if d.coverage {
		columns = slices.Insert(columns, 3, "WORKTREES")
		columns = slices.Insert(columns, 2, "CONFIGURED")
	}
	return columns
}

func (r RepoHealth) cells() []string {
	path := r.Path
	if path == "" {
		path = "unknown"
	}
	cells := []string{r.Name, path, yesNo(r.FolderExists), yesNo(r.HooksInstalled), yesNo(&r.Scheduled),
		stampText(r.TemplateRefreshed), stampText(r.LastHookCall), yesNo(&r.SlotsFile)}
	if r.CheckoutDetail != nil {
		cells = slices.Insert(cells, 3, countText(r.LinkedWorktrees))
		cells = slices.Insert(cells, 2, yesNo(&r.Configured))
	}
	return cells
}

func yesNo(v *bool) string {
	switch {
	case v == nil:
		return "unknown"
	case *v:
		return "yes"
	}
	return "no"
}

func stampText(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.Local().Format("2006-01-02 15:04")
}
