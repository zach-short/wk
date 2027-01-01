package wk

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/lease"
)

type leaseInput struct {
	Cwd       string `json:"cwd"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	} `json:"tool_input"`
}

type hookDenial struct {
	HookSpecificOutput struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

// LeaseHook answers `wk hook lease --repo <primary>` for one PreToolUse call read from in. A
// deny is printed on out as JSON; an allow prints nothing. It never runs git (PD-2) and its
// caller always exits 0, so Claude Code blocks only on the printed deny; a panic is a deny too,
// because the guard fails closed (D12). The deny is printed before the log line is written, so a
// failure of the log cannot lose it.
func LeaseHook(home string, args []string, in io.Reader, out io.Writer) {
	start := time.Now()
	h := leaseHook{home: home}
	d := h.decide(args, in)
	if !d.Allow {
		LeaseDeny(out, d.Reason)
	}
	defer func() { _ = recover() }()
	h.logLine(d, time.Since(start))
}

func LeaseDeny(out io.Writer, reason string) {
	var o hookDenial
	o.HookSpecificOutput.HookEventName = "PreToolUse"
	o.HookSpecificOutput.PermissionDecision = "deny"
	o.HookSpecificOutput.PermissionDecisionReason = reason
	_ = json.NewEncoder(out).Encode(o)
}

type leaseHook struct {
	home, name string
	input      leaseInput
	note       string
}

func (h *leaseHook) decide(args []string, in io.Reader) (d lease.Decision) {
	defer func() {
		if r := recover(); r != nil {
			d = lease.Decision{Reason: fmt.Sprintf("wk: the lease hook failed (%v); report it, and edit after `wk hooks uninstall` only if the owner agrees", r)}
		}
	}()
	primary, err := hookPrimary(args, h.home)
	if err != nil {
		return lease.Decision{Reason: "wk: " + err.Error()}
	}
	h.name = filepath.Base(primary)
	recordCheckout(h.home, h.name, primary)
	if err := json.NewDecoder(in).Decode(&h.input); err != nil {
		return lease.Decision{Reason: fmt.Sprintf("wk: cannot read the hook input: %v", err)}
	}
	if h.input.ToolName == "Bash" && h.skipsBash() {
		return lease.Decision{Allow: true}
	}
	return h.judge(primary)
}

func hookPrimary(args []string, home string) (string, error) {
	if len(args) != 2 || args[0] != "--repo" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("the lease hook needs --repo <absolute main checkout>; got %q; run `wk hooks install` again", strings.Join(args, " "))
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("WK_HOME %q is not absolute", home)
	}
	return args[1], nil
}

func (h *leaseHook) skipsBash() bool {
	cmd := h.input.ToolInput.Command
	return runsOnlyWK(cmd) || len(lease.WriteTargets(h.input.Cwd, cmd)) == 0
}

// runsOnlyWK is true for one wk command that starts no other program. `wk run` starts one, and it
// is the only wk command with a `--` word, so a hidden spelling of `run` is found as well.
func runsOnlyWK(cmd string) bool {
	fields := strings.Fields(strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(cmd))
	return len(fields) > 0 && filepath.Base(fields[0]) == "wk" && !slices.Contains(fields, "run") && !slices.Contains(fields, "--") &&
		!strings.ContainsAny(cmd, ";&|<>\n`") && !strings.Contains(cmd, "$(")
}

func (h *leaseHook) judge(primary string) lease.Decision {
	cfgPath := filepath.Join(h.home, h.name+".toml")
	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		return lease.Decision{Reason: fmt.Sprintf("wk: cannot read %v; fix the file, then try again", err)}
	}
	if !cfg.Leases.Enabled {
		h.note = "leases.enabled is false"
		return lease.Decision{Allow: true}
	}
	f, err := loadLeases(filepath.Join(h.home, h.name))
	if err != nil {
		return lease.Decision{Reason: fmt.Sprintf("wk: cannot read the lease store: %v", err)}
	}
	if f.Primary != "" && f.Primary != primary {
		return lease.Decision{Reason: fmt.Sprintf("wk: %s belongs to %s, not %s; two repositories share the name %s", leasesPath(filepath.Join(h.home, h.name)), f.Primary, primary, h.name)}
	}
	return h.judgeFolded(f, cfg.Leases, primary)
}

func (h *leaseHook) judgeFolded(f leaseFile, l config.Leases, primary string) lease.Decision {
	insensitive := caseInsensitive(primary)
	fold := func(p string) string { return p }
	if insensitive {
		fold = strings.ToLower
	}
	store := foldStore(f.Store, fold)
	rules := lease.Rules{SingleWriter: foldAll(l.SingleWriter, fold), BashGuard: l.BashGuard}
	for _, spell := range spellings(h.input.ToolName) {
		req, err := h.request(spell)
		if err != nil {
			return lease.Decision{Reason: "wk: " + err.Error()}
		}
		roots := foldAll(h.roots(f, primary, req), fold)
		req = folded(req, fold)
		if d := checkTargets(roots, req, insensitive); !d.Allow {
			return d
		}
		if d := lease.Judge(&store, rules, roots, req); !d.Allow {
			return d
		}
	}
	return lease.Decision{Allow: true}
}

func spellings(tool string) []func(string) (string, bool) {
	if tool == "Bash" {
		return []func(string) (string, bool){kernelPath, entryPath}
	}
	return []func(string) (string, bool){kernelPath, entryPath, cleanedPath}
}

