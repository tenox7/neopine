// Package mh is the MH mail folder format (nmh, mutt, Pine's c-client):
// a directory with one numbered file per message. Flags live in the
// .mh_sequences file, as mutt keeps them: a message not in "unseen" is
// \Seen; "flagged", "replied", "forwarded" and "deleted" hold \Flagged,
// \Answered, $Forwarded and \Deleted.
package mh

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

const seqName = ".mh_sequences"

type format struct{}

func (format) Name() string { return "mh" }
func (format) Dir() bool    { return true }

// Detect: a directory with .mh_sequences or a numbered file.
func (format) Detect(path string, head []byte) bool {
	if head != nil {
		return false
	}
	if fi, err := os.Stat(filepath.Join(path, seqName)); err == nil && fi.Mode().IsRegular() {
		return true
	}
	ents, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && local.IsDigits(e.Name()) {
			return true
		}
	}
	return false
}

// Create makes the directory and an empty .mh_sequences, so the empty
// folder is seen as MH.
func (format) Create(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(path, seqName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Delete removes the messages (also nmh's ",N" backups) and
// .mh_sequences, then the directory: that fails while subfolders or
// other files stay.
func (format) Delete(path string) error {
	ents, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !(local.IsDigits(n) || n == seqName || strings.HasPrefix(n, ",") && local.IsDigits(n[1:])) {
			continue
		}
		if err := os.Remove(filepath.Join(path, n)); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func (format) Open(path string, _ local.Options) (local.Mailbox, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s: not a directory", path)
	}
	return &Box{
		dir:    path,
		unseen: unseenSequence(),
		byNum:  map[int]*entry{},
		byUID:  map[mail.UID]*entry{},
		extra:  map[mail.UID]mail.Flags{},
	}, nil
}

// unseenSequence reads Unseen-Sequence from the MH profile ($MH, else
// ~/.mh_profile); "unseen" when it is not set.
func unseenSequence() string {
	p := os.Getenv("MH")
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "unseen"
		}
		p = filepath.Join(home, ".mh_profile")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "unseen"
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "Unseen-Sequence") {
			if f := strings.Fields(v); len(f) > 0 {
				return f[0]
			}
		}
	}
	return "unseen"
}

// entry is one message file.
type entry struct {
	uid   mail.UID
	num   int
	size  int64
	mtime time.Time
}

// Box is an open MH folder.
type Box struct {
	dir    string
	unseen string // name of the unseen sequence
	byNum  map[int]*entry
	byUID  map[mail.UID]*entry
	maxUID mail.UID
	extra  map[mail.UID]mail.Flags // flags MH cannot keep: for this session only

	seqs    *sequences
	seqKey  string    // size and time of .mh_sequences as read
	dirTime time.Time // directory time at the last file scan
	scanned time.Time // when the files were last scanned
}

func (b *Box) seqPath() string { return filepath.Join(b.dir, seqName) }

// ReadOnly: MH folders are written in place.
func (b *Box) ReadOnly() bool { return false }

// Sync: MH writes at once.
func (b *Box) Sync() error { return nil }

// Close: nothing stays open.
func (b *Box) Close() error { return nil }

