//go:build !darwin

package proctree

import (
	"errors"
	"syscall"
)

// System is the Mac's own process table. There is none here.
type System struct{}

var errNoTable = errors.New("process ownership needs macOS")

func (System) Processes() ([]Process, error)    { return nil, errNoTable }
func (System) Environ(int) ([]string, error)    { return nil, errNoTable }
func (System) Session(int) (int, error)         { return 0, errNoTable }
func (System) Signal(int, syscall.Signal) error { return errNoTable }
