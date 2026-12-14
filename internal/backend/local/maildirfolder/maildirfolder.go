// Package maildirfolder makes one maildir directory (cur, new, tmp) a
// folder of the local store: inside the Pine folder collection, or as
// the inbox ($MAIL=~/Maildir/). Flags are the maildir info letters.
package maildirfolder

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	local.Register(format{})
}

type format struct{}

func (format) Name() string { return "maildir" }
func (format) Dir() bool    { return true }

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Detect: a directory with cur and new.
func (format) Detect(path string, head []byte) bool {
	return head == nil && isDir(filepath.Join(path, "cur")) && isDir(filepath.Join(path, "new"))
}

func (format) Create(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	for _, sub := range []string{"cur", "new", "tmp"} {
		if err := os.Mkdir(filepath.Join(path, sub), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes the messages and cur, new, tmp, then the directory:
// that fails while subfolders or other files stay.
func (format) Delete(path string) error {
	for _, sub := range []string{"cur", "new", "tmp"} {
		d := filepath.Join(path, sub)
		ents, err := os.ReadDir(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range ents {
			if !e.IsDir() {
				if err := os.Remove(filepath.Join(d, e.Name())); err != nil {
					return err
				}
			}
		}
		if err := os.Remove(d); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Join(path, "maildirfolder"))
	return os.Remove(path)
}

func (format) Open(path string, _ local.Options) (local.Mailbox, error) {
	if !(format{}).Detect(path, nil) {
		return nil, fmt.Errorf("%s: not a maildir", path)
	}
	return &Box{dir: path, byKey: map[string]*entry{}, byUID: map[mail.UID]*entry{}}, nil
}

// Maildir info letters, in the ASCII order the spec wants.
var letters = []struct {
	c byte
	f mail.Flag
}{
	{'D', mail.FlagDraft},
	{'F', mail.FlagFlagged},
	{'P', mail.FlagForwarded},
	{'R', mail.FlagAnswered},
	{'S', mail.FlagSeen},
	{'T', mail.FlagDeleted},
}

// key is a file name without its info part.
func key(name string) string {
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return name[:i]
	}
	return name
}

func parseFlags(name string) mail.Flags {
	fs := mail.Flags{}
	i := strings.Index(name, ":2,")
	if i < 0 {
		return fs
	}
	for _, c := range []byte(name[i+3:]) {
		for _, l := range letters {
			if l.c == c {
				fs[l.f] = true
			}
		}
	}
	return fs
}

// info is the ":2,LETTERS" part. Letters NeoPine does not know (other
// programs' keywords, lower case) stay.
func info(name string, fs mail.Flags) string {
	var keep []byte
	if i := strings.Index(name, ":2,"); i >= 0 {
		for _, c := range []byte(name[i+3:]) {
			if c < 'A' || c > 'Z' {
				keep = append(keep, c)
			}
		}
	}
	var b []byte
	for _, l := range letters {
		if fs.Has(l.f) {
			b = append(b, l.c)
		}
	}
	b = append(b, keep...)
	sort.Slice(b, func(i, j int) bool { return b[i] < b[j] })
	return ":2," + string(b)
}

type entry struct {
	uid   mail.UID
	key   string
	name  string // file name in cur
	size  int64
	mtime time.Time
}

// Box is an open maildir folder.
type Box struct {
	dir    string
	byKey  map[string]*entry
	byUID  map[mail.UID]*entry
	maxUID mail.UID

	times   [2]time.Time // of cur and new at the last scan
	scanned time.Time
}

func (b *Box) ReadOnly() bool { return false }
func (b *Box) Sync() error    { return nil }
func (b *Box) Close() error   { return nil }

func (b *Box) cur() string { return filepath.Join(b.dir, "cur") }

func dirTime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// update moves new mail into cur and rereads cur when either changed.
func (b *Box) update() error {
	t := [2]time.Time{dirTime(b.cur()), dirTime(filepath.Join(b.dir, "new"))}
	if !b.scanned.IsZero() && t == b.times && b.scanned.Sub(t[0]) > 2*time.Second && b.scanned.Sub(t[1]) > 2*time.Second {
		return nil
	}
	return b.scan()
}

func (b *Box) scan() error {
	now := time.Now()
	newDir := filepath.Join(b.dir, "new")
	if ents, err := os.ReadDir(newDir); err == nil {
		for _, e := range ents {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			_ = os.Rename(filepath.Join(newDir, e.Name()), filepath.Join(b.cur(), key(e.Name())+":2,"))
		}
	}
	ents, err := os.ReadDir(b.cur())
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var fresh []*entry
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue // renamed meanwhile
		}
		k := key(n)
		seen[k] = true
		if old := b.byKey[k]; old != nil {
			old.name = n // flags may have changed
			continue
		}
		fresh = append(fresh, &entry{key: k, name: n, size: fi.Size(), mtime: fi.ModTime()})
	}
	for k, e := range b.byKey {
		if !seen[k] {
			delete(b.byKey, k)
			delete(b.byUID, e.uid)
		}
	}
	sort.Slice(fresh, func(i, j int) bool {
		if !fresh[i].mtime.Equal(fresh[j].mtime) {
			return fresh[i].mtime.Before(fresh[j].mtime)
		}
		return fresh[i].name < fresh[j].name
	})
	for _, e := range fresh {
		b.maxUID++
		e.uid = b.maxUID
		b.byKey[e.key] = e
		b.byUID[e.uid] = e
	}
	b.times = [2]time.Time{dirTime(b.cur()), dirTime(newDir)}
	b.scanned = now
	return nil
}

// Scan returns the messages in arrival order.
func (b *Box) Scan() ([]local.Msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.byUID))
	for _, e := range b.byUID {
		out = append(out, local.Msg{UID: e.uid, Flags: parseFlags(e.name), Date: e.mtime, Size: e.size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

// file finds the current file of a message, scanning again when another
// program renamed it.
func (b *Box) file(uid mail.UID) (*entry, error) {
	e := b.byUID[uid]
	if e != nil {
		if _, err := os.Stat(filepath.Join(b.cur(), e.name)); err == nil {
			return e, nil
		}
		if err := b.scan(); err != nil {
			return nil, err
		}
		if e = b.byUID[uid]; e != nil {
			return e, nil
		}
	}
	return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
}

func (b *Box) Header(uid mail.UID) ([]byte, error) {
	e, err := b.file(uid)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(b.cur(), e.name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	br := bufio.NewReader(f)
	var out bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		out.Write(line)
		if err != nil || len(bytes.TrimRight(line, "\r\n")) == 0 {
			return out.Bytes(), nil
		}
	}
}

func (b *Box) Read(uid mail.UID) ([]byte, error) {
	e, err := b.file(uid)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(b.cur(), e.name))
}

// SetFlags renames the files to carry the new flags.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	for _, uid := range uids {
		e, err := b.file(uid)
		if err != nil {
			return err
		}
		fs := parseFlags(e.name)
		for _, f := range flags {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		n := e.key + info(e.name, fs)
		if n == e.name {
			continue
		}
		if err := os.Rename(filepath.Join(b.cur(), e.name), filepath.Join(b.cur(), n)); err != nil {
			return err
		}
		e.name = n
	}
	return nil
}

var deliveries atomic.Int64

// Append writes the message through tmp into cur.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	host, _ := os.Hostname()
	host = strings.NewReplacer("/", `\057`, ":", `\072`).Replace(host)
	now := time.Now()
	k := fmt.Sprintf("%d.M%dP%dQ%d.%s", now.Unix(), now.Nanosecond()/1000, os.Getpid(), deliveries.Add(1), host)
	if err := os.MkdirAll(filepath.Join(b.dir, "tmp"), 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(b.dir, "tmp", k)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	name := k + info("", flags)
	p := filepath.Join(b.cur(), name)
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	if !date.IsZero() {
		_ = os.Chtimes(p, now, date)
	}
	if d, err := os.Open(b.cur()); err == nil {
		_ = d.Sync()
		d.Close()
	}
	if fi, err := os.Stat(p); err == nil {
		b.maxUID++
		e := &entry{uid: b.maxUID, key: k, name: name, size: fi.Size(), mtime: fi.ModTime()}
		b.byKey[k], b.byUID[e.uid] = e, e
	}
	return nil
}

// Remove deletes message files.
func (b *Box) Remove(uids []mail.UID) error {
	for _, uid := range uids {
		e, err := b.file(uid)
		if err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(b.cur(), e.name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		delete(b.byKey, e.key)
		delete(b.byUID, e.uid)
	}
	return nil
}
