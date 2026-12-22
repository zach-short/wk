package landing

import (
	"errors"
	"fmt"

	"github.com/zach-short/wk/internal/gitx"
)

var (
	ErrMoved    = errors.New("the landing ref moved")
	ErrDiverged = errors.New("main and the landing ref diverged")
)

func Land(repo, ref, tip, result, message string) (string, error) {
	commit, err := gitx.Run(repo, "commit-tree", result, "-p", tip, "-m", message)
	if err != nil {
		return "", err
	}
	if _, err := gitx.Run(repo, "update-ref", ref, commit, tip); err != nil {
		if now := current(repo, ref); now != tip {
			if now == "" {
				now = "missing"
			}
			return "", fmt.Errorf("%w: %s is %s, not %s", ErrMoved, ref, now, tip)
		}
		return "", err
	}
	return commit, nil
}

func Ensure(repo, ref, main string) (string, error) {
	cur := current(repo, ref)
	switch {
	case cur == "":
		if _, err := gitx.Run(repo, "update-ref", ref, main, ""); err != nil {
			return "", err
		}
		return main, nil
	case cur == main || gitx.IsAncestor(repo, main, cur):
		return cur, nil
	case gitx.IsAncestor(repo, cur, main):
		if _, err := gitx.Run(repo, "update-ref", ref, main, cur); err != nil {
			return "", err
		}
		return main, nil
	}
	return "", fmt.Errorf("%w: main is at %s, %s is at %s", ErrDiverged, main, ref, cur)
}

func current(repo, ref string) string {
	out, err := gitx.Run(repo, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return ""
	}
	return out
}
