package landing

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

func Predict(repo, base, tip, tree string) (result string, conflicts []string, err error) {
	out, code, err := run(repo, nil, "-c", "core.quotePath=false", "merge-tree", "--write-tree",
		"--name-only", "--merge-base="+base, tip, tree)
	if err != nil && code != 1 {
		return "", nil, err
	}
	first, rest, _ := strings.Cut(out, "\n")
	if first == "" {
		return "", nil, errors.New("git merge-tree printed no tree")
	}
	if code == 0 {
		return first, nil, nil
	}
	return first, conflictPaths(rest), nil
}

func conflictPaths(section string) []string {
	var paths []string
	for _, line := range strings.Split(section, "\n") {
		if line == "" {
			break
		}
		paths = append(paths, line)
	}
	sort.Strings(paths)
	return paths
}

func run(dir string, env []string, args ...string) (stdout string, code int, err error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_OPTIONAL_LOCKS=0"), env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		return strings.TrimRight(out.String(), "\n"), code, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimRight(out.String(), "\n"), 0, nil
}
