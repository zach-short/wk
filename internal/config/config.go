package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type Command struct {
	Dir string   `toml:"dir"`
	Run []string `toml:"run"`
}

type Template struct {
	Path       string    `toml:"path"`
	RefreshOn  string    `toml:"refresh_on"`
	FollowBase bool      `toml:"follow_base"`
	CloneDirs  []string  `toml:"clone_dirs"`
	CopyFiles  []string  `toml:"copy_files"`
	PostClone  []Command `toml:"post_clone"`
	Build      []Command `toml:"build"`
}

type Gates struct {
	Env              map[string]string `toml:"env"`
	TrialDir         string            `toml:"trial_dir"`
	BatchMax         int               `toml:"batch_max"`
	BatchIdleSeconds int               `toml:"batch_idle_seconds"`
	MinFreeMB        int               `toml:"min_free_mb"`
	FreshCaches      []string          `toml:"fresh_caches"`
	Run              []GateRun         `toml:"run"`
}

type GateRun struct {
	Name           string   `toml:"name"`
	Dir            string   `toml:"dir"`
	Run            []string `toml:"run"`
	NeedsEnv       []string `toml:"needs_env"`
	TimeoutSeconds int      `toml:"timeout_seconds"`
}

type Workspace struct {
	Dir           string   `toml:"dir"`
	Branch        string   `toml:"branch"`
	Base          string   `toml:"base"`
	Sparse        bool     `toml:"sparse"`
	SparseExclude []string `toml:"sparse_exclude"`
}

type Hook struct {
	Dir    string `toml:"dir"`
	Branch string `toml:"branch"`
}

// GC holds gc's windows. A subagent worktree with a stop marker needs only StoppedQuietMinutes
// of quiet; one without a marker needs UnmarkedAgentQuietHours, because a running subagent
// leaves no process inside its worktree between tool calls. BranchPatterns are path.Match globs
// naming more branches whose orphans gc may delete, beside hook.branch and workspace.branch; a
// renamed subagent branch such as row-65-build needs one, and none is the default.
type GC struct {
	QuietMinutes            int      `toml:"quiet_minutes"`
	StoppedQuietMinutes     int      `toml:"stopped_quiet_minutes"`
	UnmarkedAgentQuietHours int      `toml:"unmarked_agent_quiet_hours"`
	ApplyIntervalMinutes    int      `toml:"apply_interval_minutes"`
	BranchPatterns          []string `toml:"branch_patterns"`
}

type New struct {
	MaxParallel int `toml:"max_parallel"`
}

type Pool struct {
	Size       int    `toml:"size"`
	SparseSize int    `toml:"sparse_size"`
	Dir        string `toml:"dir"`
}

type Leases struct {
	Enabled      bool     `toml:"enabled"`
	Board        string   `toml:"board"`
	SingleWriter []string `toml:"single_writer"`
	BashGuard    bool     `toml:"bash_guard"`
}

type Landing struct {
	Enabled       bool   `toml:"enabled"`
	Ref           string `toml:"ref"`
	Remote        string `toml:"remote"`
	Push          bool   `toml:"push"`
	RequireReview bool   `toml:"require_review"`
	FFMain        bool   `toml:"ff_main"`
}

type Config struct {
	Template  Template  `toml:"template"`
	Gates     Gates     `toml:"gates"`
	Workspace Workspace `toml:"workspace"`
	Hook      Hook      `toml:"hook"`
	GC        GC        `toml:"gc"`
	New       New       `toml:"new"`
	Pool      Pool      `toml:"pool"`
	Leases    Leases    `toml:"leases"`
	Landing   Landing   `toml:"landing"`
}

const (
	RowPlaceholder  = "{row}"
	NamePlaceholder = "{name}"
	SlotPlaceholder = "{slot}"
)

