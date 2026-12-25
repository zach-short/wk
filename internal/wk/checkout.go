package wk

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const checkoutsDir = "checkouts"

func checkoutRecord(state, primary string) string {
	sum := sha256.Sum256([]byte(primary))
	return filepath.Join(state, checkoutsDir, fmt.Sprintf("%x", sum[:8]))
}

func recordCheckout(home, name, primary string) {
	if !filepath.IsAbs(home) || !isMainCheckout(primary) {
		return
	}
	record := checkoutRecord(filepath.Join(home, name), primary)
	if b, err := os.ReadFile(record); err == nil && string(b) == primary+"\n" {
		return
	}
	_ = writeByRename(record, primary+"\n")
}

func isMainCheckout(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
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
		if strings.HasPrefix(entry.Name(), ".") {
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
