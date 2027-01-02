package disk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// FreeMB is what a job can write on path's volume now. APFS volumes share their container's free
// space, so this one number covers them all.
func FreeMB(path string) (int, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, fmt.Errorf("free space of %s: %w", path, err)
	}
	return int(s.Bavail * uint64(s.Bsize) >> 20), nil
}

// NeverFits is true for a request that the volume could not hold even when it is empty.
func (c Config) NeverFits(need int) bool {
	var s unix.Statfs_t
	if err := unix.Statfs(c.Path, &s); err != nil {
		return false
	}
	return need+c.FloorMB > int(s.Blocks*uint64(s.Bsize)>>20)
}

// ErrScratchMissing stops a job. Its text says what to do, because the job's owner sees only it.
var ErrScratchMissing = errors.New("the scratch volume is not there; connect the drive, or remove [scratch] from disk.toml to use the internal disk")

// Check proves that Path is on the volume the config names and that this process can write there.
func (s Scratch) Check() error {
	if err := s.CheckVolume(); err != nil || s.Path == "" {
		return err
	}
	return s.Probe(context.Background(), nil)
}

// CheckVolume proves only which volume Path is on, and does not open it. A missing drive leaves an
// ordinary folder or nothing at its mount point, and a write there would fill the internal disk.
func (s Scratch) CheckVolume() error {
	if s.Path == "" {
		return nil
	}
	got, err := volumeUUID(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", s.Path, ErrScratchMissing)
	}
	if err != nil {
		return err
	}
	if got != s.VolumeUUID {
		return fmt.Errorf("%s is on volume %s, not %s: %w", s.Path, got, s.VolumeUUID, ErrScratchMissing)
	}
	return nil
}

// VolumeUUID is the value scratch.volume_uuid takes.
func VolumeUUID(path string) (string, error) { return volumeUUID(path) }

// physical is truePath for a path that need not exist yet, such as the cache of a first build: the
// part that exists is resolved.
func physical(path string) string {
	if path == "" {
		return ""
	}
	path = filepath.Clean(path)
	if real, err := truePath(path); err == nil {
		return real
	}
	if dir := filepath.Dir(path); dir != path {
		return filepath.Join(physical(dir), filepath.Base(path))
	}
	return path
}
