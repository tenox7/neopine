// Package tenex is the Tenex and MTX mailbox formats of Pine's c-client.
// Each message is a record line, "date,size;UUUUUUUUUUSS", then size bytes
// of text: Tenex with LF line ends, MTX with CRLF. The flags are octal,
// fixed width, and change in place. Removing a message rewrites the file
// after it, at the next Sync.
package tenex

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	local.Register(format{name: "tenex"})
	local.Register(format{name: "mtx", crlf: true})
}

// recRE is a record line without its line end.
var recRE = regexp.MustCompile(`^([ \d]?\d-[A-Za-z]{3}-\d{2,4} \d\d:\d\d:\d\d(?: [+-]\d{4}| [A-Za-z]{1,5})?),(\d+);([0-7]{10})([0-7]{2})$`)

type format struct {
	name string
	crlf bool
}

func (f format) Name() string { return f.name }
func (f format) Dir() bool    { return false }

func (f format) eol() string {
	if f.crlf {
		return "\r\n"
	}
	return "\n"
}

// Detect looks at the first record line and its line end.
func (f format) Detect(_ string, head []byte) bool {
	i := bytes.IndexByte(head, '\n')
	if i < 0 {
		return false
	}
	line := head[:i]
	cr := bytes.HasSuffix(line, []byte("\r"))
	if cr != f.crlf {
		return false
	}
	m := recRE.FindSubmatch(bytes.TrimSuffix(line, []byte("\r")))
	return m != nil && string(m[2]) != "0"
}

// Create makes an empty file, as c-client does.
func (f format) Create(path string) error {
	fd, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return fd.Close()
}

func (f format) Delete(path string) error { return os.Remove(path) }

// normalize is the text the format keeps of a message: every line ends
// in eol (Tenex LF, MTX CR LF), and no message is empty.
func normalize(raw []byte, eol string) []byte {
	text := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if eol == "\r\n" {
		text = bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
	}
	if len(text) == 0 {
		text = []byte(eol)
	}
	return text
}

// Normalize returns raw as Read gives it back after Append.
func (f format) Normalize(raw []byte) []byte { return normalize(raw, f.eol()) }

