package lease

import (
	"fmt"
	"path/filepath"
	"strings"
)

type Rules struct {
	SingleWriter []string
	BashGuard    bool
}

// Request is one tool call as the hook sees it. Path is the edit tools' file path, raw as the
// hook input gives it; Command is the `Bash` command. Canon, when set, rewrites each absolute
// write target of a `Bash` command before it is placed, so a target spelled through a symlink
// (macOS `/tmp` for `/private/tmp`) is judged in the root it reaches; the caller canonicalises
// Path and Cwd itself, because Resolve reads no disk.
type Request struct {
	Tool    string
	Cwd     string
	Path    string
	Command string
	Canon   func(string) string
}

type Decision struct {
	Allow  bool
	Reason string
}

var allow = Decision{Allow: true}

func Resolve(roots []string, cwd, path string) (root, rel string, ok bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	for _, r := range roots {
		r = filepath.Clean(r)
		if len(r) > len(root) && (path == r || strings.HasPrefix(path, r+"/")) {
			root = r
		}
	}
	if root == "" {
		return "", "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", "", false
	}
	return root, filepath.ToSlash(rel), true
}

var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

func Judge(store *Store, cfg Rules, roots []string, req Request) Decision {
	switch {
	case req.Tool == "Bash":
		return judgeBash(store, cfg, roots, req)
	case editTools[req.Tool] || req.Path != "":
		return judgePath(store, cfg, roots, req.Cwd, req.Path)
	}
	return deny("wk: cannot tell which file the tool %q writes; give the path in full", req.Tool)
}

func judgeBash(store *Store, cfg Rules, roots []string, req Request) Decision {
	if !cfg.BashGuard {
		return allow
	}
	for _, t := range writes(req.Cwd, req.Command) {
		if req.Canon != nil && filepath.IsAbs(t.path) {
			t.path = req.Canon(t.path)
		}
		if d := judgeWrite(store, cfg, roots, t); !d.Allow {
			return d
		}
	}
	return allow
}

func judgeWrite(store *Store, cfg Rules, roots []string, t target) Decision {
	if reason, ok := refusal(t.path); ok {
		return deny("%s", reason)
	}
	path := t.path
	if t.repo {
		cfg.SingleWriter = nil
		if root, _, ok := Resolve(roots, "", path); ok {
			path = root
		}
	}
	d := judgePath(store, cfg, roots, "", path)
	if !d.Allow {
		d.Reason += fmt.Sprintf(" (the command writes %s)", path)
	}
	return d
}

func judgePath(store *Store, cfg Rules, roots []string, cwd, path string) Decision {
	if path == "" || !filepath.IsAbs(path) && !filepath.IsAbs(cwd) {
		return deny("wk: cannot tell which file this writes (%q); give the path in full", path)
	}
	root, rel, ok := Resolve(roots, cwd, path)
	if !ok {
		return allow
	}
	if !store.Claimed(root) {
		return deny("wk: this workspace has not claimed a row; run `wk claim <row>` or `wk claim --none` in %s", root)
	}
	if holder, row, held := store.heldElsewhere(root, rel); held {
		return deny("wk: %s is leased by row %s in %s; leave it to that workspace or wait until it releases", rel, row, holder)
	}
	if sw, hit := unleasedSingleWriter(store, root, rel, cfg.SingleWriter); hit {
		return deny("wk: %s is single-writer (leases.single_writer) and this workspace does not lease it; run `wk lease add %s` in %s", sw, sw, root)
	}
	return allow
}

func unleasedSingleWriter(store *Store, root, rel string, single []string) (string, bool) {
	for _, sw := range single {
		if !touches(sw, rel) {
			continue
		}
		need, base := rel, strings.TrimSuffix(sw, "/")
		if rel == "." || strings.HasPrefix(base, rel+"/") {
			need = base
		}
		if !store.leases(root, need) {
			return sw, true
		}
	}
	return "", false
}

func deny(format string, args ...any) Decision {
	return Decision{Reason: fmt.Sprintf(format, args...)}
}
