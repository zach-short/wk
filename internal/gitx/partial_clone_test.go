package gitx

import (
	"path/filepath"
	"testing"

	"github.com/zach-short/wk/internal/testrepo"
)

func TestHeldBlobNeverFetchesFromTheRemoteOfAPartialClone(t *testing.T) {
	f := testrepo.New(t)
	f.Write(t, "docs/finding.md", "a finding\n")
	f.Commit(t, "finding")
	f.Git(t, "config", "uploadpack.allowFilter", "true")
	f.Git(t, "config", "uploadpack.allowAnySHA1InWant", "true")
	partial := filepath.Join(f.Root, "partial")
	testrepo.Git(t, f.Root, "clone", "--quiet", "--no-checkout", "--filter=blob:none", "file://"+f.Repo, partial)
	put(t, partial, "docs/finding.md", "a finding\n", 0o644)
	if held, err := new(Reader).HeldBlob(partial, "HEAD", "docs/finding.md"); err != nil || held != "" {
		t.Fatalf("HeldBlob = %q, %v; want it not held while only the remote has the blob", held, err)
	}
	blob := testrepo.Git(t, f.Repo, "rev-parse", "HEAD:docs/finding.md")
	testrepo.Git(t, partial, "cat-file", "-e", blob)
	if held, err := new(Reader).HeldBlob(partial, "HEAD", "docs/finding.md"); err != nil || held != blob {
		t.Fatalf("HeldBlob = %q, %v; want %q once the fetch that git itself made put it in the store", held, err, blob)
	}
}