func (f format) Open(path string, opt local.Options) (local.Mailbox, error) {
	b := &Box{path: path, eol: f.eol(), opt: opt, next: 1, byUID: map[mail.UID]*rec{}}
	if err := b.openFile(); err != nil && !(opt.Missing && errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	return b, nil
}

// Box is an open Tenex or MTX mailbox.
type Box struct {
	path  string
	eol   string
	opt   local.Options
	f     *os.File
	ro    bool
	fi    os.FileInfo // the file as last read
	end   int64       // end of the last whole record read
	msgs  []*rec
	byUID map[mail.UID]*rec
	next  mail.UID
}

type rec struct {
	uid     mail.UID
	start   int64 // the record line
	text    int64 // the message text
	size    int64
	ubits   uint32 // user flag bits, kept as they are
	flags   mail.Flags
	date    time.Time
	raw     string          // the date as in the record line
	head    []byte          // the first bytes of the text
	removed bool            // goes at the next Sync
	key     [sha1.Size]byte // of date, size and text: the same message after a rewrite
}

func (b *Box) openFile() error {
	f, err := os.OpenFile(b.path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrPermission) {
		f, err = os.Open(b.path)
		b.ro = err == nil
	}
	if err != nil {
		return err
	}
	b.f = f
	return nil
}

// ReadOnly tells that the file cannot be written.
func (b *Box) ReadOnly() bool { return b.ro }

func (b *Box) changed() bool {
	fi, err := os.Stat(b.path)
	if err != nil {
		return b.f != nil || b.fi != nil
	}
	return b.fi == nil || !os.SameFile(fi, b.fi) || fi.Size() != b.fi.Size() || !fi.ModTime().Equal(b.fi.ModTime())
}

// update rereads the file when another program changed it.
func (b *Box) update() error {
	if !b.changed() {
		return nil
	}
	if b.f == nil {
		if err := b.openFile(); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
	}
	if !b.ro {
		if l, err := local.LockFileWait(b.f, b.path, 2*time.Second); err == nil {
			defer l.Unlock()
		}
	}
	return b.refresh()
}

// refresh reads what changed: only the new records when mail was
// added, else all, keeping UIDs and pending removals by content and place.
func (b *Box) refresh() error {
	fi, err := os.Stat(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		if b.f != nil {
			b.f.Close()
			b.f = nil
		}
		b.fi, b.end, b.msgs, b.byUID = nil, 0, nil, map[mail.UID]*rec{}
		return nil
	}
	if err != nil {
		return err
	}
	if b.f == nil || (b.fi != nil && !os.SameFile(fi, b.fi)) {
		if b.f != nil {
			b.f.Close()
			b.f = nil
		}
		if err := b.openFile(); err != nil {
			return err
		}
		if fi, err = b.f.Stat(); err != nil {
			return err
		}
		b.fi = nil
	}
	if b.fi != nil && fi.Size() > b.fi.Size() && b.recheck() {
		found, end, err := b.parse(b.end, fi.Size())
		if err != nil {
			return err
		}
		for _, r := range found {
			r.uid = b.next
			b.next++
			b.byUID[r.uid] = r
		}
		b.msgs = append(b.msgs, found...)
		b.end = end
	} else {
		found, end, err := b.parse(0, fi.Size())
		if err != nil {
			return err
		}
		b.adopt(found)
		b.end = end
	}
	b.fi = fi
	return nil
}

// adopt takes newly read records: each keeps the UID and pending removal
// of the old record with the same key (the same text) while UIDs grow in
// file order.
func (b *Box) adopt(found []*rec) {
	pool := map[[sha1.Size]byte][]*rec{}
	for _, o := range b.msgs {
		pool[o.key] = append(pool[o.key], o)
	}
	last := mail.UID(0)
	for _, n := range found {
		if list := pool[n.key]; len(list) > 0 {
			o := list[0]
			pool[n.key] = list[1:]
			if o.uid > last {
				n.uid, n.removed = o.uid, o.removed
			}
		}
		if n.uid == 0 {
			n.uid = b.next
			b.next++
		}
		last = n.uid
	}
	b.msgs = found
	b.byUID = make(map[mail.UID]*rec, len(found))
	for _, r := range found {
		b.byUID[r.uid] = r
	}
}

// textKey is the key of a record: of its date, size and whole text, not
// its place. A rewrite by another program moves the records, and a
// pending removal must find its message again, never another one.
func (b *Box) textKey(r *rec) ([sha1.Size]byte, error) {
	var key [sha1.Size]byte
	h := sha1.New()
	fmt.Fprintf(h, "%s,%d,", r.raw, r.size)
	if _, err := io.Copy(h, io.NewSectionReader(b.f, r.text, r.size)); err != nil {
		return key, err
	}
	copy(key[:], h.Sum(nil))
	return key, nil
}

// recheck reads the record lines of the messages again: true when each
// is where it was, with the same date, size and first bytes, and each
// that waits for removal with the same whole text. (After a rewrite by
// another program another message of the same size may be at its place.)
// The flags are taken from the file, as other programs change them in
// place.
func (b *Box) recheck() bool {
	for _, r := range b.msgs {
		ub, sb, err := b.current(r)
		if err != nil {
			return false
		}
		if r.removed {
			if key, err := b.textKey(r); err != nil || key != r.key {
				return false
			}
		}
		if !b.ro {
			r.ubits, r.flags = ub, local.FromSysFlags(sb)
		}
	}
	return true
}

// current reads the record line of r again: its flags as they are in the
// file now. It fails with mail.ErrNotFound when another record is there.
func (b *Box) current(r *rec) (uint32, uint, error) {
	buf := make([]byte, 128)
	n, err := b.f.ReadAt(buf, r.start)
	if n == 0 && err != nil {
		return 0, 0, err
	}
	gone := fmt.Errorf("message %d changed or went away: %w", r.uid, mail.ErrNotFound)
	i := bytes.IndexByte(buf[:n], '\n')
	if i < 0 || r.start+int64(i)+1 != r.text {
		return 0, 0, gone
	}
	line := buf[:i]
	if b.eol == "\r\n" {
		line = bytes.TrimSuffix(line, []byte("\r"))
	}
	m := recRE.FindSubmatch(line)
	if m == nil || string(m[1]) != r.raw || string(m[2]) != strconv.FormatInt(r.size, 10) ||
		!bytes.Equal(buf[i+1:min(int64(n), int64(i)+1+r.size)], r.head) {
		return 0, 0, gone
	}
	ub, _ := strconv.ParseUint(string(m[3]), 8, 32)
	sb, _ := strconv.ParseUint(string(m[4]), 8, 16)
	return uint32(ub), uint(sb), nil
}

// parse reads the records from off to size. A last record that runs past
// the end (being written) is left for later: end is where it starts.
func (b *Box) parse(off, size int64) ([]*rec, int64, error) {
	var out []*rec
	buf := make([]byte, 128)
	for off < size {
		n, err := b.f.ReadAt(buf, off)
		if n == 0 && err != nil {
			return nil, 0, err
		}
		i := bytes.IndexByte(buf[:n], '\n')
		if i < 0 {
			if off+int64(n) >= size {
				break // a record line being written
			}
			return nil, 0, fmt.Errorf("%s: no record at byte %d", b.path, off)
		}
		line := buf[:i]
		if b.eol == "\r\n" {
			if !bytes.HasSuffix(line, []byte("\r")) {
				return nil, 0, fmt.Errorf("%s: bad record at byte %d", b.path, off)
			}
			line = line[:len(line)-1]
		}
		m := recRE.FindSubmatch(line)
		if m == nil {
			return nil, 0, fmt.Errorf("%s: bad record at byte %d: %q", b.path, off, line)
		}
		sz, _ := strconv.ParseInt(string(m[2]), 10, 64)
		ub, _ := strconv.ParseUint(string(m[3]), 8, 32)
		sb, _ := strconv.ParseUint(string(m[4]), 8, 16)
		text := off + int64(i) + 1
		if sz <= 0 {
			return nil, 0, fmt.Errorf("%s: bad record size at byte %d", b.path, off)
		}
		if sz > size-text {
			break // still being written (or a huge size field)
		}
		r := &rec{start: off, text: text, size: sz, ubits: uint32(ub), flags: local.FromSysFlags(uint(sb)), raw: string(m[1]),
			head: bytes.Clone(buf[i+1 : min(int64(n), int64(i)+1+sz)])}
		r.date, _ = local.ParseDate(string(m[1]))
		key, err := b.textKey(r)
		if err != nil {
			return nil, 0, err
		}
		r.key = key
		out = append(out, r)
		off = text + sz
	}
	return out, off, nil
}

// --- reading ---

// Scan rereads the mailbox when it changed.
func (b *Box) Scan() ([]local.Msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.msgs))
	for _, r := range b.msgs {
		if r.removed {
			continue
		}
		date := r.date
		if date.IsZero() && b.fi != nil {
			date = b.fi.ModTime()
		}
		out = append(out, local.Msg{UID: r.uid, Flags: r.flags.Clone(), Date: date, Size: r.size})
	}
	return out, nil
}

