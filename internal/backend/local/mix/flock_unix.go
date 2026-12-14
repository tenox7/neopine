//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package mix

import (
	"errors"
	"os"
	"syscall"
)

// flock takes a lock on f without waiting: shared or exclusive. MIX
// locks its files with flock, as c-client does on every system.
func flock(f *os.File, exclusive bool) (bool, error) {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func funlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
