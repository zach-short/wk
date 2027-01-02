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
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/gitx"
)

const (
	setAsideDirName      = "set-aside"
	setAsideRecordName   = "record.json"
	setAsideWorktreeName = "worktree"
	setAsideSettledName  = "settled"
	setAsideBranchLog    = "branch-log"
	setAsideRetention    = 14 * 24 * time.Hour
	deletingPrefix       = "deleting-"
)

var setAsideID = regexp.MustCompile(`^[0-9]{8}-[0-9]+$`)

// setAsideRecord describes one entry. Versions of wk up to 0.8.0 set single folders aside and
// delete an entry whose Original names a cache folder after 14 days, so an entry that holds a
// worktree or a branch leaves Original empty: those versions then keep it.
type setAsideRecord struct {
	Original        string    `json:"original,omitempty"`
	SetAsideAt      time.Time `json:"set_aside_at"`
	RemovalFinished bool      `json:"removal_finished"`

	Worktree  string       `json:"worktree,omitempty"`
	Head      string       `json:"head,omitempty"`
	Branch    string       `json:"branch,omitempty"`
	BranchTip string       `json:"branch_tip,omitempty"`
	Settings  []gitSetting `json:"settings,omitempty"`
	Deleting  bool         `json:"deleting,omitempty"`
}

type gitSetting struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type setAsideFolder struct {
	entry  string
	record setAsideRecord
}

func (f setAsideFolder) id() string {
	return strings.TrimPrefix(filepath.Base(f.entry), deletingPrefix)
}

func (f setAsideFolder) holdsWorktree() bool { return f.record.Worktree != "" }

func (f setAsideFolder) holdsFolder() bool { return f.record.Original != "" }

// source is what the entry holds, as its owner knew it.
func (f setAsideFolder) source() string {
	switch {
	case f.holdsWorktree():
		return f.record.Worktree
	case f.holdsFolder():
		return f.record.Original
	}
	return "branch " + f.record.Branch
}

func (f setAsideFolder) moved() string {
	if f.holdsWorktree() {
		return filepath.Join(f.entry, setAsideWorktreeName, filepath.Base(f.record.Worktree))
	}
	return filepath.Join(f.entry, filepath.Base(f.record.Original))
}

func (f setAsideFolder) keptUntil() string {
	return f.record.SetAsideAt.Add(setAsideRetention).Format(time.DateOnly)
}

func (f setAsideFolder) notice() string {
	if !f.record.RemovalFinished {
		return f.unfinished()
	}
	return fmt.Sprintf("set aside %s to %s; wk gc restore %s brings it back", printable(f.source()), f.entry, f.id())
}

func (f setAsideFolder) unfinished() string {
	return fmt.Sprintf("kept %s: its removal did not finish, so wk never deletes it; %s is at %s", f.entry, printable(f.source()), f.moved())
}

func (e *Env) setAsideDir() string { return filepath.Join(e.State, setAsideDirName) }

func (e *Env) newEntry(record setAsideRecord) (setAsideFolder, error) {
	if err := os.MkdirAll(e.setAsideDir(), 0o755); err != nil {
		return setAsideFolder{}, err
	}
	record.SetAsideAt = e.clock()
	entry, err := os.MkdirTemp(e.setAsideDir(), record.SetAsideAt.Format("20060102-"))
	if err != nil {
		return setAsideFolder{}, err
	}
	f := setAsideFolder{entry: entry, record: record}
	if err := writeSetAsideRecord(f); err != nil {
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

// dropEntry fails when the entry still holds something besides the files that describe it.
func dropEntry(entry string) error {
	for _, name := range []string{setAsideWorktreeName, setAsideBranchLog, setAsideSettledName, setAsideRecordName + ".tmp"} {
		if err := os.Remove(filepath.Join(entry, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	entries, err := os.ReadDir(entry)
	if err != nil {
		return err
	}
	for _, left := range entries {
		if left.Name() != setAsideRecordName {
			return fmt.Errorf("%s still holds %s", entry, printable(left.Name()))
		}
	}
	if err := os.Remove(filepath.Join(entry, setAsideRecordName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Remove(entry)
}

func (f setAsideFolder) putFolderBack() error {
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
		_, _ = fmt.Fprintln(out, e.describeSetAside(entry, f, unreadable))
		return nil
	})
}

func (e *Env) hasExpired(f setAsideFolder) bool {
	return f.record.RemovalFinished && e.clock().Sub(f.record.SetAsideAt) > setAsideRetention
}

func (e *Env) describeSetAside(entry string, f setAsideFolder, unreadable error) string {
	switch {
	case errors.Is(unreadable, fs.ErrNotExist):
		return fmt.Sprintf("kept %s: it has no record", entry)
	case unreadable != nil:
		return fmt.Sprintf("kept %s: its record cannot be read: %v", entry, unreadable)
	case !f.record.RemovalFinished:
		return f.unfinished()
	case e.hasExpired(f):
		return fmt.Sprintf("set-aside %s holds %s and has expired; wk gc discard %s deletes it", entry, printable(f.source()), f.id())
	}
	return fmt.Sprintf("set-aside %s holds %s, and expires after %s", entry, printable(f.source()), f.keptUntil())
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
	if f.record.SetAsideAt.IsZero() || !e.namesItsSource(f) {
		return setAsideFolder{}, errors.New("it does not name what was set aside and a time")
	}
	return f, nil
}

func (e *Env) namesItsSource(f setAsideFolder) bool {
	r := f.record
	switch {
	case f.holdsWorktree():
		return !f.holdsFolder() && setAsideID.MatchString(f.id()) && isCleanAbs(r.Worktree) && objectName.MatchString(r.Head)
	case f.holdsFolder():
		return r.Branch == "" && isCleanAbs(r.Original) && e.isSetAsideName(filepath.Base(r.Original))
	}
	return setAsideID.MatchString(f.id()) && r.Branch != "" && objectName.MatchString(r.BranchTip)
}

var objectName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func isCleanAbs(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && filepath.Dir(p) != p
}

func (e *Env) isSetAsideName(name string) bool {
	return cacheDirNames[name] || slices.ContainsFunc(e.Cfg.Template.CloneDirs, func(dir string) bool { return path.Base(filepath.ToSlash(dir)) == name })
}

func (e *Env) isSetAsideWorktree(w gitx.Worktree) bool {
	rel, err := filepath.Rel(physical(e.setAsideDir()), physical(w.Path))
	return err == nil && filepath.IsLocal(rel)
}
