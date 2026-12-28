package slot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zach-short/wk/internal/disk"
)

func TestRunRefusesAScratchDriveItCannotUse(t *testing.T) {
	t.Parallel()
	f, _ := diskFixture(t, "90000")
	id, err := disk.VolumeUUID(f.work)
	if err != nil {
		t.Fatal(err)
	}
	drive := f.path("drive")
	if err := os.Mkdir(drive, 0o500); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig+"[scratch]\npath = \""+drive+"\"\nvolume_uuid = \""+id+"\"\n")
	s := f.diskSpec("heavy")
	s.Scratch = true
	p := start(t, s, "touch", "ran")
	p.waitCode(exitTempFail)
	if exists(f.path("ran")) || !strings.Contains(p.stderrText(), "this app cannot use it") {
		t.Fatalf("ran %v, stderr %q", exists(f.path("ran")), p.stderrText())
	}
}
