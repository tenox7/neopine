package local

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// Lock is the lock on a mailbox file while NeoPine writes it: a dot-lock
// (FILE.lock) and a kernel lock (fcntl on Linux, flock on BSD and macOS).
// Mail delivery programs, procmail, Pine and mutt use the same locks.
type Lock struct {
	f      *os.File
	dot    string // the dot-lock NeoPine made, "" when none
	helper bool   // the dot-lock was made by dotlockfile
}

// staleLock: a dot-lock older than this is left over from a crash
// (c-client and mutt use 5 minutes too).
const staleLock = 5 * time.Minute

// LockTimeout is how long NeoPine waits for another program's lock.
var LockTimeout = 20 * time.Second

// ErrLocked: another program holds the mailbox lock.
var ErrLocked = errors.New("the mailbox is locked by another program; try again later")

// LockFile locks the mailbox file f at path for writing.
func LockFile(f *os.File, path string) (*Lock, error) { return LockFileWait(f, path, LockTimeout) }

// LockFileWait is LockFile with its own wait time.
func LockFileWait(f *os.File, path string, wait time.Duration) (*Lock, error) {
	l := &Lock{f: f}
	deadline := time.Now().Add(wait)
	if err := l.dotLock(path, deadline); err != nil {
		return nil, err
	}
	for {
		err := kernelLock(f)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, errWouldBlock) || time.Now().After(deadline) {
			l.dotUnlock()
			if errors.Is(err, errWouldBlock) {
				return nil, fmt.Errorf("%s: %w", path, ErrLocked)
			}
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Unlock drops the locks.
func (l *Lock) Unlock() {
	if l == nil {
		return
	}
	kernelUnlock(l.f)
	l.dotUnlock()
}

func (l *Lock) dotLock(path string, deadline time.Time) error {
	dot := path + ".lock"
	for {
		fd, err := os.OpenFile(dot, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(fd, "%d\n", os.Getpid())
			fd.Close()
			l.dot = dot
			return nil
		}
		switch {
		case errors.Is(err, fs.ErrExist):
			if fi, err := os.Stat(dot); err == nil && time.Since(fi.ModTime()) > staleLock {
				os.Remove(dot)
				continue
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s: %w", path, ErrLocked)
			}
			time.Sleep(200 * time.Millisecond)
		case errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS):
			// The spool folder is not ours (Debian: root:mail 2775).
			// Ask the set-group-id helper, as mutt does; without one,
			// the kernel lock must do, as in c-client.
			helper, err := exec.LookPath("dotlockfile")
			if err != nil {
				return nil
			}
			retries := int(time.Until(deadline)/(5*time.Second)) + 1
			if exec.Command(helper, "-l", "-r", strconv.Itoa(retries), dot).Run() != nil {
				return fmt.Errorf("%s: %w", path, ErrLocked)
			}
			l.dot, l.helper = dot, true
			return nil
		default:
			return nil // no dot-lock on this file system: kernel lock only
		}
	}
}

func (l *Lock) dotUnlock() {
	if l.dot == "" {
		return
	}
	if l.helper {
		if helper, err := exec.LookPath("dotlockfile"); err == nil {
			_ = exec.Command(helper, "-u", l.dot).Run()
		}
	} else {
		os.Remove(l.dot)
	}
	l.dot = ""
}
