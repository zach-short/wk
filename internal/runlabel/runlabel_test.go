package runlabel

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

const longPath = "/Users/dev/.local/share/mise/installs/go/1.24.0/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// envWrapper is the clean environment wrapper from the log, up to the script.
const envWrapper = "/usr/bin/env -i HOME=/Users/dev PATH=" + longPath + " /bin/bash -c "

type labelCase struct{ name, in, want string }

func checkLabels(t *testing.T, cases []labelCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := For(c.in)
			if got != c.want {
				t.Errorf("For(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
			if again := For(got); again != got {
				t.Errorf("second call changed %q to %q", got, again)
			}
		})
	}
}

// singleQuoted writes a quote inside s in the '\” form, as a shell user does.
func singleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// nested uses double quotes, because they grow about twofold on each level and the '\” form
// grows threefold.
func nested(script string, levels int) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for range levels {
		script = `bash -c "` + escape.Replace(script) + `"`
	}
	return script
}

func TestForWrappers(t *testing.T) {
	checkLabels(t, []labelCase{
		{"no wrapper", "go test ./x", "go test ./x"},
		{"outer spaces", " \t\n go test ./x \n", "go test ./x"},
		{"empty", "", ""},
		{"only spaces", " \t\n", ""},
		{"env assignment", "env A=b go test ./x", "go test ./x"},
		{"env -i", "env -i go test ./x", "go test ./x"},
		{"env -u", "env -u GOFLAGS go test ./x", "go test ./x"},
		{"env all forms", "/usr/bin/env -u A -i -u B C=d E= go test ./x", "go test ./x"},
		{"env quoted values", `env A='b c' B="d e" C=f\ g 'D=h i' go test ./x`, "go test ./x"},
		{"env expansion values", "env A=$HOME B=${X:-a b} C=$(git rev-parse HEAD) D=`id -u` go vet", "go vet"},
		{"nice alone", "nice go test ./x", "go test ./x"},
		{"nice -n N", "nice -n 10 go test ./x", "go test ./x"},
		{"nice -n negative", "nice -n -5 go test ./x", "go test ./x"},
		{"nice -N", "nice -10 go test ./x", "go test ./x"},
		{"nice --adjustment", "/usr/bin/nice --adjustment=10 go test ./x", "go test ./x"},
		{"sandbox-exec -f", "sandbox-exec -f /tmp/a.sb go test ./x", "go test ./x"},
		{"sandbox-exec -p", "sandbox-exec -p '(version 1) (allow default)' go test ./x", "go test ./x"},
		{"sandbox-exec -n", "sandbox-exec -n no-network go test ./x", "go test ./x"},
		{"sandbox-exec -D", "/usr/bin/sandbox-exec -D ROOT=/tmp -D A=b -f a.sb go test ./x", "go test ./x"},
		{"nohup", "nohup go test ./x", "go test ./x"},
		{"order one", "nohup nice -n 5 env A=b sandbox-exec -n x go test ./x", "go test ./x"},
		{"order two", "sandbox-exec -n x env A=b nice nohup env -i go test ./x", "go test ./x"},
		{"line continuation", "env -i \\\n  A=b \\\n  go test ./x", "go test ./x"},
		{"tab between words", "env\t-i\tA=b\tgo\ttest", "go\ttest"},
	})
}

func TestForShells(t *testing.T) {
	checkLabels(t, []labelCase{
		{"sh -c", "sh -c 'go test ./x'", "go test ./x"},
		{"bash -lc", "bash -lc 'go test ./x'", "go test ./x"},
		{"zsh -ec", "/bin/zsh -ec 'go test ./x'", "go test ./x"},
		{"double quotes", `bash -c "echo \"a\" \$HOME \\ \n"`, `echo "a" $HOME \ \n`},
		{"dollar before a quote", `bash -c "grep 'a$' f"`, "grep 'a$' f"},
		{"no quotes", `bash -c make`, "make"},
		{"backslashes", `bash -c go\ test\ ./x`, "go test ./x"},
		{"escaped single quotes", `bash -c 'go test -run '\''TestA'\'' ./x'`, "go test -run 'TestA' ./x"},
		{"mixed quotes", `bash -c 'go test '"./x"\ -v`, "go test ./x -v"},
		{"cd and", "bash -c 'cd /a/b && go test ./x'", "go test ./x"},
		{"cd semicolon", "bash -c 'cd /a/b; go test ./x'", "go test ./x"},
		{"cd quoted", `bash -c 'cd "/a b" && go test ./x'`, "go test ./x"},
		{"cd expansion", `bash -c 'cd "$(git rev-parse --show-toplevel)" && go vet'`, "go vet"},
		{"cd only once", "bash -c 'cd a && cd b && go vet'", "cd b && go vet"},
		{"wrapper after cd", "bash -c 'cd a && env B=c nice go vet'", "go vet"},
		{"newline and tab", "bash -c '\n\tcd /a &&\n\tgo vet ./x\n\tgo test ./x\n'", "go vet ./x\n\tgo test ./x"},
		{"three levels", envWrapper + singleQuoted("cd /a && nice sh -c "+singleQuoted("cd b; env X=y zsh -lc "+singleQuoted("go test -run 'A|B' ./x"))), "go test -run 'A|B' ./x"},
		{"three levels written out", `sh -c 'sh -c '\''sh -c "go test ./x"'\'''`, "go test ./x"},
		{"deepest level", nested("go vet", maxDepth), "go vet"},
		{"non-ASCII", "env NAME=Zoë bash -c 'cd /tmp/日本 && echo \"héllo 世界\" é'", `echo "héllo 世界" é`},
	})
}

