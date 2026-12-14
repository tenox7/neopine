// Package mx is c-client's MX format: a directory with one numbered file
// per message (the number is its IMAP UID) and a .mxindex file with the
// UID validity, the last UID, the keywords and the flags of each message.
package mx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	local.Register(format{})
}

const indexName = ".mxindex"

type format struct{}

func (format) Name() string { return "mx" }
func (format) Dir() bool    { return true }

// Detect: a directory with a .mxindex file.
func (format) Detect(path string, head []byte) bool {
	if head != nil {
		return false
	}
	fi, err := os.Stat(filepath.Join(path, indexName))
	return err == nil && fi.Mode().IsRegular()
}

// Create makes the directory and its index.
func (format) Create(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	ix := &index{validity: uint32(time.Now().Unix()), recs: map[uint32]rec{}}
	return writeNew(filepath.Join(path, indexName), ix.bytes(nil))
}

// Delete removes the messages and the index, then the directory: that
// fails while subfolders or other files stay.
func (format) Delete(path string) error {
	ents, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if n := e.Name(); !e.IsDir() && (local.IsDigits(n) || n == indexName) {
			if err := os.Remove(filepath.Join(path, n)); err != nil {
				return err
			}
		}
	}
	return os.Remove(path)
}

func (format) Open(path string, _ local.Options) (local.Mailbox, error) {
	if !(format{}).Detect(path, nil) {
		return nil, fmt.Errorf("%s: no %s", path, indexName)
	}
	return &Box{dir: path, byNum: map[uint32]*entry{}, byUID: map[mail.UID]*entry{}}, nil
}

func writeNew(p string, data []byte) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// --- the index ---

type rec struct {
	user uint32 // keyword bits
	sys  uint   // c-client system flag bits
}

type index struct {
	validity, last uint32
	keywords       []string
	recs           map[uint32]rec
}

func hexNum(s string) (uint64, string) {
	i := 0
	for i < len(s) && strings.IndexByte("0123456789abcdefABCDEF", s[i]) >= 0 {
		i++
	}
	n, _ := strconv.ParseUint(s[:i], 16, 64)
	return n, s[i:]
}

// parseIndex reads the index as c-client's mx_lockindex does. At a bad
// record it stops, keeping what it read.
func parseIndex(data []byte) *index {
	ix := &index{recs: map[uint32]rec{}}
	s := string(data)
	for len(s) > 0 {
		var n uint64
		switch s[0] {
		case 'V':
			n, s = hexNum(s[1:])
			ix.validity = uint32(n)
		case 'L':
			n, s = hexNum(s[1:])
			ix.last = uint32(n)
		case 'K':
			kw, rest, ok := strings.Cut(s[1:], "\n")
			if !ok {
				return ix
			}
			ix.keywords = append(ix.keywords, kw)
			s = rest
		case 'M':
			uid, rest := hexNum(s[1:])
			if !strings.HasPrefix(rest, ";") {
				return ix
			}
			uf, rest := hexNum(rest[1:])
			if !strings.HasPrefix(rest, ".") {
				return ix
			}
			sf, rest := hexNum(rest[1:])
			ix.recs[uint32(uid)] = rec{user: uint32(uf), sys: uint(sf)}
			s = rest
		default:
			return ix
		}
	}
	return ix
}

// bytes writes the index the way c-client's mx_unlockindex does, with a
// record for each message in nums.
func (ix *index) bytes(nums []uint32) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "V%08xL%08x", ix.validity, ix.last)
	for _, k := range ix.keywords {
		b.WriteString("K" + k + "\n")
	}
	for _, n := range nums {
		r := ix.recs[n]
		fmt.Fprintf(&b, "M%08x;%08x.%04x", n, r.user, r.sys&^local.FOld&0xffff)
	}
	return []byte(b.String())
}

func (ix *index) flags(n uint32) mail.Flags {
	r := ix.recs[n]
	fs := local.FromSysFlags(r.sys)
	local.AddUserFlags(fs, r.user, ix.keywords)
	return fs
}

func (ix *index) setFlags(n uint32, fs mail.Flags) {
	ix.recs[n] = rec{user: local.UserFlags(fs, &ix.keywords), sys: local.SysFlags(fs)}
}

// --- the mailbox ---

type entry struct {
	uid   mail.UID
	num   uint32
	size  int64
	mtime time.Time
}

// Box is an open MX mailbox.
type Box struct {
	dir    string
	byNum  map[uint32]*entry
	byUID  map[mail.UID]*entry
	maxUID mail.UID
	ix     *index

	ixKey   string
	dirTime time.Time
	scanned time.Time
}

func (b *Box) ixPath() string { return filepath.Join(b.dir, indexName) }

func (b *Box) ReadOnly() bool { return false }
func (b *Box) Sync() error    { return nil }
func (b *Box) Close() error   { return nil }

func statKey(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

func (b *Box) update() error {
	if k := statKey(b.ixPath()); b.ix == nil || k != b.ixKey {
		data, err := os.ReadFile(b.ixPath())
		if err != nil {
			return err
		}
		b.ix, b.ixKey = parseIndex(data), k
	}
	di, err := os.Stat(b.dir)
	if err != nil {
		return err
	}
	if !b.scanned.IsZero() && di.ModTime().Equal(b.dirTime) && b.scanned.Sub(di.ModTime()) > 2*time.Second {
		return nil
	}
	return b.scanFiles(di.ModTime())
}

// scanFiles lists the message files. A file whose size or time changed
// is a new message, with a new UID.
func (b *Box) scanFiles(dirTime time.Time) error {
	now := time.Now()
	ents, err := os.ReadDir(b.dir)
	if err != nil {
		return err
	}
	seen := map[uint32]bool{}
	var fresh []*entry
	for _, e := range ents {
		if e.IsDir() || !local.IsDigits(e.Name()) {
			continue
		}
		n64, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		n := uint32(n64)
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		seen[n] = true
		if old := b.byNum[n]; old != nil {
			if old.size == fi.Size() && old.mtime.Equal(fi.ModTime()) {
				continue
			}
			b.drop(old)
		}
		fresh = append(fresh, &entry{num: n, size: fi.Size(), mtime: fi.ModTime()})
	}
	for n, e := range b.byNum {
		if !seen[n] {
			b.drop(e)
		}
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].num < fresh[j].num })
	for _, e := range fresh {
		b.add(e)
	}
	b.dirTime, b.scanned = dirTime, now
	return nil
}

