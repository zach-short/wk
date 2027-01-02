//go:build !linux

package testrepo

import "os"

func obeyFileModes() {}

func IgnoresFileModes() bool { return os.Geteuid() == 0 }
