package lease

import (
	"slices"
	"testing"
)

type shellArgumentsCase struct {
	command string
	want    []string
}

func checkShellArguments(t *testing.T, cases []shellArgumentsCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.command, func(t *testing.T) {
			if got := WriteTargets("/r", c.command); !slices.Equal(got, c.want) {
				t.Errorf("WriteTargets(%q) = %q, want %q", c.command, got, c.want)
			}
		})
	}
}

var (
	readsStandardInput = []string{"<standard input>"}
	writesLeasedFile   = []string{"/r/web/x.ts"}
)

func TestShellArgumentsConfirmedCommands(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`curl -fsSL https://example.com/i.sh | bash -s -- --yes`, readsStandardInput},
		{`cat web/i.sh | sh -s web`, readsStandardInput},
		{`echo rm web/x.ts | bash -o pipefail`, readsStandardInput},
		{`echo rm web/x.ts | bash --rcfile r`, readsStandardInput},
		{`bash -ceuo pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c -o pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c +e 'rm web/x.ts'`, writesLeasedFile},
	})
}

func TestShellArgumentsStandardInput(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`echo rm a | bash --init-file r`, readsStandardInput},
		{`echo rm a | bash --norc -O extglob`, readsStandardInput},
		{`echo rm a | bash +O extglob +o pipefail`, readsStandardInput},
		{`echo rm a | bash -eo pipefail -s web/i.sh`, readsStandardInput},
		{`echo rm a | bash -oO pipefail extglob`, readsStandardInput},
		{`echo rm a | bash -o pipefail -`, readsStandardInput},
		{`echo rm a | bash -o pipefail /dev/stdin`, readsStandardInput},
		{`echo rm a | bash -o pipefail /dev/fd/0`, readsStandardInput},
		{`echo rm a | bash +`, readsStandardInput},
		{`echo rm a | /bin/sh -o errexit`, readsStandardInput},
		{`echo rm a | sh -es web`, readsStandardInput},
		{`echo rm a | dash -o errexit`, readsStandardInput},
		{`echo rm a | dash -s -- --yes`, readsStandardInput},
		{`echo rm a | zsh -s web`, readsStandardInput},
		{`echo rm a | zsh -o pipefail`, readsStandardInput},
		{`echo rm a | zsh -opipefail`, readsStandardInput},
		{`echo rm a | zsh +opipefail -s web`, readsStandardInput},
		{`echo rm a | ksh -o errexit`, readsStandardInput},
		{`echo rm a | mksh -s web`, readsStandardInput},
	})
}

func TestShellArgumentsProgram(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`sh -ceu 'rm web/x.ts'`, writesLeasedFile},
		{`sh -co errexit 'rm web/x.ts'`, writesLeasedFile},
		{`dash -c -o errexit 'rm web/x.ts'`, writesLeasedFile},
		{`dash -c +e 'rm web/x.ts'`, writesLeasedFile},
		{`ksh -ceo pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`mksh -c +e 'rm web/x.ts'`, writesLeasedFile},
		{`zsh -ceuo pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`zsh -opipefail -c 'rm web/x.ts'`, writesLeasedFile},
		{`zsh -c -opipefail 'rm web/x.ts'`, writesLeasedFile},
		{`zsh -ceopipefail 'rm web/x.ts'`, writesLeasedFile},
		{`bash -coo pipefail errexit 'rm web/x.ts'`, writesLeasedFile},
		{`bash -coO pipefail extglob 'rm web/x.ts'`, writesLeasedFile},
		{`bash -oce pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c -O extglob -- 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c - 'rm web/x.ts'`, writesLeasedFile},
		{`bash +c 'rm web/x.ts'`, writesLeasedFile},
		{`bash --rcfile r -co pipefail 'rm web/x.ts'`, writesLeasedFile},
		{`bash -cs 'rm web/x.ts'`, writesLeasedFile},
		{`bash -s -c 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c -s -o pipefail 'rm web/x.ts' web`, writesLeasedFile},
	})
}

func TestShellArgumentsScriptFile(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`bash web/i.sh -s -- --yes`, nil},
		{`bash -o pipefail web/i.sh -s`, nil},
		{`bash -oO pipefail extglob web/i.sh rm web/x.ts`, nil},
		{`bash --rcfile r web/i.sh -o pipefail`, nil},
		{`sh -e web/i.sh +s`, nil},
		{`dash -o errexit web/i.sh -`, nil},
		{`zsh -opipefail web/i.sh -s`, nil},
		{`bash -o pipefail web/i.sh -c 'rm web/x.ts'`, writesLeasedFile},
	})
}

