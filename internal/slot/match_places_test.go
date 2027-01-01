package slot

import (
	"reflect"
	"testing"
)

var matchTestPlaces = []matchTestCase{
	{"two gates in one pipeline", `bun run lint | bunx eslint --stdin`,
		`/x/wk run --slot check -- bun run lint | bunx eslint --stdin`,
		[]Missed{{"bunx eslint --stdin", "another gate of this pipeline has the place"}}},
	{"two gates of two classes in one pipeline", `bun run build | bunx eslint --stdin`,
		`/x/wk run --slot heavy --trim web/.next/cache -- bun run build | bunx eslint --stdin`,
		[]Missed{{"bunx eslint --stdin", "another gate of this pipeline has the place"}}},
	{"three gates in one pipeline", `go test ./a | go test ./b |& go test ./c`,
		`/x/wk run --slot check -- go test ./a | go test ./b |& go test ./c`,
		[]Missed{{"go test ./b", "another gate of this pipeline has the place"}, {"go test ./c", "another gate of this pipeline has the place"}}},
	{"a gate after a filter", `cat a.tsx | bunx eslint --stdin`, `cat a.tsx | /x/wk run --slot check -- bunx eslint --stdin`, nil},
	{"two gates on one side of a pipe", `(go test ./a; go test ./b) | tail -5`,
		`(/x/wk run --slot check -- go test ./a; /x/wk run --slot check -- go test ./b) | tail -5`, nil},
	{"a gate in a loop that reads a gate", `go test ./a | while read -r l; do go test ./b; done`,
		`/x/wk run --slot check -- go test ./a | while read -r l; do go test ./b; done`,
		[]Missed{{"go test ./b", "another gate of this pipeline has the place"}}},
	{"a gate after a pipeline", `go test ./a | tail -5; go test ./b`,
		`/x/wk run --slot check -- go test ./a | tail -5; /x/wk run --slot check -- go test ./b`, nil},
	{"two gates with && and ||", `go test ./a && go test ./b || go test ./c`,
		`/x/wk run --slot check -- go test ./a && /x/wk run --slot check -- go test ./b || /x/wk run --slot check -- go test ./c`, nil},

	{"a function named like a gate", `tsc() { npx tsc "$@"; }; tsc --noEmit`, `tsc() { npx tsc "$@"; }; tsc --noEmit`,
		[]Missed{{"tsc --noEmit", "a shell function of this line has the name tsc"}}},
	{"the function keyword", `function bun { echo "$@"; }; bun run build`, `function bun { echo "$@"; }; bun run build`,
		[]Missed{{"bun run build", "a shell function of this line has the name bun"}}},
	{"command skips a function", `go() { echo "$@"; }; command go test ./...`,
		`go() { echo "$@"; }; command /x/wk run --slot check -- go test ./...`, nil},
	{"a function with another name", `log() { echo "$@"; }; go test ./...`,
		`log() { echo "$@"; }; /x/wk run --slot check -- go test ./...`, nil},

	{"HOME= before a gate", `HOME=/tmp/h go test ./...`, `HOME=/tmp/h go test ./...`,
		[]Missed{{"HOME=/tmp/h go test ./...", "after an assignment that moves wk's home"}}},
	{"WK_HOME= before a gate", `WK_HOME=/tmp/h go test ./...`, `WK_HOME=/tmp/h go test ./...`,
		[]Missed{{"WK_HOME=/tmp/h go test ./...", "after an assignment that moves wk's home"}}},
	{"export HOME= before a gate", `export HOME=/tmp/h; go test ./...`, `export HOME=/tmp/h; go test ./...`,
		[]Missed{{"go test ./...", "after an assignment that moves wk's home"}}},
	{"HOME= as its own statement", `HOME=/tmp/h && go test ./...`, `HOME=/tmp/h && go test ./...`,
		[]Missed{{"go test ./...", "after an assignment that moves wk's home"}}},
	{"HOME= before another command", `HOME=/tmp/h ls; go test ./...`, `HOME=/tmp/h ls; /x/wk run --slot check -- go test ./...`, nil},
	{"export HOME without a value", `export HOME; go test ./...`, `export HOME; /x/wk run --slot check -- go test ./...`, nil},
	{"WK_RUN_NO_CACHE= before a gate", `WK_RUN_NO_CACHE=1 go test ./...`, `WK_RUN_NO_CACHE=1 /x/wk run --slot check -- go test ./...`, nil},
	{"another assignment", `CI=1 go test ./...`, `CI=1 /x/wk run --slot check -- go test ./...`, nil},

	{"go -C", `go -C backend test ./...`, `/x/wk run --slot check -- go -C backend test ./...`, nil},
	{"go -C with a variable", `go -C "$d" test ./...`, `/x/wk run --slot check -- go -C "$d" test ./...`, nil},
	{"bun --cwd", `bun --cwd web run build`, `/x/wk run --slot heavy --trim web/.next/cache -- bun --cwd web run build`, nil},
	{"bun --cwd=", `bun --cwd="web" run build`, `/x/wk run --slot heavy --trim web/.next/cache -- bun --cwd="web" run build`, nil},
	{"env before go -C", `env CI=1 go -C backend test ./...`, `env CI=1 /x/wk run --slot check -- go -C backend test ./...`, nil},
	{"go -C inside sh -c", `sh -c 'go -C backend test ./...'`, `/x/wk run --slot check -- sh -c 'go -C backend test ./...'`, nil},
	{"go -C with a folder named test", `go -C test build ./...`, `go -C test build ./...`, nil},
	{"an option of a program that wk does not read", `tool -C web test`, `tool -C web test`, nil},

	{"bash with a here document", "bash <<'EOF'\ncd web && bun run build\nEOF", "bash <<'EOF'\ncd web && bun run build\nEOF",
		[]Missed{{"bash", "inside bash that reads its commands from stdin"}}},
	{"bash with a here string", `bash -e <<< "go test ./..."`, `bash -e <<< "go test ./..."`,
		[]Missed{{"bash -e", "inside bash that reads its commands from stdin"}}},
	{"a text piped into sh", `echo "go test ./..." | sh -s -- -v`, `echo "go test ./..." | sh -s -- -v`,
		[]Missed{{"sh -s -- -v", "inside sh that reads its commands from stdin"}}},
	{"a here document for a script", "bash run.sh <<'EOF'\ngo test ./...\nEOF", "bash run.sh <<'EOF'\ngo test ./...\nEOF", nil},
	{"a here document for cat", "cat > notes.md <<'EOF'\ngo test ./...\nEOF", "cat > notes.md <<'EOF'\ngo test ./...\nEOF", nil},
	{"a here document without a gate", "bash <<'EOF'\nls\nEOF", "bash <<'EOF'\nls\nEOF", nil},
}

func TestMatchPlaces(t *testing.T) {
	sf := matchTestSlots(t)
	for _, tc := range matchTestPlaces {
		t.Run(tc.name, func(t *testing.T) {
			out, changed, missed, err := Rewrite(tc.in, matchTestExe, sf)
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			if out != tc.want || changed != (tc.want != tc.in) {
				t.Errorf("Rewrite(%q)\n got %q changed=%v\nwant %q", tc.in, out, changed, tc.want)
			}
			if !reflect.DeepEqual(missed, tc.missed) {
				t.Errorf("missed\n got %#v\nwant %#v", missed, tc.missed)
			}
		})
	}
}
