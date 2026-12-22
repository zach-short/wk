package disk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Size is a tree's bytes, counted three ways. Allocated counts a cloned block once for every
// clone, as du does. Private counts only blocks no clone or snapshot shares: what deleting the
// tree gives back at once. Hard-linked files are divided by their links.
type Size struct {
	Files     int64     `json:"files"`
	Dirs      int64     `json:"dirs"`
	Logical   int64     `json:"logical"`
	Allocated int64     `json:"allocated"`
	Private   int64     `json:"private"`
	Newest    time.Time `json:"newest"`
	// Mounts and Unread keep a tree from being taken for fully counted when it was not.
	Mounts int64 `json:"mounts,omitempty"`
	// Repos counts .git entries: a checkout inside build output is someone's work.
	Repos  int64 `json:"repos,omitempty"`
	Unread int64 `json:"unread,omitempty"`
}

func (s *Size) add(o Size) {
	s.Files += o.Files
	s.Dirs += o.Dirs
	s.Logical += o.Logical
	s.Allocated += o.Allocated
	s.Private += o.Private
	s.Mounts += o.Mounts
	s.Unread += o.Unread
	s.Repos += o.Repos
	if o.Newest.After(s.Newest) {
		s.Newest = o.Newest
	}
}

func (s *Size) subtract(o Size) {
	s.Files -= o.Files
	s.Dirs -= o.Dirs
	s.Logical -= o.Logical
	s.Allocated -= o.Allocated
	s.Private -= o.Private
}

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

type entry struct {
	name    string
	dir     bool
	mount   bool
	failed  bool
	links   int64
	logical int64
	alloc   int64
	private int64
	newest  time.Time
}

// Scan sizes root without following a symlink or crossing into another volume.
func Scan(root string) (Size, error) {
	fi, err := os.Lstat(root)
	if err != nil {
		return Size{}, err
	}
	if !fi.IsDir() {
		return Size{}, fmt.Errorf("%s is not a directory", root)
	}
	total := Size{Newest: fi.ModTime()}
	buf := make([]byte, 256<<10)
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		total.Dirs++
		err := readDir(dir, buf, func(e entry) {
			if e.name == ".git" {
				total.Repos++
			}
			switch {
			case e.failed:
				total.Unread++
			case e.mount:
				total.Mounts++
			case e.dir:
				stack = append(stack, filepath.Join(dir, e.name))
			default:
				total.add(e.size())
			}
			if e.newest.After(total.Newest) {
				total.Newest = e.newest
			}
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			total.Unread++
		}
	}
	return total, nil
}

func (e entry) size() Size {
	n := max(1, e.links)
	return Size{Files: 1, Logical: e.logical / n, Allocated: e.alloc / n, Private: e.private / n}
}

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
