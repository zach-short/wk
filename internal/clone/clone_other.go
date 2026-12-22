//go:build !darwin

package clone

import "errors"

func Dir(_, _ string) error {
	return errors.New("wk needs clonefile(2), which only macOS on APFS has")
}
