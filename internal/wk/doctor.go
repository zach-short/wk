package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/settings"
)

type Doctor struct {
	Repos    []RepoHealth `json:"repos"`
	coverage bool
}

type RepoHealth struct {
	Name              string     `json:"name"`
	Path              string     `json:"path"`
	Configured        bool       `json:"configured"`
	LinkedWorktrees   *int       `json:"linked_worktrees"`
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
	names, err := repoNames(home, includeState)
	if err != nil {
		return d, err
	}
	for _, name := range names {
		rows, err := readHealth(home, name)
		if err != nil {
			return d, fmt.Errorf("%s: %w", name, err)
		}
		d.Repos = append(d.Repos, rows...)
	}
	return d, nil
}

func (d Doctor) NeedsAction() bool {
	return slices.ContainsFunc(d.Repos, func(r RepoHealth) bool { return r.Fix != "" })
}

func repoNames(home string, includeState bool) ([]string, error) {
	entries, err := os.ReadDir(home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if name, ok := configuredRepo(entry); ok {
			names = append(names, name)
		} else if includeState && holdsRepoState(filepath.Join(home, entry.Name())) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func configuredRepo(entry fs.DirEntry) (string, bool) {
	name, ok := strings.CutSuffix(entry.Name(), ".toml")
	return name, ok && !entry.IsDir() && !isMachineConfig(name) && !strings.HasSuffix(name, ".slots")
}

func isMachineConfig(name string) bool { return name == "machine" || name == "disk" }

var repoStateFiles = []string{
	checkoutsDir, scheduledFile, goneFile, "gc.log", "hook.log", "git-admin.lock",
	"template.json", "template.lock", "pool.lock", "pool-fill.lock", "pool.log",
	"leases.json", "leases.lock", "queue.jsonl", "landing.lock", "landing.log",
	"trial.lock", "trial.making", "gates.json", "create-0.lock",
}

func holdsRepoState(dir string) bool {
	return slices.ContainsFunc(repoStateFiles, func(f string) bool { return exists(filepath.Join(dir, f)) })
}

func readHealth(home, name string) ([]RepoHealth, error) {
	shared := RepoHealth{Name: name, Configured: !isMachineConfig(name) && exists(filepath.Join(home, name+".toml"))}
	state := filepath.Join(home, name)
	scheduledPath, scheduled, err := readScheduled(state)
	if err != nil {
		return nil, err
	}
	if shared.TemplateRefreshed, err = lastRefresh(state); err != nil {
		return nil, err
	}
	if shared.LastHookCall, err = lastHookCall(state); err != nil {
		return nil, err
	}
	shared.SlotsFile = exists(filepath.Join(home, name+".slots.toml"))
	paths, err := knownCheckouts(state, scheduledPath)
	if err != nil {
		return nil, err
	}
	live := liveCheckouts(paths)
	rows := make([]RepoHealth, len(paths))
	for i, path := range paths {
		r := shared
		r.Path = path
		r.Scheduled = scheduled && (path == "" || holdsSchedule(path, scheduledPath))
		hooksErr := r.readCheckout()
		r.Fix = r.fix(home, hooksErr, r.sharesName(len(paths), live))
		rows[i] = r
	}
	return rows, nil
}

func liveCheckouts(paths []string) int {
	n := 0
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			n++
		}
	}
	return n
}

func (r RepoHealth) sharesName(recorded, live int) bool {
	switch {
	case r.Path == "":
		return false
	case r.FolderExists == nil || !*r.FolderExists:
		return recorded > 1
	}
	return live > 1
}

