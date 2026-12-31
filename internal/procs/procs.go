package procs

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Proc struct {
	PID     int
	Command string
	Cwd     string

	// printed is the name as lsof wrote it, kept only when it can stand for a path other than Cwd.
	printed string
}

func (p Proc) String() string { return fmt.Sprintf("%d %s", p.PID, onOneLine(p.Command)) }

func onOneLine(text string) string {
	var line strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		if r == utf8.RuneError && size == 1 || unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) {
			quoted := strconv.Quote(text[:size])
			line.WriteString(quoted[1 : len(quoted)-1])
		} else {
			line.WriteString(text[:size])
		}
		text = text[size:]
	}
	return line.String()
}

// Snapshot lists every process's working directory with one `lsof -d cwd` call, which is slow,
// so a caller takes one and asks it many questions.
//
// lib.sh ignores an lsof failure. wk cannot: a snapshot that silently came back empty would
// make every live session look idle to `wk gc`. So the snapshot must contain this process
// itself, whose cwd always exists, or it is refused. lsof exits 1 when it could not read some
// other user's process, which is normal, so the exit code alone is not the test.
func Snapshot() ([]Proc, error) { return snapshot("-d", "cwd") }

// Open lists every file, folder and program text the user's processes have open, one Proc for each
// with the path in Cwd. It is refused on the same terms as Snapshot.
//
// It leaves out git's fsmonitor daemons. With core.fsmonitor set, git leaves one in every tree it
// ever read a status in, and it stays for days; it watches the tree and uses no file in it.
func Open() ([]Proc, error) {
	list, err := snapshot("-n", "-P")
	if err != nil {
		return nil, err
	}
	out, err := exec.Command("/bin/ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	watchers := fsmonitors(string(out))
	return slices.DeleteFunc(list, func(p Proc) bool { return watchers[p.PID] }), nil
}

func fsmonitors(ps string) map[int]bool {
	pids := map[int]bool{}
	for _, line := range strings.Split(ps, "\n") {
		pid, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		// The daemon is git, with any -c options before the verb, or the sh that Claude Code wraps
		// around it. Both end in the same two words.
		first, _, _ := strings.Cut(command, " ")
		if base := filepath.Base(first); base != "git" && base != "sh" {
			continue
		}
		if !strings.HasSuffix(strings.TrimSpace(command), " fsmonitor--daemon run") {
			continue
		}
		if n, err := strconv.Atoi(pid); err == nil {
			pids[n] = true
		}
	}
	return pids
}

func snapshot(args ...string) ([]Proc, error) {
	bin, err := exec.LookPath("lsof")
	if err != nil {
		bin = "/usr/sbin/lsof"
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, append(args, "-w", "-Fpcn")...)
	// In this locale lsof prints a name such as café as it is. Where the locale does not exist, lsof
	// prints the bytes as \xNN, which parse decodes.
	cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	list := parse(stdout.String())
	self := os.Getpid()
	for _, p := range list {
		if p.PID == self {
			return list, nil
		}
	}
	return nil, errors.Join(fmt.Errorf("lsof listed %d processes and not this one (pid %d), so its snapshot cannot be trusted: %s",
		len(list), self, strings.TrimSpace(stderr.String())), runErr)
}

func parse(out string) []Proc {
	var list []Proc
	var pid int
	var command string
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		value := line[1:]
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
			command = ""
		case 'c':
			command = unescape(value)
		case 'n':
			list = append(list, procWithName(pid, command, value))
		}
	}
	return list
}

func procWithName(pid int, command, printed string) Proc {
	p := Proc{PID: pid, Command: command, Cwd: unescape(withoutReasons(printed))}
	if mayHoldEscape(printed) || strings.HasSuffix(printed, ")") {
		p.printed = printed
	}
	return p
}

// In lists the processes in dir or below it. lsof can print two different paths as the same text, and
// a process missed here can cost its worktree, so a process counts when any reading of its name is
// inside dir.
func In(list []Proc, dir string) []Proc {
	dir = strings.TrimRight(dir, "/")
	var inside []Proc
	for _, p := range list {
		if isInside(p.Cwd, dir) || p.printed != "" && mayBeInside(p.printed, dir) {
			inside = append(inside, p)
		}
	}
	return inside
}

func isInside(path, dir string) bool {
	rest, found := strings.CutPrefix(path, dir)
	return found && path != "" && (rest == "" || rest[0] == '/')
}

