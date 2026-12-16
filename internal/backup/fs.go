package backup

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

// fsys is the backup folder. Every path is relative to it, with "/"
// between the levels. The real one (rootFS) is an os.Root: no path, also
// one with ".." or through a symbolic link, leaves the backup folder.
// Tests put a layer on top that fails.
type fsys interface {
	MkdirAll(name string) error
	// Create makes a new file for writing; it fails when the file exists.
	Create(name string) (wfile, error)
	// Append opens a file for writing at its end, and makes it when it
	// does not exist.
	Append(name string) (wfile, error)
	ReadFile(name string) ([]byte, error)
	// ReadHead reads the first n bytes of a file, or all of a shorter one.
	ReadHead(name string, n int) ([]byte, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	Lstat(name string) (fs.FileInfo, error)
	// Link gives the file a second name; it fails when that name exists.
	Link(oldname, newname string) error
	// Rename replaces newname.
	Rename(oldname, newname string) error
	Remove(name string) error
	Chtimes(name string, t time.Time) error
	// SyncDir makes new and renamed files of a directory last a power cut.
	SyncDir(name string) error
}

// wfile is a file that is written.
type wfile interface {
	Write(p []byte) (int, error)
	Sync() error
	Close() error
}

const (
	dirPerm  = 0o700 // mail is private
	filePerm = 0o600
)

type rootFS struct{ root *os.Root }

// syncFiles: files and directories are synced to the disk. The tests of
// this package turn it off (a sync takes 10 ms on some systems, and the
// tests write some 10,000 files); memFS checks the order of the syncs.
var syncFiles = true

// osFile is a file of the disk that syncs only when syncFiles says so.
type osFile struct{ *os.File }

func (f osFile) Sync() error {
	if !syncFiles {
		return nil
	}
	return f.File.Sync()
}

func wrapFile(f *os.File, err error) (wfile, error) {
	if err != nil {
		return nil, err
	}
	return osFile{f}, nil
}

func osName(name string) string { return filepath.FromSlash(name) }

func (r rootFS) MkdirAll(name string) error { return r.root.MkdirAll(osName(name), dirPerm) }

func (r rootFS) Create(name string) (wfile, error) {
	return wrapFile(r.root.OpenFile(osName(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm))
}

func (r rootFS) Append(name string) (wfile, error) {
	return wrapFile(r.root.OpenFile(osName(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm))
}

func (r rootFS) ReadFile(name string) ([]byte, error) { return r.root.ReadFile(osName(name)) }

func (r rootFS) ReadHead(name string, n int) ([]byte, error) {
	f, err := r.root.Open(osName(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:got], nil
}

func (r rootFS) ReadDir(name string) ([]fs.DirEntry, error) {
	d, err := r.root.Open(osName(name))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.ReadDir(-1)
}

func (r rootFS) Lstat(name string) (fs.FileInfo, error) { return r.root.Lstat(osName(name)) }

func (r rootFS) Link(oldname, newname string) error {
	return r.root.Link(osName(oldname), osName(newname))
}

func (r rootFS) Rename(oldname, newname string) error {
	return r.root.Rename(osName(oldname), osName(newname))
}

func (r rootFS) Remove(name string) error { return r.root.Remove(osName(name)) }

func (r rootFS) Chtimes(name string, t time.Time) error {
	return r.root.Chtimes(osName(name), t, t)
}

func (r rootFS) SyncDir(name string) error {
	if !syncFiles {
		return nil
	}
	d, err := r.root.Open(osName(name))
	if err != nil {
		return err
	}
	defer d.Close()
	// Not every system can sync a directory (Windows): then the rename
	// is as safe as that system makes it.
	_ = d.Sync()
	return nil
}

// writeNew writes data to a new file in a safe way: under a temporary
// name first, then on disk (fsync), then under its name. A reader never
// sees half a file. replace = false: the name must be free.
func writeNew(f fsys, name string, data []byte, mod time.Time, replace bool) error {
	dir := path.Dir(name)
	tmp := path.Join(dir, tmpPrefix+path.Base(name)+tmpSuffix)
	_ = f.Remove(tmp) // left by a run that was killed
	w, err := f.Create(tmp)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	if err == nil {
		err = w.Sync()
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil && !mod.IsZero() {
		_ = f.Chtimes(tmp, mod)
	}
	if err == nil {
		err = publish(f, tmp, name, replace)
	}
	if err != nil {
		_ = f.Remove(tmp)
		return err
	}
	return nil
}

// publish gives the finished file tmp its name.
func publish(f fsys, tmp, name string, replace bool) error {
	if replace {
		return f.Rename(tmp, name)
	}
	// A link fails when the name is taken: nothing is ever replaced.
	err := f.Link(tmp, name)
	if err == nil {
		_ = f.Remove(tmp)
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	// No hard links on this file system (FAT, some network shares).
	// One backup runs at a time (the lock), so the name stays free.
	if _, serr := f.Lstat(name); serr == nil {
		return fs.ErrExist
	} else if !errors.Is(serr, fs.ErrNotExist) {
		return serr
	}
	return f.Rename(tmp, name)
}

// Temporary files of the backup. A file with such a name is never mail.
const (
	tmpPrefix = ".neopine-"
	tmpSuffix = ".tmp"
)

func isTemp(name string) bool {
	return len(name) > len(tmpPrefix)+len(tmpSuffix) && name[:len(tmpPrefix)] == tmpPrefix && name[len(name)-len(tmpSuffix):] == tmpSuffix
}
