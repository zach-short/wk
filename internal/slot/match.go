package slot

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

type Missed struct{ Command, Reason string }

func Rewrite(command, wkExe string, sf SlotsFile) (out string, changed bool, missed []Missed, parseErr error) {
	spellings := matchSpellings(sf)
	if len(spellings) == 0 {
		return command, false, nil, nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return command, false, matchUnparsed(command, spellings, err), err
	}
	w := matchWalk{src: command, exe: wkExe, spellings: spellings, functions: matchFunctionNames(file)}
	w.wrapped = w.holdsWKRun(file)
	w.stmts(file.Stmts)
	if len(w.inserts) == 0 {
		return command, false, w.missed, nil
	}
	return matchApply(command, w.inserts), true, w.missed, nil
}

type matchSpelling struct {
	words []string
	entry MatchEntry
}

func matchSpellings(sf SlotsFile) []matchSpelling {
	list := make([]matchSpelling, 0, len(sf.Match))
	for _, e := range sf.Match {
		if words := strings.Fields(e.Spelling); len(words) > 0 {
			list = append(list, matchSpelling{words: words, entry: e})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return len(list[i].words) > len(list[j].words) })
	return list
}

type matchInsert struct {
	at   uint
	text string
}

type matchWalk struct {
	src       string
	exe       string
	spellings []matchSpelling
	wrapped   bool
	// backquotes counts the backtick substitutions around the walk. Inside one the shell reads a
	// backslash, a backtick and a dollar sign once more before it parses the command.
	backquotes     int
	stderrCaptured string
	// functions holds the names that the line declares as shell functions. wk run can start only a
	// program, so a call of one of these names stays as it is.
	functions map[string]bool
	// placeInPipeline is true beside a pipeline side that got a place. A second wk run there could
	// wait for the place that the first one holds while the first one waits for the pipe.
	placeInPipeline bool
	// wkHomeMoved is true after a statement that changed HOME or WK_HOME for the rest of the line.
	wkHomeMoved bool
	inserts     []matchInsert
	missed      []Missed
}

func (w *matchWalk) stmts(list []*syntax.Stmt) {
	for _, s := range list {
		w.stmt(s)
	}
}

// stmt visits one statement position. The cases are the positions GATE 2 answered "every
// statement" for. `coproc` is left out because the wrapper's wait would change what it starts.
// `time` was left out for the same reason until 2026-10-26, when it held 14 of ezhomesteading's
// missed.log lines from 2026-10-17 to 2026-10-25, each a gate an agent timed. Under
// `time <wk> run` the real time also counts the wait for a place, which wk run reports on
// stderr; a gate that runs unslotted for an honest time is the overload the slot exists to stop.
// Claude Code strips `time` before it matches a permission rule, so the gate's twin still applies.
func (w *matchWalk) stmt(s *syntax.Stmt) {
	for _, r := range s.Redirs {
		w.words(r)
		switch {
		case r.Hdoc != nil:
			w.shellReads(s, r.Hdoc)
		case r.Op == syntax.WordHdoc:
			w.shellReads(s, r.Word)
		}
	}
	switch c := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		w.call(c)
	case *syntax.BinaryCmd:
		w.binary(c)
	case *syntax.Subshell:
		w.stmts(c.Stmts)
	case *syntax.Block:
		w.stmts(c.Stmts)
	case *syntax.IfClause:
		w.ifClause(c)
	case *syntax.WhileClause:
		w.stmts(c.Cond)
		w.stmts(c.Do)
	case *syntax.ForClause:
		w.words(c.Loop)
		w.stmts(c.Do)
	case *syntax.CaseClause:
		w.caseClause(c)
	default:
		w.compound(c)
	}
}

func (w *matchWalk) compound(c syntax.Command) {
	switch c := c.(type) {
	case *syntax.FuncDecl:
		w.missAll(c.Body, "inside a function body")
	case *syntax.TimeClause:
		if c.Stmt != nil {
			w.stmt(c.Stmt)
		}
	case *syntax.CoprocClause:
		w.missAll(c, "inside coproc")
	case *syntax.DeclClause:
		w.words(c)
		w.wkHomeMoved = w.wkHomeMoved || matchMovesWKHome(c.Args)
	default:
		w.words(c)
	}
}

