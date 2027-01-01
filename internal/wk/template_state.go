package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/zach-short/wk/internal/gitx"
)

const (
	templatesDir        = "templates"
	sharedTemplateState = "template.json"
)

type templateState struct {
	Commit      string    `json:"commit"`
	RefreshBlob string    `json:"refresh_blob"`
	RefreshedAt time.Time `json:"refreshed_at"`
	Unfinished  bool      `json:"unfinished,omitempty"`
}

// templateStateFile belongs to one main checkout. Two checkouts with one folder name share the
// state directory, but each has a template of its own.
func templateStateFile(state, primary string) string {
	return filepath.Join(state, templatesDir, checkoutKey(primary)+".json")
}

func (e *Env) statePath() string {
	return templateStateFile(e.State, canonical(e.Repo.Primary))
}

func (e *Env) readState() (templateState, bool, error) {
	s, found, err := readTemplateState(e.statePath())
	if err != nil || found {
		return s, found, err
	}
	return e.readSharedState()
}

// readSharedState reads the one file that earlier versions of wk kept for every checkout of a
// name. It counts only when it can be about no other checkout's template.
func (e *Env) readSharedState() (templateState, bool, error) {
	s, found, err := readTemplateState(filepath.Join(e.State, sharedTemplateState))
	if err != nil || !found {
		return templateState{}, false, err
	}
	checkouts, err := recordedCheckouts(e.State)
	if err != nil {
		return templateState{}, false, err
	}
	head, err := gitx.Commit(e.TemplateDir(), "HEAD")
	if len(checkouts) > 1 || err != nil || head != s.Commit {
		return templateState{}, false, nil
	}
	return s, true, nil
}

func readTemplateState(file string) (templateState, bool, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return templateState{}, false, nil
	}
	if err != nil {
		return templateState{}, false, err
	}
	var s templateState
	if err := json.Unmarshal(data, &s); err != nil {
		return templateState{}, false, fmt.Errorf("%s: %w", file, err)
	}
	return s, true, nil
}

func (e *Env) markUnfinished() error {
	s, found, err := e.readState()
	if err != nil || !found {
		return err
	}
	s.Unfinished = true
	return e.writeState(s)
}

func (e *Env) writeState(s templateState) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := writeByRename(e.statePath(), string(data)+"\n"); err != nil {
		return err
	}
	return e.dropSharedState()
}

// dropSharedState makes an earlier version of wk, if it is installed again, refresh the template
// instead of trusting an old record of it.
func (e *Env) dropSharedState() error {
	err := os.Remove(filepath.Join(e.State, sharedTemplateState))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func lastRefresh(state, checkout string) (*time.Time, error) {
	files, err := templateStateFiles(state, checkout)
	if err != nil {
		return nil, err
	}
	var last *time.Time
	for _, file := range files {
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var s templateState
		if json.Unmarshal(data, &s) == nil && !s.RefreshedAt.IsZero() && (last == nil || s.RefreshedAt.After(*last)) {
			last = &s.RefreshedAt
		}
	}
	return last, nil
}

// templateStateFiles takes the checkout that doctor has recorded: a folder, a separate git
// directory, or nothing, which stands for every checkout of the name.
func templateStateFiles(state, checkout string) ([]string, error) {
	shared := filepath.Join(state, sharedTemplateState)
	if checkout == "" {
		own, err := filepath.Glob(filepath.Join(state, templatesDir, "*.json"))
		return append(own, shared), err
	}
	files := []string{shared, templateStateFile(state, canonical(checkout))}
	if gitDir, separate := separateGitDir(checkout); separate {
		files = append(files, templateStateFile(state, canonical(gitDir)))
	}
	return files, nil
}
