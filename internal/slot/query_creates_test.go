package slot

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func allFiles(t *testing.T, root string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(paths, "\n")
}

func TestStatusCreatesNothing(t *testing.T) {
	t.Parallel()
	for name, prepared := range map[string]bool{"fresh home": false, "class folder without admit.lock": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 2\n", "0")
			writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig)
			if prepared {
				testQueue(t, f.fixture, "check")
			}
			before := allFiles(t, f.home)
			if _, err := ReadStatus(f.home); err != nil {
				t.Fatal(err)
			}
			if after := allFiles(t, f.home); after != before {
				t.Fatalf("files before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}
