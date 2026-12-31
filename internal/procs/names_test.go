package procs

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unicode"
	"unicode/utf8"
)

// lsofRules is a Go copy of safestrprt and safepup in lsof's misc.c, with what differs by version and
// by computer.
type lsofRules struct {
	utf8Locale      bool // LC_ALL names a locale that exists; otherwise lsof runs in C
	keepsBackslash  bool // 4.78 and older do not escape a backslash
	unsignedChar    bool // the byte 0xff reaches safepup as 0xff, as on Linux arm64
	printsHighBytes bool // isprint is true for a byte over 0xa0 that is no valid UTF-8
}

func (rules lsofRules) print(name string) string {
	var out strings.Builder
	for len(name) > 0 {
		size := 1
		if rules.utf8Locale {
			var r rune
			r, size = utf8.DecodeRuneInString(name)
			if size > 1 {
				if unicode.IsPrint(r) || r == '\u00a0' {
					out.WriteString(name[:size])
				} else {
					for i := range size {
						out.WriteString(rules.escape(name[i]))
					}
				}
				name = name[size:]
				continue
			}
		}
		if rules.isPrint(name[0]) {
			out.WriteByte(name[0])
		} else {
			out.WriteString(rules.escape(name[0]))
		}
		name = name[1:]
	}
	return out.String()
}

func (rules lsofRules) isPrint(b byte) bool {
	if b == '\\' {
		return rules.keepsBackslash
	}
	return b >= 0x20 && b < 0x7f || b > 0xa0 && rules.printsHighBytes
}

func (rules lsofRules) escape(b byte) string {
	switch b {
	case '\b':
		return `\b`
	case '\f':
		return `\f`
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case '\\':
		return `\\`
	}
	if b < 0x20 {
		return "^" + string(rune(b+0x40))
	}
	if b == 0xff && rules.unsignedChar {
		return "^?"
	}
	return fmt.Sprintf(`\x%02x`, b)
}

func parseName(t *testing.T, printed string) []Proc {
	t.Helper()
	list := parse("p10\nczsh\nfcwd\nn" + printed + "\n")
	if len(list) != 1 || list[0].PID != 10 || list[0].Command != "zsh" {
		t.Fatalf("parse of %q = %+v, want one entry", printed, list)
	}
	return list
}

func wantInside(t *testing.T, printed string, dirs ...string) {
	t.Helper()
	list := parseName(t, printed)
	for _, dir := range dirs {
		if len(In(list, dir)) != 1 {
			t.Errorf("lsof printed %q: In misses %q", printed, dir)
		}
	}
}

func wantOutside(t *testing.T, printed string, dirs ...string) {
	t.Helper()
	list := parseName(t, printed)
	for _, dir := range dirs {
		if len(In(list, dir)) != 0 {
			t.Errorf("lsof printed %q: In finds it in %q", printed, dir)
		}
	}
}

func TestParseDecodesEachEscape(t *testing.T) {
	for printed, path := range map[string]string{
		`/w/back\\slash`:       `/w/back\slash`,
		`/w/bell\bx`:           "/w/bell\bx",
		`/w/feed\fx`:           "/w/feed\fx",
		`/w/new\nline`:         "/w/new\nline",
		`/w/return\rx`:         "/w/return\rx",
		`/w/tab\there`:         "/w/tab\there",
		`/w/del\x7fx`:          "/w/del\x7fx",
		`/w/caf\xc3\xa9`:       "/w/café",
		`/w/CAF\xC3\xA9`:       "/w/CAFé",
		`/w/old\x0aline`:       "/w/old\nline",
		`/w/ctl^Ax`:            "/w/ctl\x01x",
		`/w/esc^[[0m`:          "/w/esc\x1b[0m",
		`/w/last^_`:            "/w/last\x1f",
		`/w/fs^\n`:             "/w/fs\x1cn",
		`/w/fs^\\\n`:           "/w/fs\x1c\\n",
		`/w/two\\\\n`:          `/w/two\\n`,
		`/w/both\\\n\t\\t\\`:   "/w/both\\\n\t\\t\\",
		`/w/plain é 漢字 🙂 – x`:  "/w/plain é 漢字 🙂 – x",
		"/w/no\u00a0break":     "/w/no\u00a0break",
		`/w/no\xc2\xa0break`:   "/w/no\u00a0break",
		`/w/caret^M`:           "/w/caret^M",
		`/w/lower^a`:           "/w/lower^a",
		`/w/\xf0\x9f\x99\x82 `: "/w/🙂 ",
	} {
		if got := parseName(t, printed)[0].Cwd; got != path {
			t.Errorf("parse of %q: Cwd %q, want %q", printed, got, path)
		}
		wantInside(t, printed, path, "/w")
		wantInside(t, printed+"/web", path, "/w")
	}
}