func (b *Box) get(uid mail.UID) (*rec, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	r := b.byUID[uid]
	if r == nil || r.removed || b.f == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return r, nil
}

// Header returns the header block of a message.
func (b *Box) Header(uid mail.UID) ([]byte, error) {
	r, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, min(r.size, 64<<10))
	if _, err := b.f.ReadAt(buf, r.text); err != nil {
		return nil, err
	}
	if he := mailfile.HeaderEnd(buf); he < len(buf) || int64(len(buf)) == r.size {
		return buf[:he], nil
	}
	raw, err := b.Read(uid)
	if err != nil {
		return nil, err
	}
	return raw[:mailfile.HeaderEnd(raw)], nil
}

// Read returns a message as stored.
func (b *Box) Read(uid mail.UID) ([]byte, error) {
	r, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, r.size)
	if _, err := b.f.ReadAt(buf, r.text); err != nil {
		return nil, err
	}
	return buf, nil
}

// --- changes ---

// flagField writes the flags of a record in place, with its user flag
// bits r.ubits.
func (b *Box) flagField(r *rec) error {
	sb := local.SysFlags(r.flags) | local.FOld
	field := fmt.Sprintf("%010o%02o", r.ubits&(1<<30-1), sb)
	_, err := b.f.WriteAt([]byte(field), r.text-int64(len(b.eol))-12)
	return err
}

// SetFlags writes the flags in place, under the lock. Tenex and MTX have
// no keyword names: only the system flags are kept. The change is made to
// the flags in the file now, so a change by another program stays.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	apply := func(r *rec) {
		fs := r.flags.Clone()
		for _, f := range flags {
			if !local.IsSystem(f) {
				continue
			}
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		r.flags = fs
	}
	if b.ro || b.f == nil {
		for _, uid := range uids {
			if r := b.byUID[uid]; r != nil {
				apply(r) // only while NeoPine runs
			}
		}
		return nil
	}
	l, err := local.LockFile(b.f, b.path)
	if err != nil {
		return err
	}
	defer l.Unlock()
	if b.changed() {
		if err := b.refresh(); err != nil {
			return err
		}
	}
	for _, uid := range uids {
		r := b.byUID[uid]
		if r == nil || r.removed {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
	}
	for _, uid := range uids {
		r := b.byUID[uid]
		ub, sb, err := b.current(r)
		if err != nil {
			return err
		}
		r.ubits, r.flags = ub, local.FromSysFlags(sb)
		apply(r)
		if err := b.flagField(r); err != nil {
			return err
		}
	}
	return b.synced()
}