func (w *matchWalk) binary(c *syntax.BinaryCmd) {
	if c.Op != syntax.Pipe && c.Op != syntax.PipeAll {
		w.stmt(c.X)
		w.stmt(c.Y)
		return
	}
	outer, inserts, missed := w.placeInPipeline, len(w.inserts), len(w.missed)
	w.stmt(c.X)
	if len(w.inserts) == inserts && len(w.missed) == missed {
		w.shellReads(c.Y, c.X)
	}
	w.placeInPipeline = outer || len(w.inserts) > inserts
	w.stmt(c.Y)
	w.placeInPipeline = outer
}

func (w *matchWalk) ifClause(c *syntax.IfClause) {
	for ; c != nil; c = c.Else {
		w.stmts(c.Cond)
		w.stmts(c.Then)
	}
}

func (w *matchWalk) caseClause(c *syntax.CaseClause) {
	w.words(c.Word)
	for _, item := range c.Items {
		for _, p := range item.Patterns {
			w.words(p)
		}
		w.stmts(item.Stmts)
	}
}

func (w *matchWalk) call(c *syntax.CallExpr) {
	w.words(c)
	if len(c.Args) == 0 {
		w.wkHomeMoved = w.wkHomeMoved || matchMovesWKHome(c.Assigns)
		return
	}
	if w.isWKRun(c) {
		return
	}
	g, reason := w.gate(c)
	switch {
	case (reason != "" || g.word != nil) && w.stderrCaptured != "":
		w.miss(c, w.stderrCaptured)
	case reason != "":
		w.miss(c, reason)
	case g.word == nil:
	case w.functions[c.Args[0].Lit()]:
		w.miss(c, "a shell function of this line has the name "+c.Args[0].Lit())
	case w.wkHomeMoved || matchMovesWKHome(c.Assigns):
		w.miss(c, "after an assignment that moves wk's home")
	case w.wrapped:
		w.miss(c, "the line already holds wk run")
	case w.placeInPipeline:
		w.miss(c, "another gate of this pipeline has the place")
	default:
		w.insert(c, g)
	}
}

func (w *matchWalk) words(n syntax.Node) {
	syntax.Walk(n, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CmdSubst:
			w.subst(n)
			return false
		case *syntax.ProcSubst:
			w.missAll(n, "inside a process substitution")
			return false
		}
		return true
	})
}

func (w *matchWalk) subst(c *syntax.CmdSubst) {
	if c.Backquotes {
		w.backquotes++
		defer func() { w.backquotes-- }()
	}
	outer := w.stderrCaptured
	defer func() { w.stderrCaptured = outer }()
	if outer == "" && matchCapturesStderr(c) {
		w.stderrCaptured = "inside $( ) that captures stderr"
		if c.Backquotes {
			w.stderrCaptured = "inside backticks that capture stderr"
		}
	}
	w.stmts(c.Stmts)
}

// matchCapturesStderr is true when a command inside c may write its stderr where c's stdout
// goes. It errs toward true, because a wrong true costs one unslotted gate and a wrong false
// changes the captured text (row 22 audits B2 and A): |&, &> and &>> anywhere, even to a file;
// any dup of fd 2 (>& or <&) to anything but a plain `-`, so 2>&3 after 3>&1 and 2>&1- count;
// any fd-2 redirect whose target is not plain literal text, such as 2>&"1" or 2> >(cat), or is
// under /dev/stdout or /dev/fd once the path is cleaned; >&word with no fd number whose word is
// not an fd, which bash reads as &>word; and an exec that dups any fd, which lasts for the
// commands after it. 2>/dev/null, 2>&-, >&1 and >&2 stay out of the capture.
func matchCapturesStderr(c *syntax.CmdSubst) bool {
	found := false
	syntax.Walk(c, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Stmt:
			found = found || matchExecDups(n)
		case *syntax.Redirect:
			found = found || matchStderrToStdout(n)
		case *syntax.BinaryCmd:
			found = found || n.Op == syntax.PipeAll
		}
		return !found
	})
	return found
}

