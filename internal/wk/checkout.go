package wk

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
)

const (
	checkoutsDir  = "checkouts"
	submodulesDir = "modules"
)

func checkoutRecord(state, primary string) string {
	return filepath.Join(state, checkoutsDir, checkoutKey(primary))
}

func checkoutKey(primary string) string {
	sum := sha256.Sum256([]byte(primary))
	return fmt.Sprintf("%x", sum[:8])
}

func recordCheckout(home, name, primary string) {
	if !filepath.IsAbs(home) || !isMainCheckout(primary) {
		return
	}
	primary = canonical(primary)
	record := checkoutRecord(filepath.Join(home, name), primary)
	if b, err := os.ReadFile(record); err == nil && string(b) == primary+"\n" {
		return
	}
	_ = writeByRename(record, primary+"\n")
}

func isMainCheckout(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	_, separate := separateGitDir(dir)
	return info.IsDir() || separate
}

func separateGitDir(dir string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
	if !ok {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	linkedWorktree := exists(filepath.Join(target, "commondir"))
	return target, !isSubmoduleGitDir(target) && !linkedWorktree && exists(filepath.Join(target, "HEAD"))
}

func isSubmoduleGitDir(gitDir string) bool {
	for dir := filepath.Dir(gitDir); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == submodulesDir && exists(filepath.Join(filepath.Dir(dir), "HEAD")) {
			return true
		}
	}
	return false
}

func recordMainCheckout(git *gitx.Reader, home, name, dir, common string) {
	if primary := filepath.Dir(common); filepath.Base(common) == ".git" && isMainCheckout(primary) {
		recordCheckout(home, name, primary)
		return
	}
	if top, err := git.Run(dir, "rev-parse", "--show-toplevel"); err == nil {
		recordCheckout(home, name, top)
	}
}

func writeByRename(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".record-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, writeErr := temp.WriteString(content)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func recordedCheckouts(state string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(state, checkoutsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(state, checkoutsDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if path := strings.TrimSuffix(string(b), "\n"); filepath.IsAbs(path) {
			paths = append(paths, path)
		}
	}
	return paths, nil
}
