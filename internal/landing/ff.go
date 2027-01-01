package landing

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
)

// The paths of one git call: together they must stay under the limit of macOS for arguments, 1 MiB.
const pathsPerCall = 500

func Blockers(primary, branch, to string) ([]string, error) {
	changed, err := gitx.Run(primary, "diff", "--name-only", "--no-renames", "-z", "refs/heads/"+branch, to)
	if err != nil {
		return nil, err
	}
	dirty, err := gitx.DirtyPaths(primary)
	if err != nil {
		return nil, err
	}
	isDirty := map[string]bool{}
	for _, p := range dirty {
		isDirty[p] = true
	}
	var blockers []string
	for _, p := range strings.Split(changed, "\x00") {
		if p != "" && isDirty[p] {
			blockers = append(blockers, p)
		}
	}
	untracked, err := untrackedInTheWay(primary, branch, to)
	if err != nil {
		return nil, err
	}
	for _, p := range untracked {
		if !slices.Contains(blockers, p) {
			blockers = append(blockers, p)
		}
	}
	return blockers, nil
}

// gitx.DirtyPaths leaves out the files that git ignores. A tracked path can be present under an added
// name too: on a disk that ignores the case of a name, and when a folder becomes a file.
func untrackedInTheWay(primary, branch, to string) ([]string, error) {
	added, err := gitx.Run(primary, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", "refs/heads/"+branch, to)
	if err != nil {
		return nil, err
	}
	var inTheWay []string
	for _, p := range strings.Split(added, "\x00") {
		if p != "" && present(primary, p) {
			inTheWay = append(inTheWay, p)
		}
	}
	var untracked []string
	for paths := range slices.Chunk(inTheWay, pathsPerCall) {
		found, err := gitx.Run(primary, append([]string{"--literal-pathspecs", "ls-files", "--others", "-z", "--"}, paths...)...)
		if err != nil {
			return nil, err
		}
		for _, p := range strings.Split(found, "\x00") {
			if p != "" {
				untracked = append(untracked, p)
			}
		}
	}
	return untracked, nil
}

func present(primary, rel string) bool {
	_, err := os.Lstat(onDisk(primary, rel))
	return err == nil
}

func FastForward(primary, branch, to, expect string) ([]string, error) {
	now, err := gitx.Run(primary, "rev-parse", "--verify", to+"^{commit}")
	if err != nil {
		return nil, err
	}
	if now != expect {
		return nil, fmt.Errorf("%s is at %s, not the expected %s; run the dry run again and read it", to, now, expect)
	}
	if err := checkedOut(primary, branch); err != nil {
		return nil, err
	}
	blockers, err := Blockers(primary, branch, expect)
	if err != nil {
		return nil, err
	}
	if len(blockers) > 0 {
		return blockers, fmt.Errorf("%d dirty paths in %s block the fast-forward of %s; their owner commits them first", len(blockers), primary, branch)
	}
	if _, err := gitx.Run(primary, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", expect); err != nil {
		return nil, err
	}
	got, err := gitx.Run(primary, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return nil, err
	}
	if got != expect {
		return nil, fmt.Errorf("%s moved to %s, not %s; stop and look before anything else runs", branch, got, expect)
	}
	return nil, nil
}

func checkedOut(primary, branch string) error {
	head, err := gitx.Run(primary, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || head != branch {
		return fmt.Errorf("%s has %q checked out, not %s, and the fast-forward moves what is checked out", primary, head, branch)
	}
	return nil
}

func Push(primary, remote, branch string) error {
	_, err := gitx.Run(primary, "push", remote, branch)
	return err
}
