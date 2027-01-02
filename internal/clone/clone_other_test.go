//go:build !darwin

package clone

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirRefusesAndCopiesNothing(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Dir(src, dst); err == nil {
		t.Fatal("a system without clonefile(2) made a clone")
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("the refusal left %s behind: %v", dst, err)
	}
}
