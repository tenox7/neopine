//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package local

import (
	"errors"
	"os"
)

var errWouldBlock = errors.New("would block")

// No kernel lock here (Windows): the dot-lock must do.
func kernelLock(*os.File) error { return nil }
func kernelUnlock(*os.File)     {}
