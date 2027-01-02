package landing

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

func Predict(repo, base, tip, tree string) (result string, conflicts []string, err error) {
	out, code, err := mergeTree(repo, nil, base, tip, tree)
	if err != nil && out == "" {
		if retried, retriedCode, retriedErr := mergeTreesAsCommits(repo, base, tip, tree); retried != "" {
			out, code, err = retried, retriedCode, retriedErr
		}
	}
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

func mergeTree(repo string, env []string, base, tip, theirs string) (out string, code int, err error) {
	return run(repo, env, "merge-tree", "--write-tree", "--name-only", "-z", "--merge-base="+base, tip, theirs)
}

// mergeTreesAsCommits is for git before 2.45, whose merge-tree takes commits only. The commits around
// the trees go in a folder outside the repository, because a prediction adds no commit to it.
func mergeTreesAsCommits(repo, base, tip, theirs string) (out string, code int, err error) {
	objects, err := os.MkdirTemp("", "wk-predict-")
	if err != nil {
		return "", -1, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(objects)) }()
	for _, rev := range []*string{&base, &tip, &theirs} {
		if *rev, err = asCommit(repo, objects, *rev); err != nil {
			return "", -1, err
		}
	}
	alternates := objects
	if outer := os.Getenv(alternatesEnv); outer != "" {
		alternates += string(os.PathListSeparator) + outer
	}
	return mergeTree(repo, []string{alternatesEnv + "=" + alternates}, base, tip, theirs)
}

func asCommit(repo, objects, rev string) (string, error) {
	tree, _, err := run(repo, nil, "rev-parse", "--verify", "--quiet", rev+"^{tree}")
	if err != nil || tree != rev {
		return rev, err
	}
	return writeCommit(objects, tree)
}

const alternatesEnv = "GIT_ALTERNATE_OBJECT_DIRECTORIES"

func writeCommit(objects, tree string) (id string, err error) {
	const who = "wk <wk@localhost> 0 +0000"
	body := fmt.Sprintf("tree %s\nauthor %s\ncommitter %s\n\n", tree, who, who)
	object := fmt.Appendf(nil, "commit %d\x00%s", len(body), body)
	if len(tree) == hex.EncodedLen(sha256.Size) {
		id = fmt.Sprintf("%x", sha256.Sum256(object))
	} else {
		id = fmt.Sprintf("%x", sha1.Sum(object))
	}
	var packed bytes.Buffer
	z := zlib.NewWriter(&packed)
	if _, err := z.Write(object); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(objects, id[:2], id[2:])
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return id, os.WriteFile(path, packed.Bytes(), 0o600)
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
