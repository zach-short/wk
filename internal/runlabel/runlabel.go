// Package runlabel gives a logged command a short name, so a table that shows only the start of
// each command shows the check that ran and not the environment text before it.
package runlabel

import "strings"

const (
	// maxDepth bounds the nested shells. Each level reads its text a fixed number of times, so
	// the bound also keeps the total work linear in the length of the command.
	maxDepth = 10

	blanks     = " \t\r"
	spaces     = blanks + "\n"
	wordEnds   = spaces + ";&|()<>"
	wordBreaks = wordEnds + "'\"\\$`"
)

// For returns the name of command for display and grouping: the command without the env, nice,
// nohup, sandbox-exec and shell -c wrappers at its front and without the leading cd of a nested
// script. It never runs, validates or changes a command. When the front of the command cannot be
// read with certainty, at any level, For returns the whole command with outer spaces removed.
// For(For(c)) is always For(c).
func For(command string) string {
	input := strings.Trim(command, spaces)
	if label, ok := unwrap(input); ok {
		return label
	}
	return input
}

func unwrap(text string) (string, bool) {
	for range maxDepth + 1 {
		rest, ok := skipWrappers(text)
		if !ok {
			return "", false
		}
		script, found, ok := nestedScript(rest)
		if !ok || !found {
			return rest, ok
		}
		if text = skipCD(script); text == "" {
			return "", false
		}
	}
	return "", false
}

// wrappers holds, for each program that only runs another command, the function that skips its
// own arguments. A function reports false for arguments it does not know.
var wrappers = map[string]func(args string) (string, bool){
	"env":          skipEnv,
	"nice":         func(args string) (string, bool) { return skipOptions(args, niceOption) },
	"nohup":        func(args string) (string, bool) { return skipOptions(args, options{}.find) },
	"sandbox-exec": func(args string) (string, bool) { return skipOptions(args, sandboxOptions.find) },
}

func skipWrappers(text string) (string, bool) {
	if !quotesClose(text) {
		return "", false
	}
	for {
		name, args, ok := nextWord(text)
		skipArgs := wrappers[program(name)]
		if !ok || skipArgs == nil {
			return text, true
		}
		if text, ok = skipArgs(args); !ok || !startsCommand(text) {
			return "", false
		}
	}
}

// program accepts a full path. A relative path such as ./env can be any program, so it stays.
func program(word string) string {
	if strings.HasPrefix(word, "/") {
		return word[strings.LastIndexByte(word, '/')+1:]
	}
	return word
}

// startsCommand is false where a wrapper has no command of its own, as in "env | sort" or
// "env 2>log": without the wrapper, the text that is left would name nothing.
func startsCommand(text string) bool {
	word, _, ok := nextWord(text)
	if !ok || strings.Trim(word, spaces) == "" || text[0] == '#' {
		return false
	}
	afterDigits := strings.TrimLeft(text, "0123456789")
	return afterDigits == "" || !strings.ContainsAny(afterDigits[:1], "<>")
}

// check says if a word is a valid argument. A nil check means that the option takes no argument.
type check func(word string) bool

type options map[string]check

func (o options) find(option string) (check, bool) {
	valid, ok := o[option]
	return valid, ok
}

var (
	envOptions     = options{"-i": nil, "-u": isName}
	sandboxOptions = options{"-f": isText, "-p": isText, "-n": isText, "-D": isAssignment}
)

func niceOption(option string) (check, bool) {
	if option == "-n" {
		return isInteger, true
	}
	number, long := strings.CutPrefix(option, "--adjustment=")
	if !long {
		number = option[1:]
	}
	return nil, isInteger(number)
}

func skipOptions(args string, find func(string) (check, bool)) (string, bool) {
	for {
		option, rest, ok := nextWord(args)
		if !ok || !strings.HasPrefix(option, "-") {
			return args, ok
		}
		valid, known := find(option)
		if !known {
			return "", false
		}
		if valid != nil {
			var value string
			if value, rest, ok = nextWord(rest); !ok || !valid(value) {
				return "", false
			}
		}
		args = rest
	}
}

func skipEnv(args string) (string, bool) {
	args, ok := skipOptions(args, envOptions.find)
	for ok {
		var word, rest string
		word, rest, ok = nextWord(args)
		// env reads no option after the first NAME=value, so this word is not one.
		if strings.HasPrefix(word, "-") {
			return "", false
		}
		if !isAssignment(word) {
			return args, ok
		}
		args = rest
	}
	return "", false
}

func isText(word string) bool { return word != "" }

func isName(word string) bool { return word != "" && !strings.Contains(word, "=") }

func isAssignment(word string) bool { return strings.IndexByte(word, '=') > 0 }

func isInteger(word string) bool {
	if word != "" && (word[0] == '-' || word[0] == '+') {
		word = word[1:]
	}
	return word != "" && strings.Trim(word, "0123456789") == ""
}

var (
	shells      = map[string]bool{"sh": true, "bash": true, "zsh": true}
	scriptFlags = map[string]bool{"-c": true, "-lc": true, "-ec": true}
)

// nestedScript returns the script of a shell -c command, without its outer quotes. It reports
// found only when nothing follows the script: an argument, a pipe or a redirect after it belongs
// to the shell, and without the shell it would seem to belong to the last command of the script.
func nestedScript(text string) (script string, found, ok bool) {
	name, args, ok := nextWord(text)
	if !ok || !shells[program(name)] {
		return "", false, true
	}
	flag, args, ok := nextWord(args)
	if !ok || !isShellOption(flag) {
		return "", false, true
	}
	script, tail, ok := nextWord(args)
	// A shell reads a word such as -x after -c as one more option, not as the script.
	if !ok || !scriptFlags[flag] || isShellOption(script) {
		return "", false, false
	}
	return script, tail == "", true
}

