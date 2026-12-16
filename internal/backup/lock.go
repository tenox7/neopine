package backup

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// ErrLocked: another backup writes to the same folder.
var ErrLocked = errors.New("another backup is running in this folder")

var (
	dirMu    sync.Mutex
	dirLocks = map[string]bool{} // backup folders this program writes to now
)

// dirLock is the lock on a backup folder: one backup writes at a time.
type dirLock struct {
	key string
	f   *os.File
}

// lockDir locks the backup folder dir (it exists).
func lockDir(root *os.Root, dir string) (*dirLock, error) {
	key, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(key); err == nil {
		key = real
	}
	dirMu.Lock()
	defer dirMu.Unlock()
	if dirLocks[key] {
		return nil, ErrLocked
	}
	f, err := root.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, err
	}
	ok, err := lockFile(f)
	if err != nil || !ok {
		f.Close()
		if err == nil {
			err = ErrLocked
		}
		return nil, err
	}
	dirLocks[key] = true
	return &dirLock{key: key, f: f}, nil
}

func (l *dirLock) unlock() {
	if l == nil {
		return
	}
	unlockFile(l.f)
	l.f.Close()
	dirMu.Lock()
	delete(dirLocks, l.key)
	dirMu.Unlock()
}
