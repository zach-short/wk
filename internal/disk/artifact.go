package disk

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Kind is a sort of build output that a tool makes again from files that stay. Each one is known
// by what is in it, never by its name alone.
type Kind string

const (
	KindNextBuild   Kind = "next-build"
	KindNextCache   Kind = "next-cache"
	KindGoCache     Kind = "go-cache"
	KindXcodeInter  Kind = "xcode-intermediates"
	KindNodeModules Kind = "node-modules"
)

// remake is how to get each kind back, printed with every proposal.
var remake = map[Kind]string{
	KindNextBuild:   "next build writes it again",
	KindNextCache:   "next build fills it again; the finished build beside it stays",
	KindGoCache:     "go build and go test fill it again",
	KindXcodeInter:  "the next xcodebuild writes it again; Build/Products stays",
	KindNodeModules: "bun install --frozen-lockfile, or a clone of a warm tree, brings it back",
}

// isCache is true for output that only saves time. A run's owner can let these go while the run is
// still active (Run.Caches); the rest waits until the run is done.
func (k Kind) isCache() bool { return k == KindNextCache || k == KindGoCache }

// names is one directory's entries, read once, so recognizing a folder costs no more calls.
type names map[string]fs.DirEntry

func (n names) file(name string) bool { e, ok := n[name]; return ok && e.Type().IsRegular() }
func (n names) dir(name string) bool  { e, ok := n[name]; return ok && e.IsDir() }

// kindOf recognizes dir, or returns "" to look inside it. Build/Products and archives are never a
// kind: a phone build that was installed from there may be the only copy.
func kindOf(dir string, n names) Kind {
	switch filepath.Base(dir) {
	case "node_modules":
		if isFile(filepath.Join(filepath.Dir(dir), "package.json")) {
			return KindNodeModules
		}
	case "Intermediates.noindex", "Index.noindex", "ModuleCache.noindex":
		if derivedDataOf(dir) != "" {
			return KindXcodeInter
		}
	}
	switch {
	case filepath.Base(dir) == "cache" && isNextDist(filepath.Dir(dir), nil):
		return KindNextCache
	case isNextDist(dir, n):
		return KindNextBuild
	case n.dir("00") && n.dir("ff") && n.file("README") && isGoCache(dir):
		return KindGoCache
	}
	return ""
}

// isNextDist wants the name as well as the content. People save a build they still need under
// another name, such as on-c28-next-old or releases/web-1.4.0, and that copy looks the same inside.
func isNextDist(dir string, n names) bool {
	base := filepath.Base(dir)
	if base != ".next" && (base != "dev" || filepath.Base(filepath.Dir(dir)) != ".next") {
		return false
	}
	if n == nil {
		n = readNames(dir)
	}
	return n.file("build-manifest.json") && n.dir("server") && (n.file("BUILD_ID") || n.file("trace"))
}

func readNames(dir string) names {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	n := make(names, len(entries))
	for _, e := range entries {
		n[e.Name()] = e
	}
	return n
}

// The names each tool writes at the top of its folder, from the 311 builds and caches of one night
// (2026-12-22). A folder that holds any other name stays whole: tools accept a folder that is
// already in use for something else, and a database or a patch beside the cache is work.
var (
	nextBuildNames = regexp.MustCompile(`^(types|trace|trace-build|cache|dev|diagnostics|logs|server|static|lock|package\.json|BUILD_ID|turbopack|` +
		`(build|react-loadable|prerender|routes|images|app-build|app-path-routes|fallback-build)-manifest\.json|required-server-files\.(js|json)|` +
		`export-marker\.json|export-detail\.json|next(-minimal)?-server\.js\.nft\.json)$`)
	nextCacheNames = regexp.MustCompile(`^(swc|webpack|turbopack|fetch-cache|images|eslint|\.rscinfo|\.tsbuildinfo|\.previewinfo|next-devtools-config\.json|_events_[0-9a-f_]+\.json)$`)
	goCacheNames   = regexp.MustCompile(`^([0-9a-f]{2}|README|trim\.txt|testexpire\.txt|` + regexp.QuoteMeta(goTrimMarker) + `)$`)
	nodeFileNames  = regexp.MustCompile(`^\.(package-lock\.json|modules\.yaml|yarn-integrity|yarn-state\.yml|pnpm-workspace-state(-v1)?\.json|DS_Store)$`)
	goEntryName    = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)
)

