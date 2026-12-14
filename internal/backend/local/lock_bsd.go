//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package local

import (
	"errors"
	"os"
	"syscall"
)

var errWouldBlock = errors.New("would block")

// kernelLock takes flock, as mail delivery and c-client do on BSD and
// macOS. (There flock and fcntl locks can block each other, so NeoPine
// takes only one.)
func kernelLock(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errWouldBlock
	}
	return err
}

func kernelUnlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