func isShellOption(word string) bool {
	return strings.HasPrefix(word, "-") || strings.HasPrefix(word, "+")
}

// skipCD drops one leading "cd DIR &&" or "cd DIR;". Any other form, such as "cd DIR || exit",
// stays, because more than the directory would go with it.
func skipCD(script string) string {
	text := strings.TrimRight(skip(script, spaces), spaces)
	name, args, _ := nextWord(text)
	dir, tail, ok := nextWord(args)
	if name != "cd" || !ok || dir == "" || dir[0] == '-' {
		return text
	}
	rest, ok := strings.CutPrefix(tail, "&&")
	if !ok {
		rest, ok = strings.CutPrefix(tail, ";")
	}
	rest = skip(rest, spaces)
	if !ok || rest != "" && strings.ContainsAny(rest[:1], ";&|)") {
		return text
	}
	return rest
}

// skip drops the bytes of set and the line continuations at the front of s.
func skip(s, set string) string {
	for {
		rest, continued := strings.CutPrefix(strings.TrimLeft(s, set), "\\\n")
		if !continued {
			return rest
		}
		s = rest
	}
}

// nextWord reads the first shell word of s. It returns the word without quotes and the text after
// the word and its blanks. It reports false when s does not start with a word or when the word
// needs more than this small reader to find its end.
func nextWord(s string) (word, rest string, ok bool) {
	var b strings.Builder
	rest = s
	for rest != "" && !strings.ContainsAny(rest[:1], wordEnds) {
		text, size := readPart(rest)
		if size == 0 {
			return "", s, false
		}
		b.WriteString(text)
		rest = rest[size:]
	}
	return b.String(), skip(rest, blanks), len(rest) < len(s)
}

// The read functions return the text that one piece at the front of s stands for, and the size of
// that piece in s. Size 0 means that the piece cannot be read.

func readPart(s string) (string, int) {
	switch s[0] {
	case '\'':
		if end := strings.IndexByte(s[1:], '\''); end >= 0 {
			return s[1 : end+1], end + 2
		}
		return "", 0
	case '"':
		return readDouble(s)
	case '\\':
		return readEscape(s)
	case '$', '`':
		// $'...' and $"..." have rules of their own for the text inside.
		if strings.HasPrefix(s, "$'") || strings.HasPrefix(s, `$"`) {
			return "", 0
		}
		return readExpansion(s)
	}
	return readPlain(s, wordBreaks)
}

func readPlain(s, breaks string) (string, int) {
	end := strings.IndexAny(s, breaks)
	if end < 0 {
		end = len(s)
	}
	return s[:end], end
}

func readEscape(s string) (string, int) {
	if len(s) < 2 {
		return "", 0
	}
	if s[1] == '\n' {
		return "", 2
	}
	return s[1:2], 2
}

func readDouble(s string) (string, int) {
	var b strings.Builder
	for i := 1; i < len(s); {
		if s[i] == '"' {
			return b.String(), i + 1
		}
		text, size := readDoublePart(s[i:])
		if size == 0 {
			return "", 0
		}
		b.WriteString(text)
		i += size
	}
	return "", 0
}

func readDoublePart(s string) (string, int) {
	switch s[0] {
	case '\\':
		// Inside double quotes, a backslash before any other byte stands for itself.
		if len(s) > 1 && strings.ContainsAny(s[1:2], "$`\"\\\n") {
			return readEscape(s)
		}
		return s[:1], 1
	case '$', '`':
		return readExpansion(s)
	}
	return readPlain(s, "\"\\$`")
}

// readExpansion keeps $NAME, ${...}, $(...) and `...` as written. Quotes inside an expansion start
// afresh, and ; or # can hide a closing bracket, so an expansion with one of them is not read.
func readExpansion(s string) (string, int) {
	size := 1
	switch {
	case s[0] == '`':
		size = strings.IndexByte(s[1:], '`') + 2
	case strings.HasPrefix(s, "$("):
		size = bracketEnd(s, '(', ')')
	case strings.HasPrefix(s, "${"):
		size = bracketEnd(s, '{', '}')
	}
	if size > 1 && !strings.ContainsAny(s[:size], `'"\;#`) || s[0] == '$' && size == 1 {
		return s[:size], size
	}
	return "", 0
}

func bracketEnd(s string, left, right byte) int {
	depth := 0
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case left:
			depth++
		case right:
			depth--
		}
		if depth == 0 {
			return i + 1
		}
	}
	return 0
}

// quotesClose checks all of s, also the part that For returns as written.
func quotesClose(s string) bool {
	for {
		i := strings.IndexAny(s, `'"\`)
		if i < 0 {
			return true
		}
		size := quoteSize(s[i:], i > 0 && s[i-1] == '$')
		if size == 0 {
			return false
		}
		s = s[i+size:]
	}
}

// quoteSize returns 0 when the quote or the backslash at the front of s has no end. A backslash
// has a meaning in single quotes only after a dollar, as in $'it\'s'.
func quoteSize(s string, dollar bool) int {
	if s[0] == '\\' {
		_, size := readEscape(s)
		return size
	}
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == s[0]:
			return i + 1
		case s[i] == '\\' && (s[0] == '"' || dollar):
			i++
		}
	}
	return 0
}
