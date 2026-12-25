package setup

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/config"
)

type Step struct {
	Name string
	Run  func() (string, error)
}

func RunSteps(command string, steps []Step, log io.Writer) error {
	for _, s := range steps {
		done, err := s.Run()
		if err != nil {
			_, _ = fmt.Fprintf(log, "wk %s: stopped at the %s step: %v\n", command, s.Name, err)
			return err
		}
		_, _ = fmt.Fprintf(log, "wk %s: %s: %s\n", command, s.Name, done)
	}
	return nil
}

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
