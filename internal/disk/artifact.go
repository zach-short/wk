package disk

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
	if filepath.Base(dir) == "cache" && isFile(filepath.Join(filepath.Dir(dir), "build-manifest.json")) {
		return KindNextCache
	}
	if n.file("build-manifest.json") && n.dir("server") && (n.file("BUILD_ID") || n.file("trace")) {
		return KindNextBuild
	}
	if n.dir("00") && n.dir("ff") && n.file("README") && isGoCache(dir) {
		return KindGoCache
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
// and hold no tracked file. A folder outside every repository has no such proof, so only
// output that a file inside or beside it identifies passes there.
func gitKeeps(dir string, kind Kind) string {
	top, err := gitRead(filepath.Dir(dir), "rev-parse", "--show-toplevel")
	if err != nil {
		if kind.isCache() || kind == KindXcodeInter {
			return ""
		}
		return "it is in no git repository, so nothing proves it can be made again"
	}
	tracked, err := gitRead(top, "ls-files", "-z", "--", dir)
	switch {
	case err != nil:
		return "git could not list its files: " + err.Error()
	case tracked != "":
		return "git tracks files in it"
	}
	if kind.isCache() || kind == KindXcodeInter {
		return ""
	}
	if _, err := gitRead(top, "check-ignore", "-q", "--", dir); err != nil {
		return "git does not ignore it, so it may be someone's work"
	}
	return ""
}

// gitRead never takes git's optional index lock: the trees it reads belong to running jobs.
func gitRead(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New(strings.TrimSpace(errOut.String() + " " + err.Error()))
	}
	return strings.TrimSpace(string(out)), nil
}
