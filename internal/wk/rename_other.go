//go:build !darwin && !linux

package wk

import "errors"

func renameExclusive(string, string) error {
	return errors.New("wk moves a set-aside folder back only on macOS and Linux")
}
