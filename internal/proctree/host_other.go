//go:build !darwin && !linux

package proctree

import (
	"errors"
	"syscall"
)

// System is the process table of macOS or Linux. There is none here.
type System struct{}

var errNoTable = errors.New("process ownership needs macOS or Linux")

func (System) Processes() ([]Process, error)    { return nil, errNoTable }
func (System) Environ(int) ([]string, error)    { return nil, errNoTable }
func (System) Session(int) (int, error)         { return 0, errNoTable }
func (System) Signal(int, syscall.Signal) error { return errNoTable }
