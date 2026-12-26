package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"
)

const (
	setAsideDirName    = "set-aside"
	setAsideRecordName = "record.json"
	setAsideRetention  = 14 * 24 * time.Hour
)

type setAsideRecord struct {
	Original        string    `json:"original"`
	SetAsideAt      time.Time `json:"set_aside_at"`
	RemovalFinished bool      `json:"removal_finished"`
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
	if !f.record.RemovalFinished {
		return f.unfinished()
	}
	return fmt.Sprintf("set aside %s to %s; wk gc --apply deletes it after %s", printable(f.record.Original), f.entry, f.deletionDate())
}

func (f setAsideFolder) unfinished() string {
	return fmt.Sprintf("kept %s: its removal did not finish, so wk never deletes it; %s is at %s", f.entry, printable(f.record.Original), f.moved())
}

func markRemovalFinished(folders []setAsideFolder) ([]setAsideFolder, error) {
	var failures []error
	for i, f := range folders {
		marked := f
		marked.record.RemovalFinished = true
		if err := writeSetAsideRecord(marked); err != nil {
			failures = append(failures, fmt.Errorf("%s could not be marked finished: %w", f.entry, err))
			continue
		}
		folders[i] = marked
	}
	return folders, errors.Join(failures...)
}

func (e *Env) setAsideDir() string { return filepath.Join(e.State, setAsideDirName) }

func (e *Env) setAsideAll(wt string, folders []string) ([]setAsideFolder, error) {
	inside, err := isInside(e.setAsideDir(), wt)
	if err != nil {
		return nil, fmt.Errorf("checking where %s is failed: %w", e.setAsideDir(), err)
	}
	if inside {
		return nil, fmt.Errorf("the state directory %s is inside the worktree, so removing it would delete what wk sets aside", e.State)
	}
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
	if err := renameExclusive(f.moved(), f.record.Original); err != nil {
		return err
	}
	if err := dropEntry(f.entry); err != nil {
		return fmt.Errorf("it is back at its original path, but its entry could not be removed: %w", err)
	}
	return nil
}

func (e *Env) listSetAside(out io.Writer) error {
	return e.eachSetAside(func(entry string, f setAsideFolder, unreadable error) error {
		_, _ = fmt.Fprintln(out, describeSetAside(entry, f, unreadable))
		return nil
	})
}

func (e *Env) expireSetAside(out io.Writer) error {
	lock, err := takeRemovalLockVia(e.limitingGitReads().git, e.Repo.Primary)
	if err != nil {
		return errors.Join(fmt.Errorf("nothing expired: %w", err), e.listSetAside(out))
	}
	defer func() { _ = lock.Release() }()
	return e.eachSetAside(func(entry string, f setAsideFolder, unreadable error) error {
		if unreadable != nil || !e.hasExpired(f) {
			_, _ = fmt.Fprintln(out, describeSetAside(entry, f, unreadable))
			return nil
		}
		if err := f.delete(); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "deleted expired set-aside %s, which held %s\n", entry, printable(f.record.Original))
		return nil
	})
}

func (e *Env) hasExpired(f setAsideFolder) bool {
	return f.record.RemovalFinished && e.clock().Sub(f.record.SetAsideAt) > setAsideRetention
}

func describeSetAside(entry string, f setAsideFolder, unreadable error) string {
	switch {
	case errors.Is(unreadable, fs.ErrNotExist):
		return fmt.Sprintf("kept %s: it has no record", entry)
	case unreadable != nil:
		return fmt.Sprintf("kept %s: its record cannot be read: %v", entry, unreadable)
	case !f.record.RemovalFinished:
		return f.unfinished()
	}
	return fmt.Sprintf("set-aside %s holds %s; wk gc --apply deletes it after %s", entry, printable(f.record.Original), f.deletionDate())
}

func (e *Env) eachSetAside(visit func(entry string, f setAsideFolder, unreadable error) error) error {
	entries, err := os.ReadDir(e.setAsideDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		entry := filepath.Join(e.setAsideDir(), d.Name())
		f, unreadable := e.readSetAside(entry)
		failures = append(failures, visit(entry, f, unreadable))
	}
	return errors.Join(failures...)
}

func (e *Env) readSetAside(entry string) (setAsideFolder, error) {
	data, err := os.ReadFile(filepath.Join(entry, setAsideRecordName))
	if err != nil {
		return setAsideFolder{}, err
	}
	f := setAsideFolder{entry: entry}
	if err := json.Unmarshal(data, &f.record); err != nil {
		return setAsideFolder{}, err
	}
	original := f.record.Original
	if !filepath.IsAbs(original) || !e.isSetAsideName(filepath.Base(original)) || filepath.Clean(original) != original || f.record.SetAsideAt.IsZero() {
		return setAsideFolder{}, errors.New("it does not name a set-aside folder and a time")
	}
	return f, nil
}

func (e *Env) isSetAsideName(name string) bool {
	return cacheDirNames[name] || slices.ContainsFunc(e.Cfg.Template.CloneDirs, func(dir string) bool { return path.Base(filepath.ToSlash(dir)) == name })
}

func (f setAsideFolder) delete() error {
	if err := os.RemoveAll(f.moved()); err != nil {
		return fmt.Errorf("delete %s: %w", f.moved(), err)
	}
	return dropEntry(f.entry)
}