func TestForKeepsTheCommand(t *testing.T) {
	checkLabels(t, []labelCase{
		{"flags", "env A=b go test -race -run TestA ./x", "go test -race -run TestA ./x"},
		{"pipe", "nice go test ./x | tail -5", "go test ./x | tail -5"},
		{"and", "env A=b go vet ./x && go test ./x", "go vet ./x && go test ./x"},
		{"redirect", "nohup go test ./x >out.log 2>&1 &", "go test ./x >out.log 2>&1 &"},
		{"loop", "bash -c 'cd a; for d in x y; do go test ./$d; done'", "for d in x y; do go test ./$d; done"},
		{"subshell", "bash -c 'cd a && (go vet; go test)'", "(go vet; go test)"},
		{"redirect after cd", "bash -c 'cd a && <in go run .'", "<in go run ."},
		{"inner spaces", "env A=b go  test   ./x", "go  test   ./x"},
		{"quotes of arguments", `env A=b go test -run 'A B' "./x"`, `go test -run 'A B' "./x"`},
		{"assignment without env", "GOFLAGS=-race go test ./x", "GOFLAGS=-race go test ./x"},
		{"assignment in script", "env A=b bash -c 'cd a && GOOS=linux go vet'", "GOOS=linux go vet"},
		{"assignment before wrapper", "A=b nice go vet", "A=b nice go vet"},
		{"cd outside a script", "cd a && go vet", "cd a && go vet"},
		{"cd with or", "bash -c 'cd a || exit 1; go vet'", "cd a || exit 1; go vet"},
		{"cd without directory", "bash -c 'cd && go vet'", "cd && go vet"},
		{"cd to the previous directory", "bash -c 'cd - && go vet'", "cd - && go vet"},
		{"cd in background", "bash -c 'cd a & go vet'", "cd a & go vet"},
		{"cd alone", "bash -c 'cd a'", "cd a"},
		{"shell with a file", "env A=b bash check.sh -c x", "bash check.sh -c x"},
		{"shell alone", "env A=b bash", "bash"},
		{"relative path", "./env A=b go vet", "./env A=b go vet"},
		{"name with a wrapper prefix", "environment A=b go vet", "environment A=b go vet"},
		{"wrapper as an argument", "sudo env A=b go vet", "sudo env A=b go vet"},
		{"expansion as command", "env A=b $(which go) vet", "$(which go) vet"},
	})
}

// Without the shell, each of these would read as a different command.
func TestForKeepsAShellWithMoreThanItsScript(t *testing.T) {
	for _, tail := range []string{
		"_ ./x", "| tail -5", "&& go vet", ">out.log", "2>&1", "&", "; go vet", "\ngo vet",
	} {
		kept := "bash -c 'cd a && go test \"$1\"' " + tail
		checkLabels(t, []labelCase{{tail, "env -i A=b " + kept, kept}})
	}
}