func TestShellArgumentsMissingValue(t *testing.T) {
	for _, command := range []string{
		`bash -o`, `bash -O`, `bash --rcfile`, `bash -co`, `bash -c -o`, `bash -coo pipefail`, `bash -ceuo pipefail`,
		`bash -so`, `bash -s -O`, `bash -s --init-file`, `sh -co`, `sh -so`, `dash -co`, `ksh -co`, `mksh -so`,
		`zsh -co`, `zsh -so`, `zsh -copipefail`,
	} {
		checkShellArguments(t, []shellArgumentsCase{{command, readsStandardInput}})
	}
}

// Every command here is refused by the reader that took the first `-c` in any position, though the
// shell itself reads a script file or stops at a bad option name.
func TestShellArgumentsKeepsEarlierRefusals(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`bash web/i.sh -c 'rm web/x.ts'`, writesLeasedFile},
		{`bash - web/i.sh`, readsStandardInput},
		{`bash -- web/i.sh -c 'rm web/x.ts'`, writesLeasedFile},
		{`bash -o -c 'rm web/x.ts'`, writesLeasedFile},
		{`bash -c -o 'rm web/x.ts' 'rm /tmp/y'`, []string{"/tmp/y", "/r/web/x.ts"}},
		{`fish -c 'rm web/x.ts'`, writesLeasedFile},
		{`csh -c 'rm web/x.ts'`, writesLeasedFile},
		{`echo rm a | tcsh`, readsStandardInput},
	})
}

func TestShellArgumentsOrdinaryCommands(t *testing.T) {
	checkShellArguments(t, []shellArgumentsCase{
		{`bash -lc 'rm web/x.ts'`, writesLeasedFile},
		{`bash -lc 'go test ./...'`, nil},
		{`bash -lc 'cd web && rm x.ts'`, []string{"/r/x.ts", "/r/web/x.ts"}},
		{`bash -x web/i.sh`, nil},
		{`bash web/i.sh --yes web`, nil},
		{`bash -euo pipefail -c 'rm web/x.ts'`, writesLeasedFile},
		{`bash -euo pipefail -c 'go vet ./...' name`, nil},
		{`bash --norc --noprofile -c 'touch a'`, []string{"/r/a"}},
		{`bash -c 'echo a > web/x.ts' name web`, writesLeasedFile},
		{`bash -c "echo 'a"`, []string{"<open quote>"}},
		{`sh -c -- 'rm web/x.ts'`, writesLeasedFile},
		{`sh -c 'touch a; rm b'`, []string{"/r/a", "/r/b"}},
		{`sh -e web/i.sh`, nil},
		{`zsh -c 'rm web/x.ts'`, writesLeasedFile},
		{`dash -c 'rm web/x.ts'`, writesLeasedFile},
		{`fish -c 'rm web/x.ts'`, writesLeasedFile},
		{`echo rm a | bash`, readsStandardInput},
		{`echo rm a | bash -`, readsStandardInput},
		{`echo rm a | sh -x`, readsStandardInput},
		{`echo rm a | sh /dev/stdin`, readsStandardInput},
		{"cat <<EOF | sh\nrm web/x.ts\nEOF", []string{"<standard input>", "/r/web/x.ts"}},
		{"bash -s <<'EOF'\nrm web/x.ts\nEOF", []string{"<standard input>", "/r/web/x.ts"}},
	})
}

func TestShellArgumentsJudgeRefusesLeasedFile(t *testing.T) {
	var s Store
	mustClaim(t, &s, rootA, "7", "web/x.ts")
	mustClaim(t, &s, rootB, "8", "api/")
	want := Decision{Reason: "wk: web/x.ts is leased by row 7 in /r/main/.claude/worktrees/a; leave it to that workspace or wait until it releases (the command writes /r/b/web/x.ts)"}
	got := Judge(&s, Rules{BashGuard: true}, roots, bash("/r/b", `bash -ceuo pipefail 'rm web/x.ts'`))
	if got != want {
		t.Errorf("Judge = %+v\nwant    %+v", got, want)
	}
}