func Defaults() Config {
	return Config{
		Template: Template{
			Path:       ".claude/worktrees/wk-template",
			FollowBase: true,
			CloneDirs:  []string{"node_modules"},
		},
		Gates: Gates{
			Env: map[string]string{}, TrialDir: ".claude/worktrees/wk-trial", BatchMax: 1,
			BatchIdleSeconds: 120, MinFreeMB: 2048, FreshCaches: []string{"GOCACHE", "GOLANGCI_LINT_CACHE"},
		},
		Workspace: Workspace{
			Dir:    ".claude/worktrees/wk-" + RowPlaceholder,
			Branch: "wk/" + RowPlaceholder,
			Base:   "main",
		},
		Hook: Hook{
			Dir:    ".claude/worktrees/" + NamePlaceholder,
			Branch: "worktree-" + NamePlaceholder,
		},
		GC:      GC{QuietMinutes: 60, StoppedQuietMinutes: 15, UnmarkedAgentQuietHours: 24, ApplyIntervalMinutes: 60, BranchPatterns: []string{}},
		New:     New{MaxParallel: 2},
		Pool:    Pool{Dir: ".claude/worktrees/wk-pool-" + SlotPlaceholder},
		Leases:  Leases{Board: "PASSOFF.md", SingleWriter: []string{}, BashGuard: true},
		Landing: Landing{Ref: "refs/heads/wk/landing", Remote: "origin", Push: true, FFMain: true},
	}
}

func Load(path string) (cfg Config, found bool, err error) {
	cfg, found, _, err = LoadRetired(path)
	return cfg, found, err
}

func LoadRetired(path string) (cfg Config, found bool, retired []string, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Defaults(), false, nil, nil
	}
	if err != nil {
		return Config{}, true, nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := refuseRepeatedKeys(string(data)); err != nil {
		return Config{}, true, nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg = Defaults()
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return Config{}, true, nil, fmt.Errorf("%s: %w", path, err)
	}
	retired, unknown := sortUndecoded(md.Undecoded())
	if len(unknown) > 0 {
		return Config{}, true, nil, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(unknown, ", "))
	}
	if err := cfg.validate(); err != nil {
		return Config{}, true, nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, true, retired, nil
}

// refuseRepeatedKeys finds keys that differ only in case. The decoder matches a key to a field in
// any case and walks a table in map order, so which of two such keys wins changes between loads.
func refuseRepeatedKeys(data string) error {
	var table map[string]any
	if _, err := toml.Decode(data, &table); err != nil {
		return err
	}
	spellings := map[string][]string{}
	collectSpellings(reflect.TypeFor[Config](), table, "", "", spellings)
	for _, key := range slices.Sorted(maps.Keys(spellings)) {
		if written := spellings[key]; len(written) > 1 {
			slices.Sort(written)
			return fmt.Errorf("%s is set more than once: %s", key, strings.Join(written, ", "))
		}
	}
	return nil
}

// collectSpellings maps the key of each setting to the spellings the file has for it. The keys of a
// Go map such as gates.env stay apart by case, because the decoder keeps them apart.
func collectSpellings(t reflect.Type, value any, key, written string, spellings map[string][]string) {
	if table, ok := value.(map[string]any); ok && (t.Kind() == reflect.Struct || t.Kind() == reflect.Map) {
		for name, v := range table {
			canonical, elem := name, reflect.Type(nil)
			if t.Kind() == reflect.Map {
				elem = t.Elem()
			} else if f, ok := fieldFor(t, name); ok {
				canonical, elem = f.Tag.Get("toml"), f.Type
			} else {
				continue
			}
			collectSpellings(elem, v, joinKey(key, canonical), joinKey(written, name), spellings)
		}
		return
	}
	spellings[key] = append(spellings[key], written)
	if list := reflect.ValueOf(value); t.Kind() == reflect.Slice && list.Kind() == reflect.Slice {
		for i := range list.Len() {
			index := fmt.Sprintf("[%d]", i)
			collectSpellings(t.Elem(), list.Index(i).Interface(), key+index, written+index, spellings)
		}
	}
}

