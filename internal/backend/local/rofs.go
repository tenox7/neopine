//go:build !plan9

package local

import (
	"errors"
	"syscall"
)

// isReadOnlyFS: the dot-lock cannot be made, the file system is read-only.
func isReadOnlyFS(err error) bool { return errors.Is(err, syscall.EROFS) }