// stranger names something in dir that its tool did not write, or returns "".
func stranger(dir string, kind Kind) string {
	switch kind {
	case KindNextBuild:
		if odd := oddName(dir, nextBuildNames); odd != "" {
			return odd
		}
		for name, kind := range map[string]Kind{"cache": KindNextCache, "dev": KindNextBuild} {
			if sub := filepath.Join(dir, name); isDir(sub) {
				if odd := stranger(sub, kind); odd != "" {
					return filepath.Join(name, odd)
				}
			}
		}
	case KindNextCache:
		return oddName(dir, nextCacheNames)
	case KindNodeModules:
		for name, e := range readNames(dir) {
			if e.Type().IsRegular() && !nodeFileNames.MatchString(name) {
				return name // a package is a folder or a link, so a loose file is not from the installer
			}
		}
	case KindXcodeInter:
		if isDir(filepath.Join(dir, "ArchiveIntermediates")) {
			return "ArchiveIntermediates" // an archive keeps its built app there
		}
	case KindGoCache:
		if odd := oddName(dir, goCacheNames); odd != "" {
			return odd
		}
		for name := range readNames(dir) {
			if len(name) != 2 {
				continue
			}
			if odd := oddName(filepath.Join(dir, name), goEntryName); odd != "" {
				return filepath.Join(name, odd)
			}
		}
	}
	return ""
}

func oddName(dir string, known *regexp.Regexp) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "a folder that cannot be read"
	}
	for _, e := range entries {
		if !known.MatchString(e.Name()) {
			return e.Name()
		}
	}
	return ""
}

func isGoCache(dir string) bool {
	readme, err := os.ReadFile(filepath.Join(dir, "README"))
	return err == nil && bytes.HasPrefix(readme, []byte("This directory holds cached build artifacts from the Go build system."))
}

// derivedDataOf returns the derived data folder dir is part of, which Xcode marks with a plist at
// its top, or "".
func derivedDataOf(dir string) string {
	for range 2 {
		dir = filepath.Dir(dir)
		data, err := os.ReadFile(filepath.Join(dir, "info.plist"))
		if err == nil && bytes.Contains(data, []byte("WorkspacePath")) {
			return dir
		}
	}
	return ""
}

func isDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// gitKeeps says why git's view of dir keeps it, or "". Output inside a repository must be ignored
// and hold no tracked file. Outside every repository there is no such proof, so only the kinds
// whose whole content or place identifies them pass there.
func gitKeeps(dir string, kind Kind) string {
	top, err := gitRead(filepath.Dir(dir), "rev-parse", "--show-toplevel")
	if err != nil {
		switch {
		case inCheckout(dir):
			return "git could not read the repository around it: " + err.Error()
		case kind.isCache() || kind == KindXcodeInter:
			return ""
		}
		return "it is in no git repository, so nothing proves it can be made again"
	}
	tracked, err := gitRead(top, "ls-files", "-z", "--", ":(literal)"+dir)
	switch {
	case err != nil:
		return "git could not list its files: " + err.Error()
	case tracked != "":
		return "git tracks files in it"
	case kind == KindGoCache:
		return "" // stranger has read the name of every entry
	}
	if _, err := gitRead(top, "check-ignore", "-q", "--", dir); err != nil {
		return "git does not ignore it, so it may be someone's work"
	}
	return ""
}

// inCheckout looks for .git itself, so a repository git refuses to read is not taken for none.
func inCheckout(dir string) bool {
	for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
	}
	return false
}

// gitRead asks about the repository around dir and no other, so it drops the caller's GIT_
// variables. It takes no optional index lock and starts no fsmonitor daemon, because the trees it
// reads belong to running jobs.
func gitRead(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-C", dir}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New(strings.TrimSpace(errOut.String() + " " + err.Error()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}