// synced syncs the file after a write and notes its new state.
func (b *Box) synced() error {
	if err := b.f.Sync(); err != nil {
		return err
	}
	fi, err := b.f.Stat()
	if err != nil {
		return err
	}
	b.fi = fi
	return nil
}

// Remove hides messages at once; Sync takes them out of the file.
func (b *Box) Remove(uids []mail.UID) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.path)
	}
	for _, uid := range uids {
		if r := b.byUID[uid]; r == nil || r.removed {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
	}
	for _, uid := range uids {
		b.byUID[uid].removed = true
	}
	return nil
}

// Sync rewrites the file from the first removed message on, under the
// lock (see local.Rewrite).
func (b *Box) Sync() error {
	if b.ro || b.f == nil || b.firstRemoved() < 0 {
		return nil
	}
	l, err := local.LockFile(b.f, b.path)
	if err != nil {
		return err
	}
	defer l.Unlock()
	if b.changed() {
		if err := b.refresh(); err != nil {
			return err
		}
	}
	if !b.recheck() {
		// A change the file times did not show (a coarse clock): read
		// it all again before the rewrite copies records by place.
		b.fi = nil
		if err := b.refresh(); err != nil {
			return err
		}
	}
	first := b.firstRemoved()
	if first < 0 {
		return nil
	}
	off := b.msgs[first].start
	var kept []*rec
	tail := b.end // bytes after the last whole record (one being written) stay
	size, err := local.Rewrite(b.f, b.path, off, b.opt.TempDir, func(w io.Writer) error {
		for _, r := range b.msgs[first:] {
			if r.removed {
				continue
			}
			if _, err := io.Copy(w, io.NewSectionReader(b.f, r.start, r.text+r.size-r.start)); err != nil {
				return err
			}
			kept = append(kept, r)
		}
		if b.fi != nil && b.fi.Size() > tail {
			_, err := io.Copy(w, io.NewSectionReader(b.f, tail, b.fi.Size()-tail))
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	found, end, err := b.parse(off, size)
	if err != nil || len(found) != len(kept) {
		b.fi = nil // cannot happen; read it all again
		return b.refresh()
	}
	for i, r := range found {
		r.uid = kept[i].uid
		r.flags = kept[i].flags // the same as in the file, or in memory only
	}
	b.msgs = append(b.msgs[:first:first], found...)
	b.byUID = make(map[mail.UID]*rec, len(b.msgs))
	for _, r := range b.msgs {
		b.byUID[r.uid] = r
	}
	b.end = end
	return b.synced()
}

func (b *Box) firstRemoved() int {
	for i, r := range b.msgs {
		if r.removed {
			return i
		}
	}
	return -1
}

// Append adds a message at the end, under the lock.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.path)
	}
	if b.f == nil {
		f, err := os.OpenFile(b.path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		b.f = f
	}
	l, err := local.LockFile(b.f, b.path)
	if err != nil {
		return err
	}
	defer l.Unlock()
	if b.changed() {
		if err := b.refresh(); err != nil {
			return err
		}
	}
	fi, err := b.f.Stat()
	if err != nil {
		return err
	}
	if b.end < fi.Size() {
		// Under the lock nobody writes: the last record is damaged (a
		// crash while it was written). A record added after it would be
		// read as part of it, and the new message would not show.
		return fmt.Errorf("%s: the last message runs past the end of the file (damaged at byte %d); NeoPine adds no mail to it", b.path, b.end)
	}
	text := normalize(raw, b.eol)
	date = local.CleanDate(date)
	line := fmt.Sprintf("%s,%d;%010o%02o%s", local.FormatDate(date), len(text), 0, local.SysFlags(flags), b.eol)
	data := append([]byte(line), text...)
	if _, err := b.f.WriteAt(data, fi.Size()); err != nil {
		_ = b.f.Truncate(fi.Size())
		return err
	}
	if err := b.f.Sync(); err != nil {
		return err
	}
	return b.refresh()
}

// Close writes what waits and closes the file.
func (b *Box) Close() error {
	err := b.Sync()
	if b.f != nil {
		if cerr := b.f.Close(); err == nil {
			err = cerr
		}
		b.f = nil
	}
	return err
}