func fieldFor(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		if f := t.Field(i); strings.EqualFold(f.Tag.Get("toml"), name) {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

func joinKey(table, name string) string {
	if table == "" {
		return name
	}
	return table + "." + name
}

// retiredKeys changed nothing while they existed. They stay readable because refusing one would
// stop a live config from loading, and the worktree hook would then fall back to a plain
// worktree without a word.
var retiredKeys = []string{"new.max_seconds_cold", "new.max_mb_per_workspace", "new.burst_size", "new.burst_max_seconds"}

func sortUndecoded(undecoded []toml.Key) (retired, unknown []string) {
	for _, k := range undecoded {
		name := k.String()
		if slices.ContainsFunc(retiredKeys, func(r string) bool { return strings.EqualFold(r, name) }) {
			retired = append(retired, name)
		} else {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(retired)
	slices.Sort(unknown)
	return retired, unknown
}

func (c Config) validate() error {
	paths := map[string]string{
		"template.path":       c.Template.Path,
		"workspace.dir":       c.Workspace.Dir,
		"hook.dir":            c.Hook.Dir,
		"pool.dir":            c.Pool.Dir,
		"template.refresh_on": c.Template.RefreshOn,
		"leases.board":        c.Leases.Board,
	}
	for _, list := range []struct {
		key   string
		paths []string
	}{
		{"template.clone_dirs", c.Template.CloneDirs},
		{"template.copy_files", c.Template.CopyFiles},
		{"workspace.sparse_exclude", c.Workspace.SparseExclude},
	} {
		for i, p := range list.paths {
			paths[fmt.Sprintf("%s[%d]", list.key, i)] = p
		}
	}
	for _, cmds := range []struct {
		key  string
		list []Command
	}{{"template.post_clone", c.Template.PostClone}, {"template.build", c.Template.Build}} {
		for i, cmd := range cmds.list {
			if len(cmd.Run) == 0 {
				return fmt.Errorf("%s[%d].run is empty", cmds.key, i)
			}
			paths[fmt.Sprintf("%s[%d].dir", cmds.key, i)] = cmd.Dir
		}
	}
	for key, p := range paths {
		if err := checkRelative(p); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	for key, v := range map[string]string{"template.path": c.Template.Path, "workspace.base": c.Workspace.Base} {
		if v == "" {
			return fmt.Errorf("%s is empty", key)
		}
	}
	if !strings.Contains(c.Workspace.Dir, RowPlaceholder) || !strings.Contains(c.Workspace.Branch, RowPlaceholder) {
		return fmt.Errorf("workspace.dir and workspace.branch must both hold %s", RowPlaceholder)
	}
	if !strings.Contains(c.Hook.Dir, NamePlaceholder) || !strings.Contains(c.Hook.Branch, NamePlaceholder) {
		return fmt.Errorf("hook.dir and hook.branch must both hold %s", NamePlaceholder)
	}
	if !strings.Contains(c.Pool.Dir, SlotPlaceholder) {
		return fmt.Errorf("pool.dir must hold %s", SlotPlaceholder)
	}
	if err := c.Leases.validate(); err != nil {
		return err
	}
	if err := c.GC.validate(); err != nil {
		return err
	}
	if err := c.Landing.validate(); err != nil {
		return err
	}
	if err := c.Gates.validate(); err != nil {
		return err
	}
	if c.Landing.Ref == "refs/heads/"+c.Workspace.Base {
		return fmt.Errorf("landing.ref %q is the base branch workspace.base, which only wk land --apply moves", c.Landing.Ref)
	}
	if c.Pool.Size < 0 || c.Pool.SparseSize < 0 {
		return fmt.Errorf("pool.size and pool.sparse_size must not be negative")
	}
	// A quiet window of 0 would let gc remove a worktree a session made a second ago, before
	// the session's process has moved into it.
	for key, v := range map[string]int{
		"gc.quiet_minutes":              c.GC.QuietMinutes,
		"gc.stopped_quiet_minutes":      c.GC.StoppedQuietMinutes,
		"gc.unmarked_agent_quiet_hours": c.GC.UnmarkedAgentQuietHours,
		"gc.apply_interval_minutes":     c.GC.ApplyIntervalMinutes,
		"new.max_parallel":              c.New.MaxParallel,
	} {
		if v < 1 {
			return fmt.Errorf("%s is %d; it must be at least 1", key, v)
		}
	}
	return nil
}

func Show(w io.Writer, cfg Config, path string, found bool) error {
	state := "found"
	if !found {
		state = "not found; these are the defaults"
	}
	if _, err := fmt.Fprintf(w, "# %s (%s)\n", path, state); err != nil {
		return err
	}
	return toml.NewEncoder(w).Encode(cfg)
}

func (l Leases) validate() error {
	if l.Board == "" {
		return fmt.Errorf("leases.board is empty")
	}
	for i, p := range l.SingleWriter {
		base := strings.TrimSuffix(p, "/")
		if err := checkRelative(p); err != nil || base == "" || base == "." || path.Clean(base) != base {
			return fmt.Errorf("leases.single_writer[%d]: %q is not a clean path relative to the main checkout", i, p)
		}
	}
	return nil
}

func (g GC) validate() error {
	for i, p := range g.BranchPatterns {
		if _, err := path.Match(p, ""); p == "" || err != nil {
			return fmt.Errorf("gc.branch_patterns[%d]: %q is not a branch name glob", i, p)
		}
	}
	return nil
}

func (l Landing) validate() error {
	const heads = "refs/heads/"
	if !strings.HasPrefix(l.Ref, heads) || len(l.Ref) == len(heads) {
		return fmt.Errorf("landing.ref %q must start with %s and name a branch", l.Ref, heads)
	}
	if l.Remote == "" {
		return fmt.Errorf("landing.remote is empty")
	}
	return nil
}

func (g Gates) validate() error {
	if g.TrialDir == "" {
		return errors.New("gates.trial_dir is empty")
	}
	if err := checkRelative(g.TrialDir); err != nil {
		return fmt.Errorf("gates.trial_dir: %w", err)
	}
	if filepath.Clean(g.TrialDir) == "." {
		return fmt.Errorf("gates.trial_dir %q is the main checkout itself; the trial needs a directory of its own", g.TrialDir)
	}
	if g.BatchMax < 1 {
		return fmt.Errorf("gates.batch_max is %d; it must be at least 1", g.BatchMax)
	}
	if g.BatchIdleSeconds < 0 || g.MinFreeMB < 0 {
		return errors.New("gates.batch_idle_seconds and gates.min_free_mb must not be negative")
	}
	for i, v := range g.FreshCaches {
		if !variableName(v) {
			return fmt.Errorf("gates.fresh_caches[%d]: %q is not a variable name", i, v)
		}
	}
	return g.validateRuns()
}

func (g Gates) validateRuns() error {
	first := map[string]int{}
	for i, r := range g.Run {
		if err := r.validate(i); err != nil {
			return err
		}
		if j, ok := first[r.Name]; ok {
			return fmt.Errorf("gates.run[%d]: the name %q is gates.run[%d]'s too; each gate needs its own name", i, r.Name, j)
		}
		first[r.Name] = i
	}
	return nil
}

func (r GateRun) validate(i int) error {
	if r.Name == "" {
		return fmt.Errorf("gates.run[%d].name is empty", i)
	}
	if len(r.Run) == 0 || r.Run[0] == "" {
		return fmt.Errorf("gates.run[%d] (%s): run is empty", i, r.Name)
	}
	if err := checkRelative(r.Dir); err != nil {
		return fmt.Errorf("gates.run[%d].dir: %w", i, err)
	}
	for j, v := range r.NeedsEnv {
		if !variableName(v) {
			return fmt.Errorf("gates.run[%d].needs_env[%d] (%s): %q is not a variable name", i, j, r.Name, v)
		}
	}
	if r.TimeoutSeconds < 0 {
		return fmt.Errorf("gates.run[%d].timeout_seconds (%s) is %d; it must not be negative, and 0 means no limit", i, r.Name, r.TimeoutSeconds)
	}
	return nil
}

func variableName(v string) bool { return v != "" && !strings.ContainsAny(v, "= ") }

func checkRelative(p string) error {
	if p == "" {
		return nil
	}
	if filepath.IsAbs(p) {
		return fmt.Errorf("%q is absolute; paths are relative to the main checkout", p)
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return fmt.Errorf("%q leaves the main checkout", p)
		}
	}
	return nil
}