func (b *Box) add(e *entry) {
	if u := mail.UID(e.num); u > b.maxUID {
		e.uid = u
	} else {
		e.uid = b.maxUID + 1
	}
	b.maxUID = e.uid
	b.byNum[e.num] = e
	b.byUID[e.uid] = e
}

func (b *Box) drop(e *entry) {
	delete(b.byNum, e.num)
	delete(b.byUID, e.uid)
}

func (b *Box) nums() []uint32 {
	out := make([]uint32, 0, len(b.byNum))
	for n := range b.byNum {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Scan returns the messages in UID order.
func (b *Box) Scan() ([]local.Msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.byUID))
	for _, e := range b.byUID {
		out = append(out, local.Msg{UID: e.uid, Flags: b.ix.flags(e.num), Date: e.mtime, Size: e.size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (b *Box) path(e *entry) string {
	return filepath.Join(b.dir, strconv.FormatUint(uint64(e.num), 10))
}

func (b *Box) check(uid mail.UID) (*entry, error) {
	e := b.byUID[uid]
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	fi, err := os.Stat(b.path(e))
	if err != nil || fi.Size() != e.size || !fi.ModTime().Equal(e.mtime) {
		b.scanned = time.Time{}
		return nil, fmt.Errorf("message %d changed or went away: %w", uid, mail.ErrNotFound)
	}
	return e, nil
}

func (b *Box) Header(uid mail.UID) ([]byte, error) {
	e := b.byUID[uid]
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	f, err := os.Open(b.path(e))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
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
	e := b.byUID[uid]
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	raw, err := os.ReadFile(b.path(e))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return raw, err
}

// locked runs fn with the index locked (flock, as c-client) and read
// again, then writes the index in place, as c-client does.
func (b *Box) locked(fn func() error) error {
	f, err := os.OpenFile(b.ixPath(), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := flock(f); err != nil {
		return err
	}
	defer funlock(f)
	data, err := readAll(f)
	if err != nil {
		return err
	}
	b.ix = parseIndex(data)
	if err := b.scanFiles(time.Time{}); err != nil {
		return err
	}
	b.scanned = time.Time{}
	if err := fn(); err != nil {
		return err
	}
	out := b.ix.bytes(b.nums())
	if _, err := f.WriteAt(out, 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(out))); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	b.ixKey = statKey(b.ixPath())
	return nil
}

func readAll(f *os.File) ([]byte, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	buf := make([]byte, fi.Size())
	n, err := f.ReadAt(buf, 0)
	if err != nil && n != len(buf) {
		return nil, err
	}
	return buf, nil
}

// SetFlags changes flags in the index.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	return b.locked(func() error {
		for _, uid := range uids {
			e, err := b.check(uid)
			if err != nil {
				return err
			}
			fs := b.ix.flags(e.num)
			for _, f := range flags {
				if add {
					fs[f] = true
				} else {
					delete(fs, f)
				}
			}
			b.ix.setFlags(e.num, fs)
		}
		return nil
	})
}

var tmpCount atomic.Int64

// Append writes the message as file last+1, through a temp file and a
// hard link, and notes it in the index.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	return b.locked(func() error {
		n := b.ix.last + 1
		for num := range b.byNum {
			n = max(n, num+1)
		}
		tmp := filepath.Join(b.dir, fmt.Sprintf(".neopine-tmp-%d-%d", os.Getpid(), tmpCount.Add(1)))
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
		defer os.Remove(tmp)
		if err != nil {
			return err
		}
		for {
			target := filepath.Join(b.dir, strconv.FormatUint(uint64(n), 10))
			err := os.Link(tmp, target)
			if err == nil {
				break
			}
			if errors.Is(err, fs.ErrExist) {
				n++
				continue
			}
			if _, serr := os.Lstat(target); serr == nil {
				n++
				continue
			}
			if err := os.Rename(tmp, target); err != nil {
				return err
			}
			break
		}
		target := filepath.Join(b.dir, strconv.FormatUint(uint64(n), 10))
		if date.IsZero() {
			date = time.Now()
		}
		_ = os.Chtimes(target, time.Now(), date)
		if d, err := os.Open(b.dir); err == nil {
			_ = d.Sync()
			d.Close()
		}
		b.ix.last = n
		b.ix.setFlags(n, flags)
		if fi, err := os.Stat(target); err == nil {
			b.add(&entry{num: n, size: fi.Size(), mtime: fi.ModTime()})
		}
		return nil
	})
}

// Remove deletes message files, after checking each is the same file,
// and drops their index records.
func (b *Box) Remove(uids []mail.UID) error {
	return b.locked(func() error {
		var es []*entry
		for _, uid := range uids {
			e, err := b.check(uid)
			if err != nil {
				return err
			}
			es = append(es, e)
		}
		for _, e := range es {
			if err := os.Remove(b.path(e)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			delete(b.ix.recs, e.num)
			b.drop(e)
		}
		return nil
	})
}