func statKey(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// update rereads what changed: .mh_sequences and the message files.
func (b *Box) update() error {
	if k := statKey(b.seqPath()); b.seqs == nil || k != b.seqKey {
		if err := b.loadSeqs(); err != nil {
			return err
		}
	}
	di, err := os.Stat(b.dir)
	if err != nil {
		return err
	}
	// A directory time close to the last scan may hide a later change on
	// coarse clocks: then scan again.
	if !b.scanned.IsZero() && di.ModTime().Equal(b.dirTime) && b.scanned.Sub(di.ModTime()) > 2*time.Second {
		return nil
	}
	return b.scanFiles(di.ModTime())
}

func (b *Box) loadSeqs() error {
	k := statKey(b.seqPath())
	data, err := os.ReadFile(b.seqPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b.seqs, b.seqKey = parseSeqs(data), k
	return nil
}

// scanFiles lists the message files. A file whose size or time changed
// (another program renumbered the folder) is a new message.
func (b *Box) scanFiles(dirTime time.Time) error {
	now := time.Now()
	ents, err := os.ReadDir(b.dir)
	if err != nil {
		return err
	}
	seen := map[int]bool{}
	var fresh []*entry
	for _, e := range ents {
		if e.IsDir() || !local.IsDigits(e.Name()) {
			continue
		}
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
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

// add gives a message its UID: the file number while that keeps UIDs
// growing, else the next free one. A UID is never used twice.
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
	delete(b.extra, e.uid)
}

func (b *Box) flagsOf(e *entry) mail.Flags {
	fs := mail.Flags{}
	if !b.seqs.has(b.unseen, e.num) {
		fs[mail.FlagSeen] = true
	}
	for f, name := range seqOf {
		if b.seqs.has(name, e.num) {
			fs[f] = true
		}
	}
	for f, on := range b.extra[e.uid] {
		if on {
			fs[f] = true
		}
	}
	return fs
}

// seqOf maps flags to the sequences that keep them (not \Seen: that is
// the unseen sequence, the other way round).
var seqOf = map[mail.Flag]string{
	mail.FlagFlagged:   "flagged",
	mail.FlagAnswered:  "replied",
	mail.FlagForwarded: "forwarded",
	mail.FlagDeleted:   "deleted",
}

// Scan returns the messages in UID order.
func (b *Box) Scan() ([]local.Msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.byUID))
	for _, e := range b.byUID {
		out = append(out, local.Msg{UID: e.uid, Flags: b.flagsOf(e), Date: e.mtime, Size: e.size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (b *Box) path(e *entry) string { return filepath.Join(b.dir, strconv.Itoa(e.num)) }

// check finds a message and makes sure its file is still the same one.
func (b *Box) check(uid mail.UID) (*entry, error) {
	e := b.byUID[uid]
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	fi, err := os.Stat(b.path(e))
	if err != nil || fi.Size() != e.size || !fi.ModTime().Equal(e.mtime) {
		b.scanned = time.Time{} // scan again next time
		return nil, fmt.Errorf("message %d changed or went away: %w", uid, mail.ErrNotFound)
	}
	return e, nil
}

// Header returns the header block of a message.
func (b *Box) Header(uid mail.UID) ([]byte, error) {
	e := b.byUID[uid]
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	h, err := readHeader(b.path(e))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return h, err
}

// Read returns a message file.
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

// readHeader reads a file up to and with its blank line.
func readHeader(p string) ([]byte, error) {
	f, err := os.Open(p)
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

// lock takes the lock on .mh_sequences and reads it again.
func (b *Box) lock() (func(), error) {
	f, err := os.OpenFile(b.seqPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	l, err := local.LockFile(f, b.seqPath())
	if err != nil {
		f.Close()
		return nil, err
	}
	unlock := func() { l.Unlock(); f.Close() }
	if err := b.loadSeqs(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// saveSeqs writes .mh_sequences through a temp file and rename.
func (b *Box) saveSeqs() error {
	if !b.seqs.dirty {
		return nil
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(b.seqPath()); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp := filepath.Join(b.dir, fmt.Sprintf("%s.neopine-%d-%d", seqName, os.Getpid(), tmpCount.Add(1)))
	if err := writeSync(tmp, b.seqs.bytes(), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, b.seqPath()); err != nil {
		os.Remove(tmp)
		return err
	}
	b.seqs.dirty = false
	b.seqKey = statKey(b.seqPath())
	return nil
}

var tmpCount atomic.Int64

func writeSync(p string, data []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(p)
	}
	return err
}

// setSeqs puts message num in or out of the sequences of fs.
func (b *Box) setSeqs(uid mail.UID, num int, flags []mail.Flag, add bool) {
	for _, f := range flags {
		switch {
		case f == mail.FlagSeen:
			b.seqs.set(b.unseen, num, !add)
		case seqOf[f] != "":
			b.seqs.set(seqOf[f], num, add)
		default:
			x := b.extra[uid]
			if x == nil {
				x = mail.Flags{}
				b.extra[uid] = x
			}
			if add {
				x[f] = true
			} else {
				delete(x, f)
			}
		}
	}
}

// SetFlags changes flags and writes .mh_sequences.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	unlock, err := b.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, uid := range uids {
		e, err := b.check(uid)
		if err != nil {
			return err
		}
		b.setSeqs(uid, e.num, flags, add)
	}
	return b.saveSeqs()
}

// Append writes a new message file with the next number, through a temp
// file and a hard link, so a half-written message never shows.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	unlock, err := b.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := b.scanFiles(time.Time{}); err != nil {
		return err
	}
	b.scanned = time.Time{}
	n := 1
	for num := range b.byNum {
		n = max(n, num+1)
	}
	tmp := filepath.Join(b.dir, fmt.Sprintf(".neopine-tmp-%d-%d", os.Getpid(), tmpCount.Add(1)))
	if err := writeSync(tmp, raw, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	n, err = place(tmp, b.dir, n)
	if err != nil {
		return err
	}
	if date.IsZero() {
		date = time.Now()
	}
	target := filepath.Join(b.dir, strconv.Itoa(n))
	_ = os.Chtimes(target, time.Now(), date)
	syncDir(b.dir)
	var on []mail.Flag
	for f, v := range flags {
		if v {
			on = append(on, f)
		}
	}
	if !flags.Has(mail.FlagSeen) {
		b.seqs.set(b.unseen, n, true)
	}
	if fi, err := os.Stat(target); err == nil {
		e := &entry{num: n, size: fi.Size(), mtime: fi.ModTime()}
		b.add(e)
		b.setSeqs(e.uid, n, on, true)
	}
	return b.saveSeqs()
}

// place links tmp into dir under the first free number from n on.
func place(tmp, dir string, n int) (int, error) {
	for {
		target := filepath.Join(dir, strconv.Itoa(n))
		err := os.Link(tmp, target)
		if err == nil {
			return n, nil
		}
		if errors.Is(err, fs.ErrExist) {
			n++
			continue
		}
		// No hard links here: rename, after a check (the caller holds the lock).
		if _, serr := os.Lstat(target); serr == nil {
			n++
			continue
		}
		return n, os.Rename(tmp, target)
	}
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// Remove deletes message files, after checking each is still the same
// file, and takes them out of every sequence.
func (b *Box) Remove(uids []mail.UID) error {
	unlock, err := b.lock()
	if err != nil {
		return err
	}
	defer unlock()
	var es []*entry
	for _, uid := range uids {
		e, err := b.check(uid)
		if err != nil {
			return err
		}
		es = append(es, e)
	}
	var first error
	for _, e := range es {
		if err := os.Remove(b.path(e)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if first == nil {
				first = err
			}
			continue
		}
		b.seqs.removeNum(e.num)
		b.drop(e)
	}
	if err := b.saveSeqs(); err != nil && first == nil {
		first = err
	}
	return first
}
