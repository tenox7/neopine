package local

import (
	"errors"
	"os"
	"syscall"
)

var errWouldBlock = errors.New("would block")

// kernelLock takes a POSIX write lock (fcntl), as Postfix, procmail and
// mutt do on Linux.
func kernelLock(f *os.File) error {
	lk := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0}
	err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lk)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
		return errWouldBlock
	}
	return err
}

func kernelUnlock(f *os.File) {
	lk := syscall.Flock_t{Type: syscall.F_UNLCK, Whence: 0}
	_ = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lk)
}
