package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zach-short/wk/internal/proctree"
)

const statxBlock = 512

// readDir counts every allocated block as private: statx does not show which blocks a reflink shares.
func readDir(dir string, _ []byte, visit func(entry)) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	for _, name := range names {
		visit(readEntry(int(f.Fd()), name))
	}
	return err
}

func readEntry(dir int, name string) entry {
	var st unix.Statx_t
	if err := unix.Statx(dir, name, unix.AT_SYMLINK_NOFOLLOW|unix.AT_NO_AUTOMOUNT, unix.STATX_BASIC_STATS, &st); err != nil {
		return entry{name: name, failed: true}
	}
	e := entry{name: name, dir: st.Mode&unix.S_IFMT == unix.S_IFDIR, newest: statxTime(st.Mtime)}
	if changed := statxTime(st.Ctime); changed.After(e.newest) {
		e.newest = changed
	}
	if e.dir {
		e.mount = st.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0
		return e
	}
	e.links, e.logical, e.alloc = int64(st.Nlink), int64(st.Size), int64(st.Blocks)*statxBlock
	e.private = e.alloc
	return e
}

func statxTime(t unix.StatxTimestamp) time.Time { return time.Unix(t.Sec, int64(t.Nsec)) }

// volumeUUID writes the kernel's 64-bit file system id in the form of a UUID. The real UUID has no
// call that works on every file system.
func volumeUUID(path string) (string, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return "", &os.PathError{Op: "statfs", Path: path, Err: err}
	}
	high, low := uint32(s.Fsid.Val[0]), uint32(s.Fsid.Val[1])
	if high == 0 && low == 0 {
		return "", fmt.Errorf("%s: its file system has no id", path)
	}
	return fmt.Sprintf("%08X-%04X-%04X-0000-000000000000", high, low>>16, low&0xffff), nil
}

func startOf(pid int) (start time.Time, ok bool) {
	p, ok := proctree.Find(pid)
	if !ok || p.Zombie {
		return time.Time{}, false
	}
	return p.Start, true
}

// parentOf is 0 when pid is gone.
func parentOf(pid int) int {
	p, _ := proctree.Find(pid)
	return p.PPID
}

func truePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func birth(path string) (ino uint64, born time.Time, err error) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_INO|unix.STATX_BTIME, &st); err != nil {
		return 0, time.Time{}, &os.PathError{Op: "statx", Path: path, Err: err}
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return 0, time.Time{}, &os.PathError{Op: "statx", Path: path, Err: errors.New("its file system keeps no birth time")}
	}
	return st.Ino, statxTime(st.Btime), nil
}
