package wk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zach-short/wk/internal/gitx"
)

// refuseClaim keeps a ready slot that holds work, because a claim gives every file in the slot to
// another session.
func (e *Env) refuseClaim(s slotEntry, commit string) error {
	if s.branch != "" {
		return errors.New("it is on branch " + s.branch)
	}
	if err := e.refuseOverwrite(s, commit); err != nil {
		return err
	}
	return e.refuseAddedContent(s)
}

// refuseOverwrite also looks in the cache folders, which refuseAddedContent skips: the claim's
// copies or its checkout of commit would replace a file there. Git overwrites an ignored file
// without a refusal.
func (e *Env) refuseOverwrite(s slotEntry, commit string) error {
	written, err := e.writtenByClaim(s, commit)
	if err != nil {
		return err
	}
	copied := readCopied(s.path)
	for _, rel := range written {
		file := filepath.Join(s.path, filepath.FromSlash(rel))
		info, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if e.isCacheFile(rel, fs.FileInfoToDirEntry(info)) {
			continue
		}
		safe, err := e.survivesRemoval(copied, file, rel, info.Mode().Type())
		if err != nil {
			return err
		}
		if !safe {
			return fmt.Errorf("a claim would overwrite %s", printable(rel))
		}
	}
	return nil
}

func (e *Env) writtenByClaim(s slotEntry, commit string) ([]string, error) {
	var written []string
	for _, rel := range e.Cfg.Template.CopyFiles {
		if _, err := os.Stat(e.inPrimary(rel)); err == nil {
			written = append(written, copiedKey(rel))
		}
	}
	if commit == s.slot.Commit {
		return written, nil
	}
	added, err := gitx.Added(e.Repo.Primary, s.slot.Commit, commit)
	return append(written, added...), err
}