func TestParseKeepsBrokenEscapes(t *testing.T) {
	for _, name := range []string{
		`/w/a\`, `/w/a\x`, `/w/a\x4`, `/w/a\xg1`, `/w/a\x4g`, `/w/a\x+1`, `/w/a\q`, `/w/a\012`, `/w/a\x00`,
		`/w/a^`, `/w/a^@`, `/w/a^ `, `/w/a^1`,
	} {
		if got := parseName(t, name)[0].Cwd; got != name {
			t.Errorf("parse of %q: Cwd %q, want the same text", name, got)
		}
		wantInside(t, name, name)
		wantInside(t, name+"/web", name)
	}
	for printed, path := range map[string]string{
		`/w/a\\\`:     `/w/a\\`,
		`/w/a\t\x`:    "/w/a\t\\x",
		`/w/a\n^`:     "/w/a\n^",
		`/w/a^A\xc3\`: "/w/a\x01\xc3\\",
	} {
		if got := parseName(t, printed)[0].Cwd; got != path {
			t.Errorf("parse of %q: Cwd %q, want %q", printed, got, path)
		}
		wantInside(t, printed, path)
	}
}

func TestInMatchesEveryReading(t *testing.T) {
	for printed, paths := range map[string][]string{
		`/w/caret^M`:        {"/w/caret^M", "/w/caret\r"},
		`/w/caret^A`:        {"/w/caret^A", "/w/caret\x01"},
		`/w/caret^?`:        {"/w/caret^?", "/w/caret\xff", "/w/caret\x7f"},
		`/w/old\new`:        {`/w/old\new`, "/w/old\new"},
		`/w/old\\new`:       {`/w/old\new`, `/w/old\\new`, "/w/old\\\new"},
		`/w/old\xc3\xa9`:    {`/w/old\xc3\xa9`, "/w/oldé"},
		`/w/^\\n`:           {"/w/\x1c\\n", "/w/\x1c\n", "/w/^\\n", "/w/^\\\\n", "/w/^\\\n"},
		`/w/^M\t/x`:         {"/w/^M\t", "/w/\r\t", "/w/^M\\t", "/w/\r\\t"},
		`/w/new\\012line/x`: {"/w/new\nline", `/w/new\012line`},
	} {
		wantInside(t, printed, paths...)
	}
}

func TestInLeavesOutSiblings(t *testing.T) {
	wantOutside(t, `/w/a\\b`, "/w/a", `/w/a\`, `/w/a\bc`, "/w/a/b", "/w/ab", "/w/a\\b/c")
	wantOutside(t, `/w/a\tb`, "/w/a", "/w/a\t", `/w/a\`, "/w/a b", "/w/a\tbc", "/w/a\nb")
	wantOutside(t, `/w/a^Mb/web`, "/w/a", "/w/a^", "/w/a^M", "/w/a\r", "/w/a\nb")
	wantOutside(t, `/w/caf\xc3\xa9s`, "/w/café", "/w/caf", "/w/caf\xc3", "/w/cafe\u0301s", "/w/CAFÉS", "/w/cafes")
	wantOutside(t, "/w/x (y)/web", "/w/x", "/w/x (", "/w/x (y")
	wantOutside(t, "/w/x(y)", "/w/x")
	wantOutside(t, "/w/x (stat: Permission denied)", "/w/x (s", "/w/xy", "/v")
	wantOutside(t, "/w/worktrees/ab", "/w/worktrees/a")
}

func TestInMatchesWithAndWithoutReason(t *testing.T) {
	for _, reason := range []string{
		" (stat: Permission denied)",
		" (readlink: No such file or directory)",
		" (opendir: Permission denied)",
		" lstat: Stale file handle)",
		" lstat: Stale file handle) (stat: Stale file handle)",
		" (nas.local:/export/home)",
		" (nas.local:/export/home) (stat: Stale file handle)",
		" (path dev=8,1)",
		" (path inode=1234)",
		" (path dev=8,1, inode=1234)",
		" (deleted)",
	} {
		for printed, path := range map[string]string{
			"/w/a": "/w/a", `/w/t\there`: "/w/t\there", "/w/x (y)": "/w/x (y)", `/w/b\\`: `/w/b\`,
		} {
			if got := parseName(t, printed+reason)[0].Cwd; got != path {
				t.Errorf("parse of %q: Cwd %q, want %q", printed+reason, got, path)
			}
			wantInside(t, printed+reason, path, path+reason, "/w")
			wantOutside(t, printed+reason, path+"b", path+" ", "/w/z")
		}
	}
	if got := parseName(t, "/w/x (y)")[0].Cwd; got != "/w/x (y)" {
		t.Errorf("Cwd %q, want the parentheses of the real name", got)
	}
	wantInside(t, "/w/x (y)", "/w/x (y)", "/w/x")
	wantInside(t, "/w/x (/dev/disk3s5)", "/w/x")
	wantInside(t, "/w/x (like character special /dev/null)", "/w/x")
	wantInside(t, `/w/x (nas:/a (b)\t)`, "/w/x")
}

func TestInKeepsBytesThatAreNotUTF8(t *testing.T) {
	for _, printed := range []string{"/w/bad\xe9x", `/w/bad\xe9x`} {
		if got := parseName(t, printed)[0].Cwd; got != "/w/bad\xe9x" {
			t.Errorf("parse of %q: Cwd %q", printed, got)
		}
		wantInside(t, printed, "/w/bad\xe9x")
		wantOutside(t, printed, "/w/bad\xe8x", "/w/bad\ufffdx", "/w/badéx")
	}
	wantInside(t, `/w/half\xe6\xbc`, "/w/half\xe6\xbc")
	wantInside(t, "/w/漢\\xff\\t", "/w/漢\xff\t")
}

func TestRootFolder(t *testing.T) {
	if got := parseName(t, "/")[0].Cwd; got != "/" {
		t.Errorf("Cwd %q, want /", got)
	}
	wantInside(t, "/", "/")
	wantInside(t, "/ (stat: Permission denied)", "/")
	wantInside(t, "/w/a", "/", "/w/", "/w/a/")
	wantInside(t, `/w/a\tb`, "/")
	wantOutside(t, "/", "/w", "/w/a")
	wantOutside(t, "", "/", "/w")
	wantOutside(t, "localhost:80", "/")
}

func TestCommandIsDecodedAndPrintedOnOneLine(t *testing.T) {
	for printed, want := range map[string][2]string{
		`node\x20caf\xc3\xa9`: {"node café", "10 node café"},
		`a\\b`:                {`a\b`, `10 a\b`},
		`a\nb\tc^[d`:          {"a\nb\tc\x1bd", `10 a\nb\tc\x1bd`},
		`a\xe9\x7f`:           {"a\xe9\x7f", `10 a\xe9\x7f`},
		`a\xe2\x80\xa8b`:      {"a\u2028b", `10 a\u2028b`},
		`a\xc2\x85b`:          {"a\u0085b", `10 a\u0085b`},
		"x (stat: y)":         {"x (stat: y)", "10 x (stat: y)"},
	} {
		p := parse("p10\nc" + printed + "\nfcwd\nn/w\n")[0]
		if p.Command != want[0] || p.String() != want[1] {
			t.Errorf("command %q: %q printed as %q, want %q and %q", printed, p.Command, p.String(), want[0], want[1])
		}
	}
}

func TestInFindsHandMadeProc(t *testing.T) {
	list := []Proc{{PID: 1, Command: "zsh", Cwd: "/w/a\\b\n^M/web"}}
	if len(In(list, "/w/a\\b\n^M")) != 1 || len(In(list, "/w/a\\b")) != 0 {
		t.Fatalf("In misreads %+v, whose Cwd did not come from lsof", list)
	}
}

func randomName(random *rand.Rand) string {
	pieces := []string{
		`\`, `\`, `\`, "^", "^", "b", "f", "n", "r", "t", "x", "M", "A", "?", "[", "_", "0", "1", "2", "c", "3",
		" ", "(", ")", " (", "\x7f", "\xff", "\xe9", "\x85", "\xc3", "é", "e\u0301", "漢", "🙂", "\u00a0", "\u2028",
		"\u0085", "–", "/d", `\012`, `\x41`, " (stat: ", " lstat: ",
	}
	var name strings.Builder
	for range 1 + random.IntN(12) {
		if random.IntN(5) == 0 {
			name.WriteByte(byte(1 + random.IntN(31)))
		} else {
			name.WriteString(pieces[random.IntN(len(pieces))])
		}
	}
	return name.String()
}

func TestRoundTripAlwaysFindsThePath(t *testing.T) {
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 0))
	reasons := []string{
		"", "", " (stat: Permission denied)", " lstat: Input/output error) (stat: Input/output error)", " (deleted)",
	}
	for range 1500 {
		path := "/w/" + randomName(random)
		for bits := range 16 {
			rules := lsofRules{bits&1 != 0, bits&2 != 0, bits&4 != 0, bits&8 != 0}
			reason := reasons[random.IntN(len(reasons))]
			printed := rules.print(path) + reason
			list := parse("p10\nczsh\nfcwd\nn" + printed + "\np11\nczsh\nfcwd\nn" + rules.print(path+"/web") + reason + "\n")
			if len(list) != 2 || len(In(list, path)) != 2 || len(In(list, "/w")) != 2 {
				t.Fatalf("seed %d, %+v: %q printed as %q is missed in %+v", seed, rules, path, printed, list)
			}
			if len(In(list, path+"~")) != 0 {
				t.Fatalf("seed %d, %+v: %q printed as %q is found in its sibling", seed, rules, path, printed)
			}
			mayLookLikeReason := strings.Contains(path, " (") || strings.Contains(path, " lstat: ")
			certain := !rules.keepsBackslash && !strings.Contains(path, "^") && !strings.Contains(printed, "^?") && !mayLookLikeReason
			if certain && list[0].Cwd != path {
				t.Fatalf("seed %d, %+v: %q printed as %q has Cwd %q", seed, rules, path, printed, list[0].Cwd)
			}
		}
	}
}

func putFakeLsofFirst(t *testing.T, output string, exitCode int) {
	t.Helper()
	bin := t.TempDir()
	fake := filepath.Join(bin, "lsof")
	script := fmt.Sprintf("#!/bin/sh\n/bin/cat \"$0.out\"\nexit %d\n", exitCode)
	if err := errors.Join(os.WriteFile(fake+".out", []byte(output), 0o600), os.WriteFile(fake, []byte(script), 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func lsofIsInstalled() bool {
	if _, err := exec.LookPath("lsof"); err == nil {
		return true
	}
	_, err := os.Stat("/usr/sbin/lsof")
	return err == nil
}

func startProcessIn(t *testing.T, dir string) int {
	t.Helper()
	cmd := exec.Command("/bin/cat")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(stdin.Close(), cmd.Wait()); err != nil {
			t.Error(err)
		}
	})
	return cmd.Process.Pid
}

func TestSnapshotFindsRealProcessInEachFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pids := map[string]int{}
	printed := fmt.Sprintf("p%d\ncprocs.test\nfcwd\nn%s\n", os.Getpid(), base)
	for _, name := range []string{
		"plain", `back\slash`, `back\new`, `trail\`, "tab\there", "new\nline", "return\rx", "bell\bx", "feed\fx",
		"ctl\x01x", "esc\x1b[0m", "fs\x1cn", "del\x7fx", "caret^M", "caret^A", "caret^?", "x (y)", "x (stat: y)",
		"café", "cafe\u0301 2", "漢字", "🙂", "dash – x", "no\u00a0break", "c1\u0085x", "bad\xe9x", "bad\xffx", " ", `\x41`,
	} {
		dir := filepath.Join(base, name)
		if err := os.Mkdir(dir, 0o700); errors.Is(err, syscall.EILSEQ) {
			t.Logf("this file system refuses the name %q", name)
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		pids[dir] = startProcessIn(t, dir)
		printed += fmt.Sprintf("p%d\nccat\nfcwd\nn%s\n", pids[dir], lsofRules{utf8Locale: true}.print(dir))
	}
	if !lsofIsInstalled() {
		t.Log("lsof is not installed, so a fake one prints the names")
		putFakeLsofFirst(t, printed, 0)
	}
	list, err := Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for dir, pid := range pids {
		if !slices.ContainsFunc(In(list, dir), func(p Proc) bool { return p.PID == pid }) {
			t.Errorf("In misses process %d, which runs in %q", pid, dir)
		}
		if slices.ContainsFunc(In(list, dir+"2"), func(p Proc) bool { return p.PID == pid }) {
			t.Errorf("In finds process %d, which runs in %q, in its sibling", pid, dir)
		}
	}
}

func TestSnapshotWhereTheLocaleDoesNotExist(t *testing.T) {
	path := "/w/é漢🙂\u00a0\\n\n"
	own := fmt.Sprintf("p%d\ncprocs.test\nfcwd\nn/w/own\n", os.Getpid())
	putFakeLsofFirst(t, own+"p1\ncsh\nfcwd\nn"+lsofRules{}.print(path)+"\n", 1)
	list, err := Snapshot()
	if err != nil {
		t.Fatalf("exit code 1 is normal: %v", err)
	}
	if inside := In(list, path); len(inside) != 1 || inside[0].Cwd != path {
		t.Fatalf("In = %+v, want the process in %q", inside, path)
	}
}

func TestSnapshotWithoutThisProcessIsRefused(t *testing.T) {
	putFakeLsofFirst(t, fmt.Sprintf("p%d0\ncsh\nfcwd\nn/w/a\\tb\n", os.Getpid()), 0)
	if list, err := Snapshot(); err == nil {
		t.Fatalf("Snapshot = %+v, want an error", list)
	}
}

func outputOfBusyComputer(rules lsofRules, name string) string {
	var out strings.Builder
	for pid := 1; pid <= 2000; pid++ {
		fmt.Fprintf(&out, "p%d\ncproc%d\n", pid, pid%40)
		for file := range 50 {
			path := fmt.Sprintf("/Users/me/dev/%s%d/.claude/worktrees/task-%d/internal/file%d.go", name, pid%60, pid%300, file)
			fmt.Fprintf(&out, "f%d\nn%s\n", file, rules.print(path))
		}
	}
	return out.String()
}

func BenchmarkBusyComputer(b *testing.B) {
	for name, out := range map[string]string{
		"plain":     outputOfBusyComputer(lsofRules{utf8Locale: true}, "project"),
		"backslash": outputOfBusyComputer(lsofRules{utf8Locale: true}, `pro\ject`),
		"bytes":     outputOfBusyComputer(lsofRules{}, "プロジェクト"),
		"parens":    outputOfBusyComputer(lsofRules{utf8Locale: true}, "project (y)"),
	} {
		b.Run("parse/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if len(parse(out)) != 100000 {
					b.Fatal("parse lost entries")
				}
			}
		})
		list := parse(out)
		b.Run("In/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				In(list, "/Users/me/dev/none")
			}
		})
	}
}
