package settings

import (
	"slices"
	"testing"
)

func TestARuleWithAnOptionBeforeTheSubcommand(t *testing.T) {
	t.Parallel()
	for rule, want := range map[string][]string{
		"go -C *":                     {heavy + "go -C *", check + "go -C *"},
		"go -C:*":                     {heavy + "go -C:*", check + "go -C:*"},
		"go -C backend test ./...":    {check + "go -C backend test ./..."},
		"go -C backend vet ./...":     nil,
		"go --version":                nil,
		"bunx --bun tsc":              {check + "bunx --bun tsc"},
		"bun --cwd web run build":     {heavyTrim + "bun --cwd web run build"},
		"bun --cwd web install":       nil,
		"gofmt -l *":                  nil,
		"next -h":                     nil,
		"bun --cwd web run lint:fast": nil,
	} {
		for i := range want {
			want[i] = bash(want[i])
		}
		if got := twinsOf(bash(rule), gateTwins); !slices.Equal(got, want) {
			t.Errorf("%s: twins %q, want %q", rule, got, want)
		}
	}
}
