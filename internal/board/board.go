package board

import (
	"fmt"
	"path"
	"strings"
	"unicode"
)

func Cell(text, row string) (cell string, err error) {
	for _, line := range strings.Split(text, "\n") {
		cells, ok := tableCells(line)
		if !ok || strings.TrimSpace(cells[0]) != row {
			continue
		}
		if len(cells) < 2 {
			return "", fmt.Errorf("board row %q has %d cell, want at least 2", row, len(cells))
		}
		return strings.TrimSpace(cells[len(cells)-1]), nil
	}
	return "", fmt.Errorf("board has no table row %q", row)
}

func Column(text, row, header string) (string, error) {
	col := -1
	inTable := false
	for _, line := range strings.Split(text, "\n") {
		cells, ok := tableCells(line)
		switch {
		case !ok:
			inTable = false
		case !inTable:
			inTable, col = true, index(cells, header)
		case strings.TrimSpace(cells[0]) != row:
		case col < 0 || col >= len(cells):
			return "", fmt.Errorf("board row %q has no %q column", row, header)
		default:
			return strings.TrimSpace(cells[col]), nil
		}
	}
	return "", fmt.Errorf("board has no table row %q", row)
}

func index(cells []string, header string) int {
	for i, c := range cells {
		if strings.TrimSpace(c) == header {
			return i
		}
	}
	return -1
}

func tableCells(line string) ([]string, bool) {
	body, ok := strings.CutPrefix(strings.TrimSpace(line), "|")
	if !ok {
		return nil, false
	}
	return splitAtSeparators(trimClosingBorder(body)), true
}

func trimClosingBorder(body string) string {
	last := len(body) - 1
	if last >= 0 && isSeparator(body, last) {
		return body[:last]
	}
	return body
}

func splitAtSeparators(body string) []string {
	var cells []string
	start := 0
	for i := range len(body) {
		if isSeparator(body, i) {
			cells = append(cells, unescapePipes(body[start:i]))
			start = i + 1
		}
	}
	return append(cells, unescapePipes(body[start:]))
}

func isSeparator(s string, i int) bool {
	return s[i] == '|' && trailingBackslashes(s[:i])%2 == 0
}

func trailingBackslashes(s string) int {
	return len(s) - len(strings.TrimRight(s, `\`))
}

func unescapePipes(cell string) string {
	return strings.ReplaceAll(cell, `\|`, "|")
}

func Parse(cell string) (paths, unread []string) {
	p := parsed{seen: map[string]bool{}}
	parts := strings.Split(cell, "`")
	for i, part := range parts {
		switch {
		case i%2 == 0:
			p.text(part)
		case i == len(parts)-1:
			p.text("`" + part)
		default:
			p.token(part)
		}
	}
	return p.paths, p.unread
}

type parsed struct {
	paths, unread []string
	seen          map[string]bool
}

func (p *parsed) text(s string) {
	if hasWords(s) {
		p.unread = append(p.unread, strings.TrimSpace(s))
	}
}

func (p *parsed) token(tok string) {
	read, ok := classify(tok)
	switch {
	case tok == "":
	case !ok:
		p.unread = append(p.unread, tok)
	case !p.seen[read]:
		p.seen[read] = true
		p.paths = append(p.paths, read)
	}
}

func hasWords(s string) bool {
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func classify(tok string) (string, bool) {
	if strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "~") ||
		strings.Contains(strings.ReplaceAll(tok, "[...", "["), "..") || strings.IndexFunc(tok, unicode.IsSpace) >= 0 {
		return tok, false
	}
	if base, ok := trimDir(tok); ok {
		return dirPrefix(base)
	}
	return cleaned(tok)
}

func trimDir(tok string) (string, bool) {
	for _, suffix := range []string{"/**/*", "/**", "/"} {
		if strings.HasSuffix(tok, suffix) {
			base, _ := trimDir(strings.TrimSuffix(tok, suffix))
			return base, true
		}
	}
	return tok, false
}

func dirPrefix(base string) (string, bool) {
	p, ok := cleaned(base)
	if IsGlob(p) {
		return p + "/**/*", ok
	}
	return p + "/", ok
}

func cleaned(tok string) (string, bool) {
	p := path.Clean(tok)
	return p, p != "."
}

// IsGlob does not count a bracket: a folder such as [slug] is a route name in the web projects.
func IsGlob(s string) bool {
	return strings.ContainsAny(s, "*?")
}

func Expand(patterns, files []string) (matched, unmatched []string) {
	hit := make([]bool, len(files))
	for _, p := range patterns {
		if !mark(p, files, hit) {
			unmatched = append(unmatched, p)
		}
	}
	for i, f := range files {
		if hit[i] {
			matched = append(matched, f)
		}
	}
	return matched, unmatched
}

func mark(pattern string, files []string, hit []bool) bool {
	if strings.HasSuffix(pattern, "/") {
		pattern += "**/*"
	}
	segs := strings.Split(path.Clean(pattern), "/")
	found := false
	for i, f := range files {
		if matchSegments(segs, strings.Split(f, "/")) {
			hit[i] = true
			found = true
		}
	}
	return found
}

func matchSegments(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			return matchAnyDepth(pat[1:], name)
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(strings.ReplaceAll(pat[0], "[", `\[`), name[0]); err != nil || !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

func matchAnyDepth(rest, name []string) bool {
	for i := 0; i <= len(name); i++ {
		if matchSegments(rest, name[i:]) {
			return true
		}
	}
	return false
}
