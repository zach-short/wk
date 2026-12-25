package wk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
)

const copiedRecordName = "wk-copied"

type copiedFiles map[string]string

func copiedKey(rel string) string { return path.Clean(filepath.ToSlash(rel)) }

func readCopied(wt string) copiedFiles {
	copied := copiedFiles{}
	gd, err := privateGitDir(wt)
	if err != nil {
		return copied
	}
	data, err := os.ReadFile(filepath.Join(gd, copiedRecordName))
	if err != nil || json.Unmarshal(data, &copied) != nil || copied == nil {
		return copiedFiles{}
	}
	return copied
}

func writeCopied(wt string, copied copiedFiles) error {
	gd, err := privateGitDir(wt)
	if err != nil {
		return err
	}
	data, err := json.Marshal(copied)
	if err != nil {
		return err
	}
	record := filepath.Join(gd, copiedRecordName)
	if err := os.WriteFile(record+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(record+".tmp", record)
}

func (c copiedFiles) unchanged(file, rel string) (bool, error) {
	want, ok := c[rel]
	if !ok {
		return false, nil
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	got, err := hashFile(file)
	return got == want, err
}

func hashFile(file string) (sum string, err error) {
	in, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	hash := sha256.New()
	if _, err := io.Copy(hash, in); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
