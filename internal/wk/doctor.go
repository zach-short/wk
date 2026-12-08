package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/settings"
)

// Doctor is `wk doctor`: the setup of every repository with a config under home.
type Doctor struct {
	Repos []RepoHealth `json:"repos"`
}

// RepoHealth is one repository's setup. A nil FolderExists or HooksInstalled means wk cannot
// tell, which is not the same as no: only the scheduled file says where a main checkout is.
// Fix is empty when the setup is whole.
type RepoHealth struct {
	Name              string     `json:"name"`
	Path              string     `json:"path"`
	FolderExists      *bool      `json:"folder_exists"`
	HooksInstalled    *bool      `json:"hooks_installed"`
	Scheduled         bool       `json:"scheduled"`
	TemplateRefreshed *time.Time `json:"template_refreshed"`
	LastHookCall      *time.Time `json:"last_hook_call"`
	SlotsFile         bool       `json:"slots_file"`
	Fix               string     `json:"fix"`
}

// ReadDoctor only reads: it takes no lock, runs no git and, unlike Open, makes no state
// directory. A home that does not exist configures nothing.
func ReadDoctor(home string) (Doctor, error) {
	d := Doctor{Repos: []RepoHealth{}}
	entries, err := os.ReadDir(home)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	for _, entry := range entries {
		name, ok := configuredRepo(entry)
		if !ok {
			continue
		}
		r, err := readHealth(home, name)
		if err != nil {
			return d, fmt.Errorf("%s: %w", name, err)
		}
		d.Repos = append(d.Repos, r)
	}
	return d, nil
}

func (d Doctor) NeedsAction() bool {
	return slices.ContainsFunc(d.Repos, func(r RepoHealth) bool { return r.Fix != "" })
}

func configuredRepo(entry fs.DirEntry) (string, bool) {
	name, ok := strings.CutSuffix(entry.Name(), ".toml")
	return name, ok && !entry.IsDir() && name != "machine" && !strings.HasSuffix(name, ".slots")
}

func readHealth(home, name string) (RepoHealth, error) {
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

// lastRefresh reads a template.json that does not parse as no refresh, because the refresh that
// the fix runs writes the file again.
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

// lastHookCall is the stamp of the last line of hook.log that starts with one: a create also
// writes its progress there, in lines with no stamp.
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

// readCheckout fills the two fields that need the main checkout. Its error is a settings file wk
// cannot read, which is that repository's fault to name and no reason to drop the table.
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

// hooksInstalled says whether the file holds a wk command for each of settings.Entries.
func hooksInstalled(path string) (bool, error) {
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
	for _, en := range settings.Entries {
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

// fix is the one line a repository needs, in the order the faults block each other: wk init
// stops on a config that does not load, and needs a checkout to run in.
func (r RepoHealth) fix(home string, hooksErr error) string {
	configPath := filepath.Join(home, r.Name+".toml")
	if _, _, err := config.Load(configPath); err != nil {
		return fmt.Sprintf("the config does not load (%v): edit %s", err, shellWord(configPath))
	}
	switch {
	case r.Path == "":
		return fmt.Sprintf("not scheduled, so its checkout is unknown: wk --repo <main checkout of %s> init", r.Name)
	case !*r.FolderExists:
		return r.goneFix(home)
	case hooksErr != nil:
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

// goneFix moves the state aside and deletes nothing, because a config can hold hand-written
// notes.
func (r RepoHealth) goneFix(home string) string {
	archive := filepath.Join(home, "archive")
	moved := []string{filepath.Join(home, r.Name+".toml"), filepath.Join(home, r.Name)}
	if r.SlotsFile {
		moved = append(moved, filepath.Join(home, r.Name+".slots.toml"))
	}
	for i, p := range moved {
		moved[i] = shellWord(p)
	}
	return fmt.Sprintf("%s is gone: clone it there again and run %s, or retire it: mkdir -p %s && mv %s %s",
		r.Path, r.initCommand(), shellWord(archive), strings.Join(moved, " "), shellWord(archive))
}

// shellWord quotes s when a shell would not read it as one literal word.
func shellWord(s string) string {
	if !strings.ContainsAny(s, " \t\n'\"\\$`&|;<>()*?[]#~!{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (d Doctor) Text() string {
	if len(d.Repos) == 0 {
		return "no repository is configured\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "NAME\tCHECKOUT\tFOLDER\tHOOKS\tSCHEDULED\tTEMPLATE REFRESHED\tLAST HOOK CALL\tSLOTS FILE")
	for _, r := range d.Repos {
		path := r.Path
		if path == "" {
			path = "unknown"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, path, yesNo(r.FolderExists), yesNo(r.HooksInstalled),
			yesNo(&r.Scheduled), stampText(r.TemplateRefreshed), stampText(r.LastHookCall), yesNo(&r.SlotsFile))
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
