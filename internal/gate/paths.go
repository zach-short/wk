package gate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ansi        = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	position    = regexp.MustCompile(`^(.+?)(?::\d+(?::\d+)?(?::|\s|$)|\(\d+,\d+\))`)
	madgeNumber = regexp.MustCompile(`^\d+\)\s+`)
)

func Paths(root string, output []byte) []string {
	roots := []string{root}
	if real, err := filepath.EvalSymlinks(root); err == nil && real != root {
		roots = append(roots, real)
	}
	var paths []string
	seen := map[string]bool{}
	for _, line := range strings.Split(ansi.ReplaceAllString(string(output), ""), "\n") {
		for _, c := range candidates(strings.TrimRight(line, "\r")) {
			p, ok := underRoot(roots, c)
			if ok && !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return paths
}

// candidates reads the names one line may hold. An indented line is never a
// name of its own: tsc, golangci-lint and eslint indent quoted source and
// per-problem lines. go vet puts "vet: " before a type error's position.
func candidates(line string) []string {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return nil
	}
	line = strings.TrimPrefix(line, "vet: ")
	if m := position.FindStringSubmatch(line); m != nil {
		return []string{m[1]}
	}
	if strings.Contains(line, " > ") {
		return strings.Split(madgeNumber.ReplaceAllString(line, ""), " > ")
	}
	return []string{strings.TrimSpace(line)}
}

func underRoot(roots []string, name string) (string, bool) {
	for _, r := range roots {
		rel := filepath.Clean(name)
		if filepath.IsAbs(name) {
			var err error
			if rel, err = filepath.Rel(r, name); err != nil {
				continue
			}
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if info, err := os.Stat(filepath.Join(r, rel)); err == nil && !info.IsDir() {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}