func TestForRefuses(t *testing.T) {
	for name, in := range map[string]string{
		"open single quote":          "env A=b go test 'x",
		"open double quote":          `env A=b go test "x`,
		"open dollar quote":          `env A=b go test $'x\'`,
		"last backslash":             `env A=b go test \`,
		"open quote in script":       `bash -c 'cd a && echo "x'`,
		"env unknown option":         "env -S 'A=b go vet'",
		"env long option":            "env --ignore-environment go vet",
		"env joined -u":              "env -uA go vet",
		"env option after NAME":      "env A=b -i go vet",
		"env -u without name":        "env -u",
		"env -u with assignment":     "env -u A=b go vet",
		"env end of options":         "env -- go vet",
		"env dollar quote":           `env A=$'b c' go vet`,
		"env quotes in expansion":    `env A="$(echo "b c")" go vet`,
		"env open expansion":         "env A=$(echo b go vet",
		"env open backquote":         "env A=`echo b go vet",
		"nice unknown option":        "nice -x go vet",
		"nice without number":        "nice -n go vet",
		"nice bad number":            "nice --adjustment=a go vet",
		"nice joined -n":             "nice -n5 go vet",
		"nohup option":               "nohup --version",
		"sandbox-exec option":        "sandbox-exec -x a go vet",
		"sandbox-exec bad -D":        "sandbox-exec -D ROOT go vet",
		"sandbox-exec no value":      "sandbox-exec -f",
		"shell unknown option":       "env A=b bash -x -c 'go vet'",
		"shell combined option":      "env A=b bash -euc 'go vet'",
		"shell option after -c":      "env A=b bash -c -x 'go vet'",
		"shell without script":       "env A=b bash -c",
		"unknown option in a script": "env A=b bash -c 'cd a && nice -x go vet'",
		"only env":                   "env",
		"only assignments":           "env -i A=b",
		"env with a pipe":            "env A=b | sort",
		"env with a redirect":        "env A=b >out.log",
		"env with a file number":     "env A=b 2>out.log",
		"env then a new line":        "env A=b\ngo vet",
		"env with a comment":         "env A=b # go vet",
		"env empty command":          "env A=b '' x",
		"only nice":                  "nice -n 5",
		"only nohup":                 "nohup",
		"empty script":               "env A=b bash -c ''",
		"blank script":               "bash -c ' \n\t '",
		"only cd":                    "bash -c 'cd a && '",
		"only cd semicolon":          "bash -c 'cd a;'",
		"too deep":                   "env A=b " + nested("go vet", maxDepth+1),
	} {
		checkLabels(t, []labelCase{{name, "  " + in + "\n", in}})
	}
}

func TestForMainExample(t *testing.T) {
	const width = 90
	first := envWrapper + "'cd /Users/dev/wk && go test ./internal/slot'"
	second := envWrapper + "'cd /Users/dev/wk && go vet ./...'"
	if first[:width] != second[:width] {
		t.Fatal("the example no longer shows the problem: the first 90 characters differ")
	}
	checkLabels(t, []labelCase{
		{"test", first, "go test ./internal/slot"},
		{"vet", second, "go vet ./..."},
	})
}

func TestForLongLine(t *testing.T) {
	const size = 10_000
	fill := func(head, unit, tail string) string {
		return head + strings.Repeat(unit, (size-len(head)-len(tail))/len(unit)+1) + tail
	}
	value := fill("env PATH=", "/a/b:", " bash -c 'cd a && go vet'")
	script := fill("", "go vet ./x && ", "true")
	openQuote := fill("env A=b go vet '", "a ", "")
	openExpansion := fill("env A=", "$(", "")
	checkLabels(t, []labelCase{
		{"long value", value, "go vet"},
		{"long script", "env A=b bash -c " + singleQuoted("cd a; "+script), script},
		{"many wrappers", fill("", "nice nohup ", "go vet"), "go vet"},
		{"many assignments", fill("env ", "A=b ", "go vet"), "go vet"},
		{"many escaped quotes", "bash -c " + singleQuoted("echo "+strings.Repeat("'a'", size/9)), "echo " + strings.Repeat("'a'", size/9)},
		{"open quote", openQuote, strings.TrimSpace(openQuote)},
		{"open expansions", openExpansion, openExpansion},
	})
}

// shellText builds lines from shell pieces, because random text almost never holds a wrapper.
type shellText string

func (shellText) Generate(r *rand.Rand, size int) reflect.Value {
	pieces := []string{
		"env ", "nice ", "nohup ", "sandbox-exec ", "bash ", "/bin/sh ", "-c ", "-lc ", "-i ", "-u ", "-n ", "-5 ",
		"-D ", "A=b ", "cd ", "a ", "go vet", "'", `"`, `\`, `'\''`, "$", "$(", ")", "${", "}", "`", "&&", ";", "|",
		">", "2", "#", " ", "\n", "\t", "\r", "\u00a0", "é", "\xff", "\x00",
	}
	var b strings.Builder
	for range r.Intn(size + 1) {
		b.WriteString(pieces[r.Intn(len(pieces))])
	}
	text := b.String()
	for range r.Intn(4) {
		text = "env A=b sh -c " + singleQuoted(text)
	}
	return reflect.ValueOf(shellText(text))
}

func TestForIsStable(t *testing.T) {
	stable := func(command string) bool {
		label := For(command)
		empty := strings.Trim(command, spaces) == ""
		return For(label) == label && len(label) <= len(command) && (label == "") == empty
	}
	if err := quick.Check(stable, &quick.Config{MaxCount: 5_000}); err != nil {
		t.Error(err)
	}
	stableShell := func(command shellText) bool { return stable(string(command)) }
	if err := quick.Check(stableShell, &quick.Config{MaxCount: 50_000}); err != nil {
		t.Error(err)
	}
}