func matchStderrToStdout(r *syntax.Redirect) bool {
	if r.Op == syntax.RdrAll || r.Op == syntax.AppAll {
		return true
	}
	if r.N == nil && r.Op == syntax.DplOut && r.Word != nil {
		// Bash reads >&word with no fd number as &>word unless word is digits or `-` (row 22
		// audit 3): >&/dev/stdout sends stderr into the capture as &>/dev/stdout does.
		target, plain := matchLiteral(r.Word)
		return !plain || !matchFDWord(target)
	}
	if r.N == nil || !matchFDIs(r.N.Value, 2) || r.Word == nil {
		return false
	}
	target, plain := matchLiteral(r.Word)
	switch {
	case !plain:
		return true
	case r.Op == syntax.DplOut || r.Op == syntax.DplIn:
		return target != "-"
	}
	target = path.Clean(target)
	return target == "/dev/stdout" || strings.HasPrefix(target, "/dev/fd/")
}

func matchFDIs(digits string, fd int) bool {
	n, err := strconv.Atoi(digits)
	return err == nil && n == fd && strings.Trim(digits, "0123456789") == ""
}

func matchFDWord(word string) bool {
	if word == "-" {
		return true
	}
	digits := strings.TrimSuffix(word, "-")
	if digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func matchExecDups(s *syntax.Stmt) bool {
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 || call.Args[0].Lit() != "exec" {
		return false
	}
	for _, r := range s.Redirs {
		if r.Op == syntax.DplOut || r.Op == syntax.DplIn {
			return true
		}
	}
	return false
}

func (w *matchWalk) missAll(n syntax.Node, reason string) {
	if w.stderrCaptured != "" {
		reason = w.stderrCaptured
	}
	syntax.Walk(n, func(n syntax.Node) bool {
		if c, ok := n.(*syntax.CallExpr); ok && !w.isWKRun(c) {
			if _, _, found := w.lookup(c.Args); found {
				w.miss(c, reason)
			} else {
				w.unmatched(c, reason)
			}
		}
		return true
	})
}

func (w *matchWalk) unmatched(c *syntax.CallExpr, outer string) {
	reason, ok := w.unmatchedReason(c)
	if !ok {
		return
	}
	if outer != "" {
		reason = outer
	}
	w.miss(c, reason)
}

func (w *matchWalk) unmatchedReason(c *syntax.CallExpr) (string, bool) {
	if reason, ok := w.nestedShellReason(c); ok {
		return reason, true
	}
	return w.wrapperReason(c)
}

func (w *matchWalk) nestedShellReason(c *syntax.CallExpr) (string, bool) {
	reason, ok := matchNestedShell(c.Args)
	return reason, ok && matchMentions(w.text(c.Args[1].Pos(), c.End()), w.spellings)
}

var matchWrappers = map[string]bool{
	"exec": true, "nohup": true, "nice": true, "env": true, "command": true, "xargs": true,
	"timeout": true, "gtimeout": true, "time": true, "gtime": true,
}

func (w *matchWalk) wrapperReason(c *syntax.CallExpr) (string, bool) {
	if len(c.Args) < 2 {
		return "", false
	}
	name, _ := matchUnquoted(c.Args[0])
	name = path.Base(name)
	if !matchWrappers[name] {
		return "", false
	}
	for i := 1; i < len(c.Args); i++ {
		if w.runsGateAt(c, i) {
			return matchWrapperMiss(name, c.Args[:i]), true
		}
	}
	return "", false
}

func (w *matchWalk) runsGateAt(c *syntax.CallExpr, i int) bool {
	args := c.Args[i:]
	if _, _, found := w.lookup(args); found {
		return true
	}
	if _, nested := matchNestedShell(args); !nested {
		return false
	}
	if text, plain := matchNestedText(args); plain {
		if file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(text), ""); err == nil {
			return w.nestedRunsGate(text, file)
		}
	}
	return matchMentions(w.text(args[1].Pos(), c.End()), w.spellings)
}

func (w *matchWalk) nestedRunsGate(text string, file *syntax.File) bool {
	inner := matchWalk{src: text, exe: w.exe, spellings: w.spellings}
	inner.stmts(file.Stmts)
	runs := len(inner.inserts) > 0 || len(inner.missed) > 0
	syntax.Walk(file, func(n syntax.Node) bool {
		c, ok := n.(*syntax.CallExpr)
		if runs || !ok || !inner.isWKRun(c) {
			return !runs
		}
		for j := 2; j < len(c.Args) && !runs; j++ {
			runs = inner.runsGateAt(c, j)
		}
		return !runs
	})
	return runs
}