func entryPath(p string) (string, bool) {
	i := strings.LastIndex(p, "/")
	if i < 0 || p[i+1:] == "" || p[i+1:] == "." || p[i+1:] == ".." {
		return kernelPath(p)
	}
	dir, ok := kernelPath(cmp.Or(p[:i], "/"))
	return filepath.Join(dir, p[i+1:]), ok
}

func cleanedPath(p string) (string, bool) { return kernelPath(filepath.Clean(p)) }

func folded(req lease.Request, fold func(string) string) lease.Request {
	canon := req.Canon
	req.Path, req.Cwd = fold(req.Path), fold(req.Cwd)
	req.Canon = func(p string) string { return fold(canon(p)) }
	return req
}

func caseInsensitive(primary string) bool {
	a, errA := os.Lstat(filepath.Join(primary, ".git"))
	b, errB := os.Lstat(filepath.Join(primary, ".GIT"))
	return errA != nil || errB == nil && os.SameFile(a, b)
}

func foldAll(paths []string, fold func(string) string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = fold(p)
	}
	return out
}

func foldStore(s lease.Store, fold func(string) string) lease.Store {
	out := lease.Store{Workspaces: map[string]lease.Workspace{}}
	for root, ws := range s.Workspaces {
		ws.Leases = foldAll(ws.Leases, fold)
		out.Workspaces[fold(root)] = ws
	}
	return out
}

func (h *leaseHook) request(spell func(string) (string, bool)) (lease.Request, error) {
	ti := h.input.ToolInput
	mark := func(spell func(string) (string, bool), p string) string {
		k, ok := spell(p)
		if !ok {
			return "<a symlink loop or an unreadable link in " + p + ">"
		}
		return k
	}
	canon := func(p string) string { return mark(spell, p) }
	req := lease.Request{Tool: h.input.ToolName, Cwd: mark(kernelPath, h.input.Cwd), Command: ti.Command, Canon: canon}
	if p := cmp.Or(ti.FilePath, ti.NotebookPath); p != "" {
		if !filepath.IsAbs(p) && filepath.IsAbs(h.input.Cwd) {
			p = h.input.Cwd + "/" + p
		}
		req.Path = canon(p)
		if strings.HasPrefix(req.Path, "<") {
			return req, fmt.Errorf("cannot tell which file this writes: %s", req.Path)
		}
	}
	return req, nil
}

func targets(req lease.Request) []string {
	var out []string
	if req.Tool != "Bash" {
		if filepath.IsAbs(req.Path) {
			out = append(out, req.Path)
		}
		return out
	}
	for _, t := range lease.WriteTargets(req.Cwd, req.Command) {
		if t = req.Canon(t); filepath.IsAbs(t) {
			out = append(out, t)
		}
	}
	return out
}

func (h *leaseHook) roots(f leaseFile, primary string, req lease.Request) []string {
	roots := append(slices.Clone(f.Roots), canonical(primary))
	common := f.CommonDir
	if common == "" {
		common = filepath.Join(primary, ".git")
	}
	for _, p := range append(targets(req), req.Cwd) {
		if !filepath.IsAbs(p) {
			continue
		}
		if r, ok := worktreeOf(p, canonical(common)); ok && !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	return roots
}

func worktreeOf(p, common string) (string, bool) {
	for d := p; ; d = filepath.Dir(d) {
		gitPath := filepath.Join(d, ".git")
		if info, err := os.Lstat(gitPath); err == nil {
			return d, (info.IsDir() && canonical(gitPath) == common) || linksInto(gitPath, d, common)
		}
		if d == filepath.Dir(d) {
			return "", false
		}
	}
}

func linksInto(gitFile, dir, common string) bool {
	data, err := os.ReadFile(gitFile)
	if err != nil {
		return false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return strings.HasPrefix(canonical(target), common+string(filepath.Separator)+"worktrees"+string(filepath.Separator))
}

func checkTargets(roots []string, req lease.Request, insensitive bool) lease.Decision {
	own, _, _ := lease.Resolve(roots, "", req.Cwd)
	for _, t := range targets(req) {
		root, rel, in := lease.Resolve(roots, "", t)
		switch {
		case !in:
		case own == "":
			return lease.Decision{Reason: fmt.Sprintf("wk: %s is in the workspace %s, and this session works outside every workspace of the repository (%s); work from inside %s", t, root, req.Cwd, root)}
		case root != own:
			return lease.Decision{Reason: fmt.Sprintf("wk: %s is in the workspace %s, and this session works in %s; edit the copy in %s", t, root, own, own)}
		case insensitive && strings.IndexFunc(rel, func(r rune) bool { return r > 127 }) >= 0:
			return lease.Decision{Reason: fmt.Sprintf("wk: cannot compare the non-ASCII path %s on a volume that ignores case; rename it in ASCII", rel)}
		}
	}
	return lease.Decision{Allow: true}
}

func (h *leaseHook) logLine(d lease.Decision, took time.Duration) {
	if d.Allow && h.note == "" || h.name == "" {
		return
	}
	what := "deny: " + d.Reason
	if d.Allow {
		what = "allow: " + h.note
	}
	subject := cmp.Or(h.input.ToolInput.FilePath, h.input.ToolInput.NotebookPath)
	if subject == "" {
		subject = fmt.Sprintf("%.200q", h.input.ToolInput.Command)
	}
	log, closeLog := openHookLog(h.home, h.name)
	defer closeLog()
	_, _ = fmt.Fprintf(log, "%s lease %s %s cwd=%s (%dms) %s\n", time.Now().Format(time.RFC3339), h.input.ToolName, subject, h.input.Cwd, took.Milliseconds(), what)
}
