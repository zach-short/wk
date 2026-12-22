package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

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

// ErrScratchMissing stops a job. Its text says what to do, because the job's owner sees only it.
var ErrScratchMissing = errors.New("the scratch volume is not there; connect the drive, or remove [scratch] from disk.toml to use the internal disk")

// Check proves that Path is on the volume the config names. A missing drive leaves an ordinary
// folder or nothing at its mount point, and a write there would fill the internal disk.
func (s Scratch) Check() error {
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

func volumeUUID(path string) (string, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return "", &os.PathError{Op: "statfs", Path: path, Err: err}
	}
	mount := unix.ByteSliceToString(s.Mntonname[:])
	p, err := unix.BytePtrFromString(mount)
	if err != nil {
		return "", err
	}
	attrs := attrList{bitmapCount: attrBitMapCount, volAttr: attrVolInfo | attrVolUUID}
	var buf struct {
		length uint32
		uuid   [16]byte
	}
	//nolint:staticcheck // SA1019: as in readDir, there is no wrapper that works without cgo.
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&buf)), unsafe.Sizeof(buf), 0, 0)
	if errno != 0 {
		return "", &os.PathError{Op: "getattrlist", Path: mount, Err: errno}
	}
	u := buf.uuid
	return fmt.Sprintf("%X-%X-%X-%X-%X", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16]), nil
}
