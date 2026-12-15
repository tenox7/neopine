package local

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Rewrite replaces the bytes of the mailbox file f (named path) from
// offset off to its end with what write writes, the way mutt does it:
//
//  1. write the new bytes to a file in tempDir and sync it to disk,
//  2. copy them into f at off, cut f to its new size, sync f.
//
// The file keeps its owner, mode and inode, so this works in a mail
// spool folder where NeoPine cannot make files. write may read f (the old
// bytes) while it runs. When step 2 fails, the copy from step 1 stays and
// the error names it: no mail is lost. The caller holds the lock.
func Rewrite(f *os.File, path string, off int64, tempDir string, write func(w io.Writer) error) (int64, error) {
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return 0, err
	}
	// The name says which mailbox and where: when NeoPine is killed
	// while it copies the text back, this file has the whole new text.
	name := safeName(path)
	if len(name) > 100 {
		name = name[len(name)-100:]
	}
	tmp, err := os.CreateTemp(tempDir, fmt.Sprintf("%s.from-byte-%d.rewrite-*", name, off))
	if err != nil {
		return 0, err
	}
	keep := false
	defer func() {
		tmp.Close()
		if !keep {
			os.Remove(tmp.Name())
		}
	}()
	bw := bufio.NewWriterSize(tmp, 256<<10)
	if err := write(bw); err != nil {
		return 0, err
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		return 0, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	// From here on, f changes: keep the copy when anything fails.
	fail := func(err error) (int64, error) {
		keep = true
		saved := filepath.Join(tempDir, fmt.Sprintf("%s.from-byte-%d.saved", safeName(path), off))
		if os.Rename(tmp.Name(), saved) != nil {
			saved = tmp.Name()
		}
		return 0, fmt.Errorf("writing %s failed: %v. NeoPine saved the new text of the mailbox from byte %d on in %s", path, err, off, saved)
	}
	if _, err := io.Copy(io.NewOffsetWriter(f, off), tmp); err != nil {
		return fail(err)
	}
	if err := f.Truncate(off + size); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	return off + size, nil
}

func safeName(p string) string {
	return strings.Trim(strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(p), "_")
}