func matchNestedText(args []*syntax.Word) (string, bool) {
	if path.Base(args[0].Lit()) == "eval" {
		words := make([]string, 0, len(args)-1)
		for _, a := range args[1:] {
			text, plain := matchPlainText(a)
			if !plain {
				return "", false
			}
			words = append(words, text)
		}
		return strings.Join(words, " "), true
	}
	name, at, reason := matchShellString(args)
	if name == "" || reason != "" {
		return "", false
	}
	return matchPlainText(args[at])
}

func matchWrapperMiss(name string, before []*syntax.Word) string {
	words := make([]*syntax.Word, 0, len(before))
	for _, word := range before {
		if _, isAssign := matchAssignName(word); !isAssign {
			words = append(words, word)
		}
	}
	for _, word := range words {
		v, _ := matchUnquoted(word)
		if base := path.Base(v); base == "timeout" || base == "gtimeout" {
			return matchTimeoutReason
		}
	}
	for _, word := range words {
		v, unquoted := matchUnquoted(word)
		if _, literal := matchLiteral(word); unquoted && !literal && matchWrappers[path.Base(v)] {
			return "quoted spelling"
		}
	}
	for _, word := range words {
		lit := word.Lit()
		if _, relative := matchWrapperName(lit); relative && matchWrappers[path.Base(lit)] {
			if strings.HasPrefix(lit, "~") {
				return matchHomeWrapperReason
			}
			return matchRelativeWrapperReason
		}
	}
	return "after the wrapper " + name
}

var matchShells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true}

func matchNestedShell(args []*syntax.Word) (string, bool) {
	if len(args) < 2 {
		return "", false
	}
	name := path.Base(args[0].Lit())
	if name == "eval" {
		return "inside eval", true
	}
	if !matchShells[name] {
		return "", false
	}
	for _, a := range args[1:] {
		if flag := a.Lit(); len(flag) > 1 && flag[0] == '-' && flag[1] != '-' && strings.ContainsRune(flag, 'c') {
			return "inside " + name + " -c", true
		}
	}
	return "", false
}

func (w *matchWalk) isWKRun(c *syntax.CallExpr) bool {
	return len(c.Args) >= 2 && w.isWKWord(c.Args[0]) && c.Args[1].Lit() == "run"
}

func (w *matchWalk) isWKWord(word *syntax.Word) bool {
	v, ok := matchUnquoted(word)
	return ok && (v == w.exe || path.Base(v) == "wk")
}

func (w *matchWalk) holdsWKRun(file *syntax.File) bool {
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CallExpr:
			found = found || w.callHoldsWKRun(n)
			if !found && matchTextFilter(n) {
				return false
			}
		case *syntax.Word:
			found = found || matchWKRun.MatchString(w.text(n.Pos(), n.End()))
		}
		return !found
	})
	return found
}

var matchTextFilters = map[string]bool{"grep": true, "egrep": true, "fgrep": true, "rg": true}

func matchTextFilter(c *syntax.CallExpr) bool {
	if len(c.Args) == 0 {
		return false
	}
	v, ok := matchUnquoted(c.Args[0])
	return ok && matchTextFilters[path.Base(v)]
}

func (w *matchWalk) callHoldsWKRun(c *syntax.CallExpr) bool {
	for i := 0; i+1 < len(c.Args); i++ {
		if w.isWKWord(c.Args[i]) && c.Args[i+1].Lit() == "run" {
			return true
		}
	}
	return false
}

func (w *matchWalk) lookup(args []*syntax.Word) (s matchSpelling, literal, ok bool) {
	for _, words := range [][]*syntax.Word{args, w.withoutOptions(args)} {
		for _, s := range w.spellings {
			if len(words) >= len(s.words) && matchWordsEqual(words, s.words, matchUnquoted) {
				return s, matchWordsEqual(words, s.words, matchLiteral), true
			}
		}
	}
	return matchSpelling{}, false, false
}

func matchWordsEqual(args []*syntax.Word, words []string, value func(*syntax.Word) (string, bool)) bool {
	for i, want := range words {
		if got, ok := value(args[i]); !ok || got != want {
			return false
		}
	}
	return true
}

