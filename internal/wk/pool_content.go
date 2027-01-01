package wk

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/zach-short/wk/internal/gitx"
)

// slotContent maps each file of a slot that its commit does not hold to a fingerprint. A slot
// records it when its post-clone commands are done, so a claim can tell what they left from
// what someone added later. Cache folders are not in it.
type slotContent map[string]string

func (e *Env) readSlotContent(slot string) (slotContent, error) {
	content, err := changedContent(slot)
	if err != nil {
		return nil, err
	}
	ignored, err := e.ignoredFiles(slot)
	maps.Copy(content, ignored)
	return content, err
}

func changedContent(slot string) (slotContent, error) {
	changed, err := changedPaths(slot)
	if err != nil {
		return nil, err
	}
	content := slotContent{}
	for _, rel := range changed {
		if content[rel], err = fingerprint(filepath.Join(slot, filepath.FromSlash(rel))); err != nil {
			return nil, err
		}
	}
	return content, nil
}

func (e *Env) ignoredFiles(slot string) (slotContent, error) {
	content := slotContent{}
	_, err := e.sortIgnored(slot, func(file, rel string, _ fs.FileMode) error {
		if e.isInCloneDir(rel) {
			return nil
		}
		var err error
		content[rel], err = fingerprint(file)
		return err
	})
	return content, err
}

// isInCloneDir matters for a clone folder with a tracked file, because git then lists the ignored
// files in it one by one.
func (e *Env) isInCloneDir(rel string) bool {
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if e.isCloneDir(dir) {
			return true
		}
	}
	return false
}

func changedPaths(wt string) ([]string, error) {
	staged, err := gitx.Staged(wt)
	if err != nil {
		return nil, err
	}
	dirty, err := gitx.DirtyPaths(wt)
	if err != nil {
		return nil, err
	}
	hidden, err := gitx.HiddenEdits(wt)
	return slices.Concat(staged, dirty, hidden), err
}

const missingFile = "missing"

func fingerprint(file string) (string, error) {
	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return missingFile, nil
	case err != nil:
		return "", err
	case info.Mode().IsRegular():
		return hashFile(file)
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(file)
		return "link to " + target, err
	}
	return info.Mode().Type().String(), nil
}

func (e *Env) refuseAddedContent(s slotEntry) error {
	copied := readCopied(s.path)
	changed, err := changedContent(s.path)
	if err != nil {
		return fmt.Errorf("its changes could not be checked: %w", err)
	}
	if err := s.refuseUnknown(changed, copied.unchanged); err != nil {
		return err
	}
	ignored, err := e.ignoredFiles(s.path)
	if err != nil {
		return fmt.Errorf("its ignored files could not be checked: %w", err)
	}
	return s.refuseUnknown(ignored, func(file, rel string) (bool, error) {
		info, err := os.Lstat(file)
		if err != nil {
			return false, err
		}
		return e.survivesRemoval(copied, file, rel, info.Mode().Type())
	})
}

// refuseUnknown asks isCopy only about a file that the slot has no record of. A slot of an
// earlier version of wk has no record at all.
func (s slotEntry) refuseUnknown(content slotContent, isCopy func(file, rel string) (bool, error)) error {
	for _, rel := range slices.Sorted(maps.Keys(content)) {
		if content[rel] == s.slot.Content[rel] {
			continue
		}
		known := false
		if content[rel] != missingFile {
			var err error
			if known, err = isCopy(filepath.Join(s.path, filepath.FromSlash(rel)), rel); err != nil {
				return err
			}
		}
		if !known {
			return fmt.Errorf("%s was added or changed in it", printable(rel))
		}
	}
	return nil
}
