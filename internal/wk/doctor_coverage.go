package wk

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/zach-short/wk/internal/gitx"
)

type CheckoutDetail struct {
	Configured      bool `json:"configured"`
	LinkedWorktrees *int `json:"linked_worktrees"`
}

var repoStateFiles = []string{
	checkoutsDir, scheduledFile, goneFile, "gc.log", "hook.log", "git-admin.lock",
	sharedTemplateState, templatesDir, "template.lock", "pool.lock", "pool-fill.lock", "pool.log",
	"leases.json", "leases.lock", "queue.jsonl", "landing.lock", "landing.log",
	"trial.lock", "trial.making", "gates.json", "create-0.lock",
}

func holdsRepoState(dir string) bool {
	return slices.ContainsFunc(repoStateFiles, func(f string) bool { return exists(filepath.Join(dir, f)) })
}

func reposWithState(home string) ([]string, error) {
	entries, err := readHome(home)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if holdsRepoState(filepath.Join(home, entry.Name())) {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func coverageRows(home string, scheduled RepoHealth) ([]RepoHealth, error) {
	state := filepath.Join(home, scheduled.Name)
	scheduledPath, _, err := readScheduled(state)
	if err != nil {
		return nil, err
	}
	paths, err := knownCheckouts(state, scheduledPath)
	if err != nil {
		return nil, err
	}
	configured := !isMachineConfig(scheduled.Name) && exists(filepath.Join(home, scheduled.Name+".toml"))
	live := liveCheckouts(paths)
	rows := make([]RepoHealth, len(paths))
	for i, path := range paths {
		r := scheduled
		r.Path, r.FolderExists, r.HooksInstalled = path, nil, nil
		r.CheckoutDetail = &CheckoutDetail{Configured: configured}
		if r.TemplateRefreshed, err = lastRefresh(state, path); err != nil {
			return nil, err
		}
		r.Scheduled = scheduled.Scheduled && (path == "" || holdsSchedule(path, scheduledPath))
		hooksErr := r.readCheckout()
		if r.Path != "" && *r.FolderExists {
			r.LinkedWorktrees = linkedWorktrees(r.Path)
		}
		r.Fix = r.coverageFix(home, hooksErr, r.sharesName(len(paths), live))
		if r.Fix == "" && (scheduled.Path == "" || holdsSchedule(path, scheduled.Path)) {
			r.Fix = scheduled.Fix
		}
		rows[i] = r
	}
	return rows, nil
}

func (r RepoHealth) coverageFix(home string, hooksErr error, sharedName bool) string {
	if r.Configured {
		if broken := r.configFix(home); broken != "" {
			return broken
		}
	}
	switch {
	case r.Path == "" && !r.Configured:
		return fmt.Sprintf("its checkout is unknown: run wk --repo <main checkout of %s> gc, which records it", r.Name)
	case r.Path == "":
		return r.fix(home, hooksErr)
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

func (r RepoHealth) forgetFix(home string) string {
	forget := "rm -f " + shellWord(checkoutRecord(filepath.Join(home, r.Name), r.Path))
	if r.Scheduled {
		forget = "wk --repo " + shellWord(r.Path) + " gc schedule uninstall && " + forget
	}
	return fmt.Sprintf("%s is gone: clone it there again, or forget it: %s", r.Path, forget)
}

func countText(n *int) string {
	if n == nil {
		return "unknown"
	}
	return strconv.Itoa(*n)
}
