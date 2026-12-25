package slot

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const nestingLimit = 8

var (
	setupCommands = []string{"cd", "pushd", "popd", ".", "source", "export", "set", "unset", "ulimit", "umask",
		"trap", "echo", "printf", "true", ":", "test", "[", "mkdir", "rm"}
	shells   = []string{"sh", "bash", "zsh"}
	runners  = []string{"bunx", "npx"}
	wrappers = map[string]wrapper{
		"env":          {valued: []string{"-u", "-C", "-P", "--unset", "--chdir"}},
		"nice":         {valued: []string{"-n", "--adjustment"}},
		"sandbox-exec": {valued: []string{"-f", "-p", "-n", "-D"}},
		"time":         {valued: []string{"-o"}},
		"timeout":      timeoutWrapper,
		"gtimeout":     timeoutWrapper,
		"caffeinate":   {valued: []string{"-t", "-w"}},
		"nohup":        {},
		"command":      {},
		"exec":         {valued: []string{"-a"}},
	}
	timeoutWrapper = wrapper{valued: []string{"-s", "-k", "--signal", "--kill-after"}, operands: 1}
	subcommands    = map[string][]string{
		"go":    {"-C"},
		"swift": {"--package-path"},
		"cargo": {"--manifest-path"},
		"git":   {"-C", "-c"},
		"bun":   {"--cwd", "--filter", "-F"},
		"npm":   {"--prefix", "-w", "--workspace"},
		"pnpm":  {"-C", "--dir", "--filter", "-F"},
		"yarn":  {"--cwd"},
		"xcrun": {"--sdk", "--toolchain"},
		"make":  {"-C", "-f", "-j"},
	}
	xcodebuildActions = []string{"test", "build", "build-for-testing", "test-without-building", "archive", "analyze", "clean"}
	xcodebuildValued  = []string{"-workspace", "-project", "-scheme", "-target", "-configuration", "-sdk", "-arch",
		"-destination", "-destination-timeout", "-derivedDataPath", "-resultBundlePath", "-xcconfig", "-archivePath",
		"-exportPath", "-exportOptionsPlist", "-testPlan", "-only-testing", "-skip-testing", "-toolchain",
		"-parallel-testing-worker-count", "-clonedSourcePackagesDirPath", "-packageCachePath"}
)

type wrapper struct {
	valued   []string
	operands int
}

func programName(command string) string {
	if name := scriptProgram(command, 0); name != "" {
		return name
	}
	return "unknown"
}

func scriptProgram(script string, depth int) string {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(script), "")
	if err != nil {
		return argvProgram(strings.Fields(script), depth)
	}
	setup, found := "", ""
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.CmdSubst, *syntax.FuncDecl:
			return false
		case *syntax.CallExpr:
			argv := literalWords(script, n.Args)
			if found != "" || len(argv) == 0 {
				return false
			}
			if strings.HasPrefix(argv[0], "-") {
				argv = append([]string{"time"}, argv...)
			}
			if !slices.Contains(setupCommands, path.Base(argv[0])) {
				found = argvProgram(argv, depth)
			} else if setup == "" {
				setup = path.Base(argv[0])
			}
		}
		return found == ""
	})
	if found == "" {
		return setup
	}
	return found
}

func literalWords(src string, words []*syntax.Word) []string {
	out := make([]string, len(words))
	for i, w := range words {
		var b strings.Builder
		writeLiteral(&b, src, w.Parts, false)
		out[i] = b.String()
	}
	return out
}

func writeLiteral(b *strings.Builder, src string, parts []syntax.WordPart, quoted bool) {
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(p.Value, quoted))
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			writeLiteral(b, src, p.Parts, true)
		default:
			b.WriteString(src[p.Pos().Offset():p.End().Offset()])
		}
	}
}

