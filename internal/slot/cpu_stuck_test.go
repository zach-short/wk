package slot

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestCPUAStuckFirstWaiterDoesNotBlockAnIdleClass(t *testing.T) {
	t.Parallel()
	t.Run("impossible disk claim", func(t *testing.T) {
		t.Parallel()
		f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 2\n", "99")
		writeFile(t, filepath.Join(f.home, "disk.toml"), spaceConfig)
		writeFile(t, f.path("free"), "20000")
		s := f.spec("heavy")
		s.DiskFile = f.path("free")
		s.DiskMB = 15000
		first := start(t, s, "true")
		wantStderr(t, first, "waiting for a heavy place: 20000 MB free")
		s.DiskMB = 0
		second := start(t, s, "true")
		second.waitCode(0)
	})
	t.Run("stopped process", func(t *testing.T) {
		t.Parallel()
		f := newCPUFixture(t, checkAndHeavy, "max_busy_cores = 2\n", "99")
		_, release := f.hold("check", "h")
		first := start(t, f.spec("check"), "true")
		wantStderr(t, first, "waiting for a check place: 99.0 cores busy now")
		if err := syscall.Kill(first.pid(), syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		release()
		second := start(t, f.spec("check"), "true")
		second.waitCode(0)
		if err := syscall.Kill(first.pid(), syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		first.waitCode(0)
	})
}