func knownCheckouts(state, scheduledPath string) ([]string, error) {
	recorded, err := recordedCheckouts(state)
	if err != nil {
		return nil, err
	}
	candidates := recorded
	if !slices.ContainsFunc(recorded, func(p string) bool { return usesGitDir(p, scheduledPath) }) {
		candidates = append([]string{scheduledPath}, recorded...)
	}
	var paths []string
	for _, p := range candidates {
		known := slices.ContainsFunc(paths, func(q string) bool { return sameFolder(p, q) })
		if filepath.IsAbs(p) && !known {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return []string{""}, nil
	}
	slices.Sort(paths)
	return paths, nil
}

func sameFolder(a, b string) bool {
	if a == b {
		return true
	}
	ai, aErr := os.Stat(a)
	bi, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(ai, bi)
}

func usesGitDir(checkout, dir string) bool {
	gitDir, separate := separateGitDir(checkout)
	return separate && sameFolder(gitDir, dir)
}

func holdsSchedule(checkout, scheduled string) bool {
	return sameFolder(checkout, scheduled) || usesGitDir(checkout, scheduled)
}

func linkedWorktrees(primary string) *int {
	list, err := gitx.Worktrees(primary)
	if err != nil || len(list) == 0 || !holdsSchedule(primary, list[0].Path) {
		return nil
	}
	n := 0
	for _, w := range list[1:] {
		if !w.Prunable {
			n++
		}
	}
	return &n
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
	if r.Path == "" {
		return nil
	}
	info, err := os.Stat(r.Path)
	there := err == nil && info.IsDir()
	r.FolderExists = &there
	if !there {
		return nil
	}
	r.LinkedWorktrees = linkedWorktrees(r.Path)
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

func (r RepoHealth) fix(home string, hooksErr error, sharedName bool) string {
	configPath := filepath.Join(home, r.Name+".toml")
	if _, _, err := config.Load(configPath); r.Configured && err != nil {
		return fmt.Sprintf("the config does not load (%v): edit %s", err, shellWord(configPath))
	}
	switch {
	case r.Path == "" && !r.Configured:
		return fmt.Sprintf("its checkout is unknown: run wk --repo <main checkout of %s> gc, which records it", r.Name)
	case r.Path == "":
		return fmt.Sprintf("not scheduled, so its checkout is unknown: wk --repo <main checkout of %s> init", r.Name)
	case !*r.FolderExists && sharedName:
		return r.forgetFix(home)
	case !*r.FolderExists:
		return r.goneFix(home)
	case r.LinkedWorktrees == nil && (!r.Scheduled || !r.Configured):
		return r.unlistableFix()
	case !r.Scheduled:
		return r.scheduleFix(sharedName)
	case !r.Configured:
		return ""
	}
	if setup := r.setupFix(hooksErr); setup != "" || r.LinkedWorktrees != nil {
		return setup
	}
	return r.unlistableFix()
}

func (r RepoHealth) unlistableFix() string {
	return fmt.Sprintf("git cannot list its worktrees: check git -C %s worktree list", shellWord(r.Path))
}

func (r RepoHealth) scheduleFix(sharedName bool) string {
	if *r.LinkedWorktrees == 0 {
		return ""
	}
	if sharedName {
		return fmt.Sprintf("linked worktrees: %d, and not scheduled: another checkout is also named %s, and only one of them can be scheduled: rename one folder", *r.LinkedWorktrees, r.Name)
	}
	return fmt.Sprintf("linked worktrees: %d, and not scheduled: wk --repo %s gc schedule install", *r.LinkedWorktrees, shellWord(r.Path))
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
	files := []string{r.Name, r.Name + ".slots.toml"}
	if !isMachineConfig(r.Name) {
		files = append([]string{r.Name + ".toml"}, files...)
	}
	for _, file := range files {
		if p := filepath.Join(home, file); exists(p) {
			moved = append(moved, shellWord(p))
		}
	}
	return fmt.Sprintf("%s is gone: clone it there again and run %s, or retire it: mkdir -p %s && mv %s %s",
		r.Path, r.initCommand(), shellWord(archive), strings.Join(moved, " "), shellWord(archive))
}

func (r RepoHealth) forgetFix(home string) string {
	forget := "rm -f " + shellWord(checkoutRecord(filepath.Join(home, r.Name), r.Path))
	if r.Scheduled {
		forget = "wk --repo " + shellWord(r.Path) + " gc schedule uninstall && " + forget
	}
	return fmt.Sprintf("%s is gone: clone it there again, or forget it: %s", r.Path, forget)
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
	_, _ = fmt.Fprintln(w, "NAME\tCHECKOUT\tCONFIGURED\tFOLDER\tWORKTREES\tHOOKS\tSCHEDULED\tTEMPLATE REFRESHED\tLAST HOOK CALL\tSLOTS FILE")
	for _, r := range d.Repos {
		path := r.Path
		if path == "" {
			path = "unknown"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, path, yesNo(&r.Configured), yesNo(r.FolderExists), countText(r.LinkedWorktrees), yesNo(r.HooksInstalled),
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

func countText(n *int) string {
	if n == nil {
		return "unknown"
	}
	return strconv.Itoa(*n)
}

func stampText(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.Local().Format("2006-01-02 15:04")
}
