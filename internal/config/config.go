// Package config reads the per-repository dials from ~/.wk/<repo>.toml.
//
// Every dial has a generic default, so nothing specific to one repository is compiled in; the
// repository's own values live in its file.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Command is one program run inside a checkout, with Dir relative to the checkout's root.
type Command struct {
	Dir string   `toml:"dir"`
	Run []string `toml:"run"`
}

// Template is the tree every workspace clones from. With FollowBase, a base branch that moved
// without a RefreshOn change gets a light refresh (checkout and post-clone, no build), so a
// workspace made at the base's head can skip its own post-clone commands.
type Template struct {
	Path       string    `toml:"path"`
	RefreshOn  string    `toml:"refresh_on"`
	FollowBase bool      `toml:"follow_base"`
	CloneDirs  []string  `toml:"clone_dirs"`
	CopyFiles  []string  `toml:"copy_files"`
	PostClone  []Command `toml:"post_clone"`
	Build      []Command `toml:"build"`
}

// Gates is the batch gate (PLAN-P2-P4.md section 4). The landing worker gates each batch of
// at most BatchMax changesets once, in the trial workspace at TrialDir, after BatchIdleSeconds
// of quiet; Run lists the gates in order, Env is added to each, every FreshCaches variable
// points at a fresh directory per gate run, and gating pauses while free memory is under
// MinFreeMB (0 turns the pause off). With no Run, nothing is gated and main never moves by
// itself (PD-11).
type Gates struct {
	Env              map[string]string `toml:"env"`
	TrialDir         string            `toml:"trial_dir"`
	BatchMax         int               `toml:"batch_max"`
	BatchIdleSeconds int               `toml:"batch_idle_seconds"`
	MinFreeMB        int               `toml:"min_free_mb"`
	FreshCaches      []string          `toml:"fresh_caches"`
	Run              []GateRun         `toml:"run"`
}

// GateRun is one [[gates.run]] entry: Run is the argument vector, run in Dir under the trial's
// root; a variable of NeedsEnv unset in the environment the gate runs with (the worker's own
// with [gates.env] over it) makes the gate skip, which never counts as a pass. A gate that runs
// past TimeoutSeconds is killed and fails; 0 means no limit.
type GateRun struct {
	Name           string   `toml:"name"`
	Dir            string   `toml:"dir"`
	Run            []string `toml:"run"`
	NeedsEnv       []string `toml:"needs_env"`
	TimeoutSeconds int      `toml:"timeout_seconds"`
}

// Workspace names and shapes a `wk new` workspace. Each SparseExclude entry is a directory, or
// a pattern when it holds a glob character, such as docs/incomplete/**/*.png.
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

// New holds MaxParallel, the number of workspaces that clone and check out at once; the rest
// queue. APFS runs concurrent clones and file writes on one volume one after another, so more
// at once only makes every one of them finish late.
type New struct {
	MaxParallel int `toml:"max_parallel"`
}

// Pool is the warm workspaces made ahead under neutral names. Size counts the full ones and
// SparseSize the sparse ones; a sparse request never takes a full slot, because writing the
// sparse patterns over a full tree deletes every excluded file one by one.
type Pool struct {
	Size       int    `toml:"size"`
	SparseSize int    `toml:"sparse_size"`
	Dir        string `toml:"dir"`
}

// Leases is the path-lease guard (PLAN-P2-P4.md section 2). With Enabled, every edit needs a
// claim (G3) and the lease hook fails closed (D12); Board is the board `wk claim` reads,
// relative to the main checkout; SingleWriter holds the repository-relative paths an edit may
// touch only under its workspace's lease (D13 L1); BashGuard turns the Bash word walk on (D11).
type Leases struct {
	Enabled      bool     `toml:"enabled"`
	Board        string   `toml:"board"`
	SingleWriter []string `toml:"single_writer"`
	BashGuard    bool     `toml:"bash_guard"`
}

// Landing is the landing queue (PLAN-P2-P4.md section 3). With Enabled, `wk submit` appends to
// the queue and starts the worker, which moves Ref by compare-and-swap; Remote is where
// `wk land --apply` pushes the base branch when Push is set (D20). RequireReview refuses to
// land a changeset that names no review (owner amendment, 2026-10-16); off, D20 stands.
// FFMain fast-forwards the base branch to Ref after a green batch gate (D14); with no
// [[gates.run]] it does nothing (PD-11).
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
		// batch_max 1, a serial gate then land, until the busy fraction passes 0.5 (D16 as
		// amended 2026-10-16, decision 20).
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

// Load reads path over the defaults. A missing file is not an error: found is false and the
// defaults come back. An unknown key is an error, so a typo never silently keeps a default.
// A retired key is not unknown: its value is ignored.
func Load(path string) (cfg Config, found bool, err error) {
	cfg, found, _, err = LoadRetired(path)
	return cfg, found, err
}

// LoadRetired is Load that also names the retired keys the file still holds, sorted and as
// written. Only a command a person runs reports them: the hooks load the config on each tool
// call, and their stderr can reach an agent.
func LoadRetired(path string) (cfg Config, found bool, retired []string, err error) {
	cfg = Defaults()
	md, err := toml.DecodeFile(path, &cfg)
	if errors.Is(err, fs.ErrNotExist) {
		return Defaults(), false, nil, nil
	}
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

// retiredKeys changed nothing while they existed. They stay readable because refusing one would
// stop a live config from loading, and the worktree hook would then fall back to a plain
// worktree without a word.
var retiredKeys = []string{"new.max_seconds_cold", "new.max_mb_per_workspace", "new.burst_size", "new.burst_max_seconds"}

func sortUndecoded(undecoded []toml.Key) (retired, unknown []string) {
	for _, k := range undecoded {
		name := k.String()
		// The decoder matches keys to fields without regard to case, so these do too.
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
	// The worker would then move the base branch by itself, which only wk land --apply does
	// until P4 (PD-6; row 4 audit 1, N1).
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

// Show writes cfg as TOML, under a comment that names the file it came from and whether that
// file was found, so the effective value of every dial can be read in one place (D26).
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

// validate refuses an empty board and a single-writer entry that is not a clean
// repository-relative path, because the judgment compares paths as written and an unclean entry
// would never match the path it means.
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

// validate refuses an empty or malformed branch pattern, because gc would otherwise match nothing
// with it and say nothing.
func (g GC) validate() error {
	for i, p := range g.BranchPatterns {
		if _, err := path.Match(p, ""); p == "" || err != nil {
			return fmt.Errorf("gc.branch_patterns[%d]: %q is not a branch name glob", i, p)
		}
	}
	return nil
}

// validate refuses a ref outside refs/heads/, because the worker's compare-and-swap and
// `wk land` both read it as a branch, and an empty remote, which git would read as a URL.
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

// validate refuses a trial outside the main checkout or at the checkout itself, a batch of
// fewer than one, a negative wait or floor, an empty cache name, and a bad gate, because the
// worker would otherwise find each of them only when it gates.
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

// validateRuns refuses a bad gate and two gates of one name, because the log, gates.json,
// wk status and a failed changeset's gate line name a gate by its name alone.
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

// validate refuses a gate with no name or no command, a dir outside the checkout, a needs_env
// entry that is not a variable name (an empty one would make the gate skip for ever), and a
// negative timeout.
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

// checkRelative refuses an absolute path or one that climbs out: every path in the file is
// relative to the repository's main checkout and must stay inside it.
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
