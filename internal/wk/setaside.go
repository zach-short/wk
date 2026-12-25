package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	setAsideDirName    = "set-aside"
	setAsideRecordName = "record.json"
	setAsideRetention  = 14 * 24 * time.Hour
)

type setAsideRecord struct {
	Original   string    `json:"original"`
	SetAsideAt time.Time `json:"set_aside_at"`
}

type setAsideFolder struct {
	entry  string
	record setAsideRecord
}

func (f setAsideFolder) moved() string {
	return filepath.Join(f.entry, filepath.Base(f.record.Original))
}

func (f setAsideFolder) deletionDate() string {
	return f.record.SetAsideAt.Add(setAsideRetention).Format(time.DateOnly)
}

func (f setAsideFolder) notice() string {
	return fmt.Sprintf("set aside %s to %s; wk gc --apply deletes it after %s", printable(f.record.Original), f.entry, f.deletionDate())
}

func (e *Env) setAsideDir() string { return filepath.Join(e.State, setAsideDirName) }

func (e *Env) setAsideAll(wt string, folders []string) ([]setAsideFolder, error) {
	var moved []setAsideFolder
	for _, rel := range folders {
		f, err := e.setAside(filepath.Join(wt, filepath.FromSlash(rel)))
		if err != nil {
			return nil, errors.Join(fmt.Errorf("setting %s aside failed: %w", printable(rel), err), putBack(moved))
		}
		moved = append(moved, f)
	}
	return moved, nil
}

func (e *Env) setAside(original string) (setAsideFolder, error) {
	if err := os.MkdirAll(e.setAsideDir(), 0o755); err != nil {
		return setAsideFolder{}, err
	}
	entry, err := os.MkdirTemp(e.setAsideDir(), e.clock().Format("20060102-"))
	if err != nil {
		return setAsideFolder{}, err
	}
	f := setAsideFolder{entry: entry, record: setAsideRecord{Original: original, SetAsideAt: e.clock()}}
	err = writeSetAsideRecord(f)
	if err == nil {
		err = os.Rename(original, f.moved())
	}
	if err != nil {
		return setAsideFolder{}, errors.Join(err, dropEntry(entry))
	}
	return f, nil
}

func writeSetAsideRecord(f setAsideFolder) error {
	data, err := json.MarshalIndent(f.record, "", "  ")
	if err != nil {
		return err
	}
	final := filepath.Join(f.entry, setAsideRecordName)
	if err := os.WriteFile(final+".tmp", append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(final+".tmp", final)
}

func dropEntry(entry string) error {
	for _, name := range []string{setAsideRecordName + ".tmp", setAsideRecordName} {
		if err := os.Remove(filepath.Join(entry, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.Remove(entry)
}

func putBack(folders []setAsideFolder) error {
	var failures []error
	for _, f := range folders {
		if err := f.putBack(); err != nil {
			failures = append(failures, fmt.Errorf("%s was not put back and is at %s: %w", printable(f.record.Original), f.moved(), err))
		}
	}
	return errors.Join(failures...)
}

func (f setAsideFolder) putBack() error {
	switch _, err := os.Lstat(f.record.Original); {
	case err == nil:
		return errors.New("something is at its original path")
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.record.Original), 0o755); err != nil {
		return err
	}
	if err := os.Rename(f.moved(), f.record.Original); err != nil {
		return err
	}
	return dropEntry(f.entry)
}

func (e *Env) deleteExpiredSetAside() (kept []string, err error) {
	entries, err := os.ReadDir(e.setAsideDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var failures []error
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		f, err := readSetAside(filepath.Join(e.setAsideDir(), d.Name()))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			kept = append(kept, fmt.Sprintf("kept %s: its record cannot be read: %v", filepath.Join(e.setAsideDir(), d.Name()), err))
		case e.clock().Sub(f.record.SetAsideAt) > setAsideRetention:
			failures = append(failures, f.delete())
		}
	}
	return kept, errors.Join(failures...)
}

func readSetAside(entry string) (setAsideFolder, error) {
	data, err := os.ReadFile(filepath.Join(entry, setAsideRecordName))
	if err != nil {
		return setAsideFolder{}, err
	}
	f := setAsideFolder{entry: entry}
	if err := json.Unmarshal(data, &f.record); err != nil {
		return setAsideFolder{}, err
	}
	original := f.record.Original
	if !filepath.IsAbs(original) || !ambiguousCacheDirNames[filepath.Base(original)] || strings.HasSuffix(original, string(filepath.Separator)) || f.record.SetAsideAt.IsZero() {
		return setAsideFolder{}, errors.New("it does not name a set-aside folder and a time")
	}
	return f, nil
}

func (f setAsideFolder) delete() error {
	if err := os.RemoveAll(f.moved()); err != nil {
		return fmt.Errorf("delete %s: %w", f.moved(), err)
	}
	return dropEntry(f.entry)
}
