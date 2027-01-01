package wk

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/changeset"
	"github.com/zach-short/wk/internal/gitx"
)

// Submit builds the working tree of the workspace holding dir into a changeset, appends it to
// the queue as submitted and prints its id, the only line on stdout (option O). The row comes
// from the workspace's P2 claim unless row is given; with neither the message has no prefix.
// review is the reference landing.require_review asks for. The caller starts the worker.
func (e *Env) Submit(dir, message, row, review string, out io.Writer) error {
	if message == "" {
		return errors.New("wk submit needs -m with a message")
	}
	root, err := e.workspaceOnly(dir)
	if err != nil {
		return err
	}
	if !e.Cfg.Landing.Enabled {
		return fmt.Errorf("landing.enabled is false in %s; nothing lands in this repository", e.configPath())
	}
	tip, err := e.landingTip()
	if err != nil {
		return err
	}
	base, err := changeset.Base(root, tip)
	if err != nil {
		return err
	}
	if err := e.sayIncluded(root); err != nil {
		return err
	}
	tree, err := changeset.Tree(root)
	if err != nil {
		return err
	}
	if row == "" {
		row = e.claimedRow(root)
	}
	now := e.clock()
	rec := changeset.Record{
		ID: changeset.NewID(tree, base, now), State: changeset.Submitted, Tree: tree, Base: base,
		Message: subject(row, message), Row: row, Workspace: root, Review: review, At: now,
	}
	if err := e.queue().Append(rec); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, rec.ID)
	return nil
}

func subject(row, message string) string {
	if row == "" {
		return strings.ToLower(message)
	}
	return strings.ToLower("row " + row + ": " + message)
}

func (e *Env) sayIncluded(root string) error {
	paths, err := gitx.DirtyPaths(root)
	if err != nil {
		return err
	}
	closed, err := gitx.ClosedFolders(root)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if slices.Contains(closed, p) {
			e.say("leaves out %s, because git cannot open it", p)
		} else {
			e.say("includes %s", p)
		}
	}
	if len(paths) == len(closed) {
		e.say("the working tree equals HEAD; the changeset carries no change of its own")
	}
	return nil
}

func (e *Env) claimedRow(root string) string {
	f, err := loadLeases(e.State)
	if err != nil {
		e.say("no row prefix: %v", err)
		return ""
	}
	if row := f.Workspaces[root].Row; row != noneRow {
		return row
	}
	return ""
}

func (e *Env) workspaceOnly(dir string) (string, error) {
	root, err := workspaceRoot(dir)
	if err != nil {
		return "", err
	}
	if root == canonical(e.Repo.Primary) {
		return "", fmt.Errorf("%s is the main checkout, which is reserved for landing; work in a wk new workspace", root)
	}
	return root, nil
}

func (e *Env) configPath() string {
	return filepath.Join(e.home, e.Repo.Name+".toml")
}
