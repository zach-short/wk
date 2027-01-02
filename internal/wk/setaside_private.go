package wk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zach-short/wk/internal/gitx"
	"github.com/zach-short/wk/internal/slot"
)

const commitMessageName = "COMMIT_EDITMSG"

var ownPrivateNames = append([]string{
	admittedMarkerName, StoppedMarkerName, copiedRecordName, copySourcesName, GateTrialMarkerName, TrialMarkerName, PoolMarkerName, MarkerName, trialDepsName,
}, slot.PrivateNames...)

// privateFiles lists what neither git nor wk wrote in the private git directory of wt.
func privateFiles(git *gitx.Reader, wt string) ([]string, error) {
	files, err := git.PrivateFiles(wt)
	return slices.DeleteFunc(files, func(name string) bool {
		return slices.Contains(ownPrivateNames, name)
	}), err
}

// These change without a change of the worktree's state: a read refreshes the index, and the lock
// and the path are wk's own. The index counts by its content, and refuseLateCommit reads the logs.
var undigestedPrivateNames = []string{"index", "locked", "gitdir", "logs"}

// privateDigest is the same as long as nothing changes the private git data of wt.
func (e *Env) privateDigest(wt string) (string, error) {
	gitDir, err := e.reads().GitDir(wt)
	if err != nil {
		return "", err
	}
	index, err := e.unlimitedReads().Run(wt, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "%s\x00", index)
	err = filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filepath.Dir(p) == gitDir && slices.Contains(undigestedPrivateNames, d.Name()) {
			return skipContents(d)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		hash, err := hashFile(p)
		_, _ = fmt.Fprintf(digest, "%s\x00%s\x00", p, hash)
		return err
	})
	return hex.EncodeToString(digest.Sum(nil)), err
}

func (e *Env) refuseLatePrivateChange(f setAsideFolder) error {
	before, err := os.ReadFile(filepath.Join(f.entry, setAsideSettledName))
	if err != nil {
		return err
	}
	now, err := e.privateDigest(f.moved())
	if err != nil {
		return err
	}
	if now != strings.TrimSpace(string(before)) {
		return refuse("its private git data changed after the worktree was set aside")
	}
	return nil
}
