package wk

import (
	"path/filepath"

	"github.com/zach-short/wk/internal/config"
	"github.com/zach-short/wk/internal/gitx"
)

func TrimAllowed(home, dir string) bool {
	top, err := gitx.Run(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	repo, err := gitx.Resolve(dir)
	if err == nil {
		recordMainCheckout(nil, home, repo.Name, dir, repo.CommonDir)
	}
	if err != nil || physical(top) == physical(repo.Primary) || ownedByWK(top) {
		return false
	}
	cfg, _, err := config.Load(filepath.Join(home, repo.Name+".toml"))
	return err == nil && physical(top) != physical(filepath.Join(repo.Primary, filepath.FromSlash(cfg.Template.Path)))
}

func ownedByWK(top string) bool {
	gd, err := privateGitDir(top)
	return err != nil || exists(filepath.Join(gd, MarkerName)) || exists(filepath.Join(gd, PoolMarkerName))
}