func unescape(s string, quoted bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (!quoted || strings.IndexByte("\\\"$`", s[i+1]) >= 0) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func argvProgram(argv []string, depth int) string {
	for len(argv) > 0 && isAssignment(argv[0]) {
		argv = argv[1:]
	}
	if len(argv) == 0 || depth > nestingLimit {
		return ""
	}
	name, args := path.Base(argv[0]), argv[1:]
	if w, ok := wrappers[name]; ok {
		if inner := argvProgram(w.unwrap(args), depth+1); inner != "" {
			return inner
		}
		return name
	}
	switch {
	case slices.Contains(shells, name):
		return shellProgram(name, args, depth+1)
	case slices.Contains(runners, name):
		return toolProgram(name, args, depth+1)
	case name == "node":
		return nodeProgram(args)
	case name == "xcodebuild":
		return xcodebuildProgram(args)
	}
	if valued, ok := subcommands[name]; ok {
		return subcommandProgram(name, valued, args, depth+1)
	}
	return name
}

func isAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	return ok && syntax.ValidName(strings.TrimSuffix(name, "+"))
}

func (w wrapper) unwrap(args []string) []string {
	rest := operandsAfterFlags(args, w.valued)
	for len(rest) > 0 && isAssignment(rest[0]) {
		rest = rest[1:]
	}
	return rest[min(w.operands, len(rest)):]
}

func operandsAfterFlags(args, valued []string) []string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if args[i] == "--" {
			return args[i+1:]
		}
		if takesValue(args[i], valued) {
			i++
		}
		i++
	}
	return args[min(i, len(args)):]
}

func takesValue(arg string, valued []string) bool {
	if slices.Contains(valued, arg) {
		return true
	}
	if strings.HasPrefix(arg, "--") {
		return false
	}
	for j := 1; j < len(arg); j++ {
		if slices.Contains(valued, "-"+arg[j:j+1]) {
			return j == len(arg)-1
		}
	}
	return false
}

func shellProgram(shell string, args []string, depth int) string {
	runsString := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"):
			runsString = runsString || strings.Contains(a, "c")
			if strings.ContainsRune(a[1:], 'o') {
				i++
			}
		case runsString:
			if inner := scriptProgram(a, depth); inner != "" {
				return inner
			}
			return shell
		default:
			return path.Base(a)
		}
	}
	return shell
}

func toolProgram(runner string, args []string, depth int) string {
	rest := operandsAfterFlags(args, []string{"-p", "--package"})
	if len(rest) == 0 {
		return runner
	}
	return argvProgram(rest, depth)
}

func nodeProgram(args []string) string {
	rest := operandsAfterFlags(args, []string{"-r", "--require", "--import", "--loader", "-e", "-p"})
	if len(rest) == 0 {
		return "node"
	}
	if strings.Contains(rest[0], "node_modules/") {
		return strings.TrimSuffix(path.Base(rest[0]), path.Ext(rest[0]))
	}
	return path.Base(rest[0])
}

func xcodebuildProgram(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case slices.Contains(xcodebuildValued, args[i]):
			i++
		case slices.Contains(xcodebuildActions, args[i]):
			return "xcodebuild " + args[i]
		}
	}
	return "xcodebuild"
}

func subcommandProgram(name string, valued, args []string, depth int) string {
	rest := operandsAfterFlags(args, valued)
	if len(rest) == 0 {
		return name
	}
	sub := rest[0]
	switch {
	case sub == "run" && slices.Contains([]string{"bun", "npm", "pnpm", "yarn"}, name):
		if script := operandsAfterFlags(rest[1:], valued); len(script) > 0 {
			return name + " run " + path.Base(script[0])
		}
	case sub == "x" && name == "bun", (sub == "exec" || sub == "dlx") && name != "go":
		return toolProgram(name+" "+sub, rest[1:], depth)
	case strings.Contains(sub, "/") || path.Ext(sub) != "":
		return path.Base(sub)
	}
	return name + " " + sub
}
