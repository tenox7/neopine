//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package mx

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
)

// flock locks the index as c-client does (flock, exclusive).
func flock(f *os.File) error {
	deadline := time.Now().Add(local.LockTimeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: %w", f.Name(), local.ErrLocked)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func funlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
