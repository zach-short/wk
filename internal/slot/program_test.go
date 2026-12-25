package slot

import (
	"slices"
	"testing"
)

func TestProgramNameLooksThroughWrappers(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"go", "test", "./..."}, "go test"},
		{[]string{"/usr/local/go/bin/go", "-C", "sub", "vet"}, "go vet"},
		{[]string{"/usr/bin/env", "-i", "HOME=/h", "PATH=/a b:/c", "nice", "-n", "10", "swift", "build"}, "swift build"},
		{[]string{"env", "-C", "/d", "GOCACHE=", "go", "test"}, "go test"},
		{[]string{"sandbox-exec", "-f", "net.sb", "/bin/zsh", "-c", "cd work/. && bun run lint"}, "bun run lint"},
		{[]string{"bash", "-lc", ". ./env.sh && A='x y' bunx --bun vitest run"}, "vitest"},
		{[]string{"sh", "-c", `cd "a b" && npx -y tsc --noEmit`}, "tsc"},
		{[]string{"/r/node_modules/.bin/vitest", "run"}, "vitest"},
		{[]string{"node", "node_modules/typescript/bin/tsc"}, "tsc"},
		{[]string{"bash", "scripts/deploy.sh", "--prod"}, "deploy.sh"},
		{[]string{"tools/run_test.sh", "180"}, "run_test.sh"},
		{[]string{"xcodebuild", "-scheme", "App", "test"}, "xcodebuild test"},
		{[]string{"sh", "-c", `test -z "$(gofmt -l .)" && go vet ./...`}, "go vet"},
		{[]string{"bash", "-c", "cd /x"}, "cd"},
		{[]string{"env"}, "env"},
	}
	for _, c := range cases {
		if got := programName(formatCommand(c.argv)); got != c.want {
			t.Errorf("programName(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestProgramNameReadsFlagValuesAndClusters(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"bash", "-euo", "pipefail", "-c", "go test ./..."}, "go test"},
		{[]string{"bash", "-eo", "pipefail", "-c", "bun run lint"}, "bun run lint"},
		{[]string{"pnpm", "-F", "web", "run", "build"}, "pnpm run build"},
		{[]string{"bun", "-F", "web", "run", "lint"}, "bun run lint"},
		{[]string{"xcodebuild", "-scheme", "App", "-derivedDataPath", "build", "test"}, "xcodebuild test"},
		{[]string{"xcodebuild", "-scheme", "test", "build"}, "xcodebuild build"},
		{[]string{"time", "-l", "go", "test", "./..."}, "go test"},
		{[]string{"time", "-o", "file", "go", "test", "./..."}, "go test"},
		{[]string{"env", "-iu", "FOO", "go", "test"}, "go test"},
		{[]string{"/usr/bin/time", "-ao", "file", "go", "test"}, "go test"},
		{[]string{"gtimeout", "-k", "5", "600", "go", "test"}, "go test"},
	}
	for _, c := range cases {
		if got := programName(formatCommand(c.argv)); got != c.want {
			t.Errorf("programName(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestProgramStatsGroupsAndRanksByRunTime(t *testing.T) {
	run := func(cmd, exit string, ran, waited float64) timedRun {
		return timedRun{RunRecord: RunRecord{Command: cmd, Exit: exit, RunSeconds: ran, WaitSeconds: waited}}
	}
	got := programStats([]timedRun{
		run("bunx tsc", "0", 5, 1),
		run("go test ./a", "1", 10, 2),
		run("env A=1 go test ./b", "0", 20, 3),
	})
	want := Programs{
		{Program: "go test", Runs: 2, RunSeconds: 30, WaitSeconds: 5, Nonzero: 1},
		{Program: "tsc", Runs: 1, RunSeconds: 5, WaitSeconds: 1},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
