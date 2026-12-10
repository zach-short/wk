package setup

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/config"
)

// Step is one stage of wk init. Run returns what it did, in a few words.
type Step struct {
	Name string
	Run  func() (string, error)
}

// RunSteps runs the steps in order and writes one result line for each to log. It stops at the
// first that fails and names it, so a half-finished setup says where it stopped.
func RunSteps(steps []Step, log io.Writer) error {
	for _, s := range steps {
		done, err := s.Run()
		if err != nil {
			_, _ = fmt.Fprintf(log, "wk init: stopped at the %s step: %v\n", s.Name, err)
			return err
		}
		_, _ = fmt.Fprintf(log, "wk init: %s: %s\n", s.Name, done)
	}
	return nil
}

// KeepOrWrite leaves a config that loads as it is, and otherwise writes the one wk setup --yes
// writes. A config that does not load is an error, never a reason to replace it.
func KeepOrWrite(path, repo, primary string) (string, error) {
	_, found, err := config.Load(path)
	if err != nil {
		return "", err
	}
	if found {
		return "kept " + path, nil
	}
	choices := Defaults(Detect(primary))
	if err := Write(path, Render(repo, choices)); err != nil {
		return "", err
	}
	return "wrote " + path + " (" + strings.Join(Describe(choices), ", ") + ")", nil
}

// Defaults is what the wizard offers with no key pressed: every option that starts on, and
// nothing that asks for a standing change. Schedule and Warm stay false, because the rollout
// runs those as their own commands.
func Defaults(f Found) Choices {
	c := Choices{Base: defaultBase(f.Branches)}
	c.CloneDirs = taken(f.CloneDirs)
	c.CopyFiles = taken(f.CopyFiles)
	for i, o := range f.Installs {
		if o.On {
			c.Installs = append(c.Installs, f.installs[i])
		}
	}
	return c
}

// defaultBase is the integration branch. The checked-out branch of a main checkout can be a
// feature branch, and a workspace must start from the integration branch, so the current branch
// comes last.
func defaultBase(branches []string) string {
	for _, want := range []string{"main", "master"} {
		if slices.Contains(branches, want) {
			return want
		}
	}
	if len(branches) > 0 {
		return branches[0]
	}
	return "main"
}

func taken(opts []Option) []string {
	var out []string
	for _, o := range opts {
		if o.On {
			out = append(out, o.Value)
		}
	}
	return out
}

// Describe lists the choices as one line each, for a person or an agent to read back.
func Describe(c Choices) []string {
	lines := []string{"base " + c.Base}
	for _, d := range c.CloneDirs {
		lines = append(lines, "clone dir "+d)
	}
	for _, f := range c.CopyFiles {
		lines = append(lines, "copy file "+f)
	}
	for _, in := range c.Installs {
		lines = append(lines, "install "+strings.Join(in.Run, " ")+" (rebuilds on "+in.Lockfile+")")
	}
	return lines
}