func matchLiteral(w *syntax.Word) (string, bool) {
	lit := w.Lit()
	return lit, lit != "" && !strings.ContainsRune(lit, '\\')
}

func matchUnquoted(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		text, ok := matchUnquotedPart(part)
		if !ok {
			return "", false
		}
		b.WriteString(text)
	}
	return b.String(), true
}

func matchUnquotedPart(part syntax.WordPart) (string, bool) {
	switch p := part.(type) {
	case *syntax.Lit:
		return matchUnescape(p.Value), true
	case *syntax.SglQuoted:
		return p.Value, !p.Dollar
	case *syntax.DblQuoted:
		var b strings.Builder
		for _, inner := range p.Parts {
			text, ok := matchUnquotedPart(inner)
			if !ok {
				return "", false
			}
			b.WriteString(text)
		}
		return b.String(), true
	}
	return "", false
}

func matchUnescape(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	escaped := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteByte(s[i])
	}
	return b.String()
}

func (w *matchWalk) insert(c *syntax.CallExpr, g matchGate) {
	prefix, ok := matchPrefix(w.exe, g.entry)
	if !ok {
		w.miss(c, "the wk path or the entry cannot be quoted")
		return
	}
	if w.backquotes > 0 && strings.ContainsAny(prefix, "\\`$") {
		w.miss(c, "inside backticks")
		return
	}
	w.inserts = append(w.inserts, matchInsert{at: g.word.Pos().Offset(), text: prefix})
}

func Prefix(wkExe string, e MatchEntry) (string, bool) { return matchPrefix(wkExe, e) }

func matchPrefix(exe string, e MatchEntry) (string, bool) {
	words := []string{exe, "run", "--slot", e.Class}
	for _, p := range e.TrimAfter {
		words = append(words, "--trim", p)
	}
	words = append(words, "--")
	for i, word := range words {
		if words[i] = matchQuote(word); words[i] == "" {
			return "", false
		}
	}
	return strings.Join(words, " ") + " ", true
}

func matchQuote(s string) string {
	q, err := syntax.Quote(s, syntax.LangBash)
	if err != nil {
		return ""
	}
	return q
}

func (w *matchWalk) miss(c *syntax.CallExpr, reason string) {
	w.missed = append(w.missed, Missed{Command: w.text(c.Pos(), c.End()), Reason: reason})
}

func (w *matchWalk) text(from, to syntax.Pos) string {
	end := min(to.Offset(), uint(len(w.src)))
	return w.src[min(from.Offset(), end):end]
}

var matchWKRun = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])wk\s+run([^A-Za-z0-9_.-]|$)`)

func matchUnparsed(command string, spellings []matchSpelling, err error) []Missed {
	if !matchMentions(command, spellings) {
		return nil
	}
	return []Missed{{Command: command, Reason: "does not parse: " + err.Error()}}
}

func matchMentions(text string, spellings []matchSpelling) bool {
	return len(matchMentioned(text, spellings)) > 0
}

func matchMentioned(text string, spellings []matchSpelling) []matchSpelling {
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(";&|()<>'\"`$", r)
	})
	var found []matchSpelling
	for i := 0; i < len(tokens); i++ {
		for _, s := range spellings {
			if n := matchTokens(tokens[i:], s.words); n > 0 {
				found = append(found, s)
				i += n - 1
				break
			}
		}
	}
	return found
}

// matchTokens returns how many tokens the spelling takes at the start of tokens, with the options
// before its subcommand, or 0.
func matchTokens(tokens, words []string) int {
	if len(tokens) >= len(words) && slices.Equal(tokens[:len(words)], words) {
		return len(words)
	}
	sub := matchSubcommandAt(tokens)
	end := sub + len(words) - 1
	if len(words) > 1 && end <= len(tokens) && tokens[0] == words[0] && slices.Equal(tokens[sub:end], words[1:]) {
		return end
	}
	return 0
}

func matchApply(src string, inserts []matchInsert) string {
	sort.SliceStable(inserts, func(i, j int) bool { return inserts[i].at < inserts[j].at })
	var b strings.Builder
	last := uint(0)
	for _, in := range inserts {
		b.WriteString(src[last:in.at])
		b.WriteString(in.text)
		last = in.at
	}
	b.WriteString(src[last:])
	return b.String()
}
