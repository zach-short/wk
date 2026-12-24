package disk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type attrList struct {
	bitmapCount uint16
	_           uint16
	commonAttr  uint32
	volAttr     uint32
	dirAttr     uint32
	fileAttr    uint32
	forkAttr    uint32
}

// From <sys/attr.h>.
const (
	attrBitMapCount    = 5
	attrName           = 0x00000001
	attrObjType        = 0x00000008
	attrModTime        = 0x00000400
	attrChgTime        = 0x00000800
	attrError          = 0x20000000
	attrReturned       = 0x80000000
	attrVolUUID        = 0x00040000
	attrVolInfo        = 0x80000000
	attrDirMountStatus = 0x00000004
	attrFileLinks      = 0x00000001
	attrFileTotal      = 0x00000002
	attrFileAlloc      = 0x00000004
	attrExtPrivate     = 0x00000008
	optExtended        = 0x00000020
	typeDir            = 2
)

// readDir lists dir with getattrlistbulk(2), the one call that gives a file's private size.
func readDir(dir string, buf []byte, visit func(entry)) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	attrs := attrList{
		bitmapCount: attrBitMapCount,
		commonAttr:  attrReturned | attrError | attrName | attrObjType | attrModTime | attrChgTime,
		dirAttr:     attrDirMountStatus,
		fileAttr:    attrFileLinks | attrFileTotal | attrFileAlloc,
		forkAttr:    attrExtPrivate,
	}
	for {
		//nolint:staticcheck // SA1019: neither x/sys nor the standard library wraps this call, and wk builds without cgo.
		n, _, errno := unix.Syscall6(unix.SYS_GETATTRLISTBULK, f.Fd(), uintptr(unsafe.Pointer(&attrs)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), optExtended, 0)
		runtime.KeepAlive(buf)
		switch {
		case errors.Is(errno, unix.EINTR):
			continue
		case errno != 0:
			return &os.PathError{Op: "getattrlistbulk", Path: dir, Err: errno}
		case n == 0:
			return nil
		}
		rest := buf
		for range int(n) {
			size := binary.LittleEndian.Uint32(rest)
			visit(parseEntry(rest[:size]))
			rest = rest[size:]
		}
	}
}

// reader walks one packed entry; each attribute is there only when its returned bit is set.
type reader struct {
	b   []byte
	pos int
}

func (r *reader) u32() uint32 { r.pos += 4; return binary.LittleEndian.Uint32(r.b[r.pos-4:]) }
func (r *reader) i64() int64  { r.pos += 8; return int64(binary.LittleEndian.Uint64(r.b[r.pos-8:])) }

func (r *reader) time() time.Time {
	sec, nsec := r.i64(), r.i64()
	return time.Unix(sec, nsec)
}

func parseEntry(b []byte) entry {
	r := &reader{b: b, pos: 4}
	common, _, dir, file, fork := r.u32(), r.u32(), r.u32(), r.u32(), r.u32()
	var e entry
	if common&attrError != 0 {
		e.failed = r.u32() != 0
	}
	if common&attrName != 0 {
		at := r.pos
		off, n := int(int32(r.u32())), int(r.u32())
		e.name = string(b[at+off : at+off+n-1])
	}
	if e.failed {
		return e
	}
	if common&attrObjType != 0 {
		e.dir = r.u32() == typeDir
	}
	if common&attrModTime != 0 {
		e.newest = r.time()
	}
	if common&attrChgTime != 0 {
		if t := r.time(); t.After(e.newest) {
			e.newest = t
		}
	}
	if e.dir {
		e.mount = dir&attrDirMountStatus != 0 && r.u32() != 0
		return e
	}
	for _, f := range []struct {
		on  bool
		dst *int64
	}{{file&attrFileTotal != 0, &e.logical}, {file&attrFileAlloc != 0, &e.alloc}, {fork&attrExtPrivate != 0, &e.private}} {
		if f.dst == &e.logical && file&attrFileLinks != 0 {
			e.links = int64(r.u32())
		}
		if f.on {
			*f.dst = r.i64()
		}
	}
	return e
}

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

// zombie is SZOMB in <sys/proc.h>: the process has ended and only its exit status is left.
const zombie = 5

func startOf(pid int) (start time.Time, ok bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(kp.Proc.P_pid) != pid || kp.Proc.P_stat == zombie {
		return time.Time{}, false
	}
	tv := kp.Proc.P_starttime
	return time.Unix(tv.Sec, int64(tv.Usec)*1000), true
}

// parentOf is 0 when pid is gone.
func parentOf(pid int) int {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(kp.Proc.P_pid) != pid {
		return 0
	}
	return int(kp.Eproc.Ppid)
}

// truePath resolves every symlink and gives each name in the letter case the disk has, which is
// how lsof prints it. filepath.EvalSymlinks keeps the case it was given.
func truePath(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = unix.Close(fd) }()
	var buf [unix.PathMax]byte
	//nolint:staticcheck // SA1019: x/sys has no wrapper for F_GETPATH.
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", &os.PathError{Op: "getpath", Path: path, Err: errno}
	}
	return unix.ByteSliceToString(buf[:]), nil
}

// birth tells a folder from a later one at its path. The device number would not do: macOS can give
// a volume another one at the next start.
func birth(path string) (ino uint64, born time.Time, err error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, time.Time{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	return st.Ino, time.Unix(st.Btim.Unix()), nil
}
