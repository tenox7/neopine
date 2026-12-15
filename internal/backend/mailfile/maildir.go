package mailfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MaildirKey is a maildir file name without its info part (":2,FLAGS").
func MaildirKey(name string) string {
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return name[:i]
	}
	return name
}

// MaildirFile is one message file in cur.
type MaildirFile struct {
	Name string
	Info fs.FileInfo
}

// MaildirScan moves the mail in dir/new to dir/cur, as a client that has
// seen it does, and lists the message files of cur, in name order. It
// never replaces a file. A message in new whose key cur has already gets
// a key of its own, and so does the second of two files in cur with one
// key: else one of them would not show. Two names of one file (a client
// stopped between link and unlink) become one.
func MaildirScan(dir string) ([]MaildirFile, error) {
	cur, newDir := filepath.Join(dir, "cur"), filepath.Join(dir, "new")
	keys := map[string]string{} // key -> name in cur
	listKeys := func() ([]fs.DirEntry, error) {
		ents, err := os.ReadDir(cur)
		if err != nil {
			return nil, err
		}
		clear(keys)
		for _, e := range ents {
			keys[MaildirKey(e.Name())] = ""
		}
		return ents, nil
	}
	if ents, err := os.ReadDir(newDir); err == nil && len(ents) > 0 {
		if _, err := listKeys(); err != nil {
			return nil, err
		}
		for _, e := range ents {
			n := e.Name()
			if e.IsDir() || strings.HasPrefix(n, ".") {
				continue
			}
			k := MaildirKey(n)
			src, dst := filepath.Join(newDir, n), filepath.Join(cur, k+":2,")
			err := Rename(src, dst)
			if errors.Is(err, fs.ErrExist) {
				if sameFile(src, dst) {
					_ = os.Remove(src)
					continue
				}
				if nn, err := renameFresh(src, cur, k, ":2,", keys); err == nil {
					k = MaildirKey(nn)
				}
			}
			keys[k] = ""
		}
	}
	ents, err := listKeys()
	if err != nil {
		return nil, err
	}
	var out []MaildirFile
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") {
			continue
		}
		k := MaildirKey(n)
		if first := keys[k]; first != "" {
			if sameFile(filepath.Join(cur, first), filepath.Join(cur, n)) {
				_ = os.Remove(filepath.Join(cur, n))
				continue
			}
			nn, err := renameFresh(filepath.Join(cur, n), cur, k, n[len(k):], keys)
			if err != nil {
				continue // left as it is
			}
			n, k = nn, MaildirKey(nn)
		}
		keys[k] = n
		fi, err := os.Stat(filepath.Join(cur, n))
		if err != nil || !fi.Mode().IsRegular() {
			continue // renamed or removed meanwhile
		}
		out = append(out, MaildirFile{n, fi})
	}
	return out, nil
}

// renameFresh renames src into dir under key.N+info, with the first N
// whose key is not in keys, and adds that key.
func renameFresh(src, dir, key, info string, keys map[string]string) (string, error) {
	for i := 1; i < 1000; i++ {
		k := fmt.Sprintf("%s.%d", key, i)
		if _, taken := keys[k]; taken {
			continue
		}
		err := Rename(src, filepath.Join(dir, k+info))
		if err == nil {
			keys[k] = ""
			return k + info, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("%s: no free name", src)
}

func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}
