package landing

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
)

func Predict(repo, base, tip, tree string) (result string, conflicts []string, err error) {
	out, code, err := run(repo, nil, "merge-tree", "--write-tree", "--name-only", "-z",
		"--merge-base="+base, tip, tree)
	if err != nil && code != 1 {
		return "", nil, err
	}
	first, rest, _ := strings.Cut(out, "\x00")
	if first == "" {
		return "", nil, errors.New("git merge-tree printed no tree")
	}
	if code == 0 {
		return first, nil, nil
	}
	if conflicts = conflictPaths(rest); len(conflicts) == 0 {
		conflicts = messagePaths(rest)
	}
	if len(conflicts) == 0 {
		return "", nil, errors.New("git merge-tree found a conflict and named no path")
	}
	return first, conflicts, nil
}

// Some conflicts, such as a directory rename that git cannot place, leave no conflicted file and
// are only in the messages: a count of paths, the paths, a type and a text, each ended by NUL.
func messagePaths(section string) []string {
	_, messages, _ := strings.Cut("\x00"+section, "\x00\x00")
	fields := strings.Split(messages, "\x00")
	named := map[string]bool{}
	for len(fields) > 0 {
		n, err := strconv.Atoi(fields[0])
		if err != nil || n < 0 || len(fields) < n+3 {
			break
		}
		if strings.HasPrefix(fields[n+1], "CONFLICT") {
			for _, p := range fields[1 : n+1] {
				named[p] = true
			}
		}
		fields = fields[n+3:]
	}
	return slices.Sorted(maps.Keys(named))
}

func conflictPaths(section string) []string {
	var paths []string
	for _, name := range strings.Split(section, "\x00") {
		if name == "" {
			break
		}
		paths = append(paths, name)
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