// mayBeInside reads printed in every possible way at once: ends holds each place in printed where the
// text read so far can stand for the start of dir.
func mayBeInside(printed, dir string) bool {
	plain := min(firstEscape(printed), len(dir))
	if printed[:plain] != dir[:plain] {
		return false
	}
	var buffer, spare [8]int
	ends, next := append(buffer[:0], plain), spare[:0]
	for i := plain; i < len(dir) && len(ends) > 0; i++ {
		ends, next = appendEndsAfterByte(next[:0], printed, ends, dir[i]), ends
	}
	return slices.ContainsFunc(ends, func(end int) bool {
		rest := printed[end:]
		return rest == "" || rest[0] == '/' || mayBeReason(rest)
	})
}

func appendEndsAfterByte(next []int, printed string, ends []int, b byte) []int {
	for _, end := range ends {
		rest := printed[end:]
		if rest != "" && rest[0] == b {
			next = append(next, end+1)
		}
		if width := escapeWidth(rest, b); width > 0 {
			next = append(next, end+width)
		}
	}
	slices.Sort(next)
	return slices.Compact(next)
}

// lsof adds a reason after a name: " (stat: Permission denied)", " (server:/export)" for NFS, or
// " lstat: Permission denied)", which it writes without the first parenthesis. The text of an NFS
// source is free, so anything in parentheses at the end can be a reason.
func mayBeReason(rest string) bool {
	return strings.HasSuffix(rest, ")") && (strings.HasPrefix(rest, " (") || strings.HasPrefix(rest, " lstat: "))
}

var knownReasons = regexp.MustCompile(`(?: \((?:stat|readlink|opendir): [^()]*\)` +
	`| lstat: [^()]*\)` +
	`| \(path (?:dev|inode)=[^()]*\)` +
	`| \([^()\s]+:/[^()]*\)` +
	`| \(deleted\))+$`)

func withoutReasons(printed string) string {
	if !strings.HasSuffix(printed, ")") {
		return printed
	}
	return knownReasons.ReplaceAllLiteralString(printed, "")
}

func mayHoldEscape(printed string) bool { return firstEscape(printed) < len(printed) }

func firstEscape(printed string) int {
	first := len(printed)
	if i := strings.IndexByte(printed, '\\'); i >= 0 {
		first = i
	}
	if i := strings.IndexByte(printed[:first], '^'); i >= 0 {
		first = i
	}
	return first
}

func unescape(printed string) string {
	if !mayHoldEscape(printed) {
		return printed
	}
	decoded := make([]byte, 0, len(printed))
	for i := 0; i < len(printed); {
		if printed[i] != '\\' && printed[i] != '^' {
			decoded = append(decoded, printed[i])
			i++
			continue
		}
		b, width := mostProbableByte(printed[i:])
		decoded = append(decoded, b)
		i += width
	}
	return string(decoded)
}

func mostProbableByte(text string) (b byte, width int) {
	if b, width := backslashEscape(text); width > 0 {
		return b, width
	}
	// lsof writes \r and never ^M, so a printed ^M is a real caret and an M.
	if b, width := caretEscape(text); width > 0 && !strings.ContainsRune("\b\f\n\r\t", rune(b)) {
		return b, width
	}
	return text[0], 1
}

func backslashEscape(text string) (b byte, width int) {
	if len(text) < 2 || text[0] != '\\' {
		return 0, 0
	}
	switch text[1] {
	case '\\':
		return '\\', 2
	case 'b':
		return '\b', 2
	case 'f':
		return '\f', 2
	case 'n':
		return '\n', 2
	case 'r':
		return '\r', 2
	case 't':
		return '\t', 2
	case 'x':
		if len(text) < 4 {
			return 0, 0
		}
		if n, err := strconv.ParseUint(text[2:4], 16, 8); err == nil && n != 0 {
			return byte(n), 4
		}
	}
	return 0, 0
}

func caretEscape(text string) (b byte, width int) {
	if len(text) < 2 || text[0] != '^' || text[1] <= '@' || text[1] > '_' {
		return 0, 0
	}
	return text[1] - '@', 2
}

// escapeWidth is the length of the escape at the start of text that can stand for b, or 0.
func escapeWidth(text string, b byte) int {
	if decoded, width := backslashEscape(text); width > 0 && decoded == b {
		return width
	}
	if decoded, width := caretEscape(text); width > 0 && decoded == b {
		return width
	}
	// Where char is unsigned, as on Linux arm64, lsof prints the byte 0xff as ^?.
	if (b == 0xff || b == 0x7f) && strings.HasPrefix(text, "^?") {
		return 2
	}
	// Linux writes a line break in /proc/PID/maps as \012, and lsof then escapes that backslash.
	if b == '\n' {
		for _, printed := range []string{`\\012`, `\012`} {
			if strings.HasPrefix(text, printed) {
				return len(printed)
			}
		}
	}
	return 0
}
