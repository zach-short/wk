package clone

import "golang.org/x/sys/unix"

func Dir(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}
