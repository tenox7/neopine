// Package mbx is the MBX mailbox format of Pine's c-client (UW imapd):
// a 2048-byte header (UID validity, last UID, keyword names), then for
// each message a record line "date,size;UUUUUUUUSSSS-UIDUIDUI" and size
// bytes of CRLF text. Flags change in place. A removed message gets the
// expunged bit, as c-client does; its bytes stay until c-client compacts
// the file.
package mbx

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

func init() { local.Register(format{}) }

const (
	hdrSize   = 2048
	nKeywords = 30 // c-client NUSERFLAGS
	maxKwLen  = 64 // c-client MAXUSERFLAG
)

var (
	hdrRE = regexp.MustCompile(`^\*mbx\*\r\n[0-9a-fA-F]{16}\r\n`)
	recRE = regexp.MustCompile(`^(.+),(\d+);([0-9a-fA-F]{8})([0-9a-fA-F]{4})-([0-9a-fA-F]{8})$`)
)

type format struct{}

func (format) Name() string { return "mbx" }
func (format) Dir() bool    { return false }

func (format) Detect(_ string, head []byte) bool { return hdrRE.Match(head) }

// Create writes an empty header, as c-client's mbx_create does.
func (format) Create(path string) error {
	fd, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fd.Write(newHeader(uint32(time.Now().Unix()), 0, nil, nil))
	if err == nil {
		err = fd.Sync()
	}
	if cerr := fd.Close(); err == nil {
		err = cerr
	}
	return err
}

// newHeader builds the 2048-byte header. tail is the last 10 bytes (the
// last c-client PID to change flags), kept as they were.
func newHeader(validity, last uint32, keywords []string, tail []byte) []byte {
	h := make([]byte, hdrSize)
	var s strings.Builder
	fmt.Fprintf(&s, "*mbx*\r\n%08x%08x\r\n", validity, last)
	for i := 0; i < nKeywords; i++ {
		if i < len(keywords) {
			s.WriteString(keywords[i])
		}
		s.WriteString("\r\n")
	}
	copy(h, s.String())
	if len(tail) == 10 {
		copy(h[hdrSize-10:], tail)
	}
	return h
}

func (format) Delete(path string) error { return os.Remove(path) }

// normalize is the text MBX keeps of a message: every line ends in CR LF.
func normalize(raw []byte) []byte {
	text := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
}

// Normalize returns raw as Read gives it back after Append.
func (format) Normalize(raw []byte) []byte { return normalize(raw) }

func (format) Open(path string, opt local.Options) (local.Mailbox, error) {
	b := &Box{path: path, opt: opt, next: 1, byUID: map[mail.UID]*rec{}}
	if err := b.openFile(); err != nil {
		return nil, err
	}
	return b, nil
}

// Box is an open MBX mailbox.
type Box struct {
	path     string
	opt      local.Options
	f        *os.File
	ro       bool
	fi       os.FileInfo
	end      int64 // end of the last whole record read
	validity uint32
	keywords []string
	msgs     []*rec // without the expunged ones
	byUID    map[mail.UID]*rec
	next     mail.UID
}

type rec struct {
	uid   mail.UID
	start int64
	text  int64
	size  int64
	ubits uint32
	sbits uint // as in the file
	flags mail.Flags
	date  time.Time
	raw   string // the date as in the record line
	cuid  uint32 // c-client's UID, 0 when it has none yet
	key   [sha1.Size]byte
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

func (b *Box) update() error {
	if !b.changed() {
		return nil
	}
	if b.f == nil {
		if err := b.openFile(); err != nil {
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

// readHeader reads the UID validity and the keyword names.
func (b *Box) readHeader() ([]byte, error) {
	h := make([]byte, hdrSize)
	if _, err := b.f.ReadAt(h, 0); err != nil {
		return nil, fmt.Errorf("%s: no MBX header: %w", b.path, err)
	}
	if !hdrRE.Match(h) {
		return nil, fmt.Errorf("%s: not an MBX mailbox", b.path)
	}
	v, _ := strconv.ParseUint(string(h[7:15]), 16, 32)
	b.validity = uint32(v)
	b.keywords = b.keywords[:0]
	s := h[25:]
	for i := 0; i < nKeywords; i++ {
		j := bytes.Index(s, []byte("\r\n"))
		if j <= 0 {
			break
		}
		b.keywords = append(b.keywords, string(s[:j]))
		s = s[j+2:]
	}
	return h, nil
}

// refresh reads all records again, keeping UIDs by c-client UID (or
// place) and date and size. Other programs change flags and expunge in
// place, anywhere in the file, so a look at the new end is not enough;
// only the record lines are read.
func (b *Box) refresh() error {
	fi, err := os.Stat(b.path)
	if err != nil {
		return err
	}
	if b.fi != nil && !os.SameFile(fi, b.fi) {
		b.f.Close()
		if err := b.openFile(); err != nil {
			return err
		}
		if fi, err = b.f.Stat(); err != nil {
			return err
		}
	}
	if _, err := b.readHeader(); err != nil {
		return err
	}
	found, end, err := b.parse(hdrSize, fi.Size())
	if err != nil {
		return err
	}
	b.adopt(found)
	b.end = end
	b.fi = fi
	return nil
}

func (b *Box) adopt(found []*rec) {
	old := map[[sha1.Size]byte]*rec{}
	for _, o := range b.msgs {
		old[o.key] = o
	}
	last := mail.UID(0)
	for _, n := range found {
		if o := old[n.key]; o != nil && o.uid > last {
			n.uid = o.uid
			delete(old, n.key)
		} else {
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

// parse reads the records from off to size, skipping expunged ones. A
// record that runs past the end is still being written: end is its start.
func (b *Box) parse(off, size int64) ([]*rec, int64, error) {
	var out []*rec
	buf := make([]byte, 128)
	for off < size {
		n, err := b.f.ReadAt(buf, off)
		if n == 0 && err != nil {
			return nil, 0, err
		}
		i := bytes.Index(buf[:n], []byte("\r\n"))
		if i < 0 {
			if off+int64(n) >= size {
				break
			}
			return nil, 0, fmt.Errorf("%s: no record at byte %d", b.path, off)
		}
		m := recRE.FindSubmatch(buf[:i])
		if m == nil {
			return nil, 0, fmt.Errorf("%s: bad record at byte %d: %q", b.path, off, buf[:i])
		}
		sz, _ := strconv.ParseInt(string(m[2]), 10, 64)
		ub, _ := strconv.ParseUint(string(m[3]), 16, 32)
		sb, _ := strconv.ParseUint(string(m[4]), 16, 16)
		uid, _ := strconv.ParseUint(string(m[5]), 16, 32)
		text := off + int64(i) + 2
		if sz > size-text {
			break // runs past the end (a huge size field too)
		}
		if uint(sb)&local.FExpunged == 0 {
			r := &rec{start: off, text: text, size: sz, ubits: uint32(ub), sbits: uint(sb), flags: local.FromSysFlags(uint(sb)),
				raw: string(m[1]), cuid: uint32(uid)}
			local.AddUserFlags(r.flags, r.ubits, b.keywords)
			r.date, _ = local.ParseDate(string(m[1]))
			h := sha1.New()
			fmt.Fprintf(h, "%08x %08x %s %d", b.validity, uid, m[1], sz)
			if uid == 0 {
				fmt.Fprintf(h, " @%d", off) // no c-client UID yet: the place tells
			}
			copy(r.key[:], h.Sum(nil))
			out = append(out, r)
		}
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
	if r == nil {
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

// Read returns a message as stored (CRLF).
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

// lock takes the lock and rereads what other programs changed.
func (b *Box) lock() (*local.Lock, error) {
	l, err := local.LockFile(b.f, b.path)
	if err != nil {
		return nil, err
	}
	if b.changed() {
		if err := b.refresh(); err != nil {
			l.Unlock()
			return nil, err
		}
	}
	return l, nil
}

// userBits turns the keywords of fs into bits. A new keyword goes into
// the header when there is room; bits without a known name stay.
func (b *Box) userBits(fs mail.Flags, old uint32) (uint32, error) {
	kw := append([]string(nil), b.keywords...)
	for f, on := range fs {
		if on && !local.IsSystem(f) && f != `\Recent` &&
			(len(f) > maxKwLen || strings.ContainsAny(string(f), " \t\r\n()[]{}%*\"\\")) {
			delete(fs, f) // c-client cannot keep it
		}
	}
	bits := local.UserFlags(fs, &kw)
	if len(kw) > len(b.keywords) {
		if err := b.writeKeywords(kw); err != nil {
			return 0, err
		}
	}
	known := uint32(1)<<uint(len(b.keywords)) - 1
	return bits | old&^known, nil
}

// writeKeywords rewrites the header with more keyword names.
func (b *Box) writeKeywords(kw []string) error {
	h, err := b.readHeader()
	if err != nil {
		return err
	}
	last, _ := strconv.ParseUint(string(h[15:23]), 16, 32)
	n := 25
	for _, k := range kw {
		n += len(k) + 2
	}
	if n+2*(nKeywords-len(kw)) > hdrSize-10 {
		return fmt.Errorf("%s: no room for more keywords", b.path)
	}
	if _, err := b.f.WriteAt(newHeader(b.validity, uint32(last), kw, h[hdrSize-10:]), 0); err != nil {
		return err
	}
	b.keywords = kw
	return nil
}

// field writes the flags of a record in place (not its UID).
func (b *Box) field(r *rec, sbits uint) error {
	_, err := b.f.WriteAt([]byte(fmt.Sprintf("%08x%04x", r.ubits, sbits)), r.text-23)
	if err == nil {
		r.sbits = sbits
	}
	return err
}

// current reads the record line of r again, under the lock: the flags
// as they are in the file now (another program may have changed them).
// It fails with mail.ErrNotFound when the record is not there any more:
// expunged, or another record in its place.
func (b *Box) current(r *rec) (uint32, uint, error) {
	buf := make([]byte, 128)
	n, err := b.f.ReadAt(buf, r.start)
	if n == 0 && err != nil {
		return 0, 0, err
	}
	gone := fmt.Errorf("message %d changed or went away: %w", r.uid, mail.ErrNotFound)
	i := bytes.Index(buf[:n], []byte("\r\n"))
	if i < 0 || r.start+int64(i)+2 != r.text {
		return 0, 0, gone
	}
	m := recRE.FindSubmatch(buf[:i])
	if m == nil || string(m[1]) != r.raw || string(m[2]) != strconv.FormatInt(r.size, 10) {
		return 0, 0, gone
	}
	ub, _ := strconv.ParseUint(string(m[3]), 16, 32)
	sb, _ := strconv.ParseUint(string(m[4]), 16, 16)
	if cuid, _ := strconv.ParseUint(string(m[5]), 16, 32); uint32(cuid) != r.cuid && r.cuid != 0 || uint(sb)&local.FExpunged != 0 {
		return 0, 0, gone
	}
	return uint32(ub), uint(sb), nil
}

// SetFlags writes the flags in place, under the lock. The change is made
// to the flags in the file now, so a change by another program stays.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	apply := func(fs mail.Flags) mail.Flags {
		fs = fs.Clone()
		for _, f := range flags {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		return fs
	}
	if b.ro {
		for _, uid := range uids {
			if r := b.byUID[uid]; r != nil {
				r.flags = apply(r.flags)
			}
		}
		return nil
	}
	l, err := b.lock()
	if err != nil {
		return err
	}
	defer l.Unlock()
	for _, uid := range uids {
		if b.byUID[uid] == nil {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
	}
	for _, uid := range uids {
		r := b.byUID[uid]
		ub, sb, err := b.current(r)
		if err != nil {
			return err
		}
		fs := local.FromSysFlags(sb)
		local.AddUserFlags(fs, ub, b.keywords)
		fs = apply(fs)
		if r.ubits, err = b.userBits(fs, ub); err != nil {
			return err
		}
		if err := b.field(r, local.SysFlags(fs)|local.FOld); err != nil {
			return err
		}
		r.flags = local.FromSysFlags(r.sbits)
		local.AddUserFlags(r.flags, r.ubits, b.keywords)
	}
	return b.synced()
}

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

// Remove sets the expunged bit of the messages, in place. Each record is
// read again first: a record that is not the message any more is never
// touched.
func (b *Box) Remove(uids []mail.UID) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.path)
	}
	l, err := b.lock()
	if err != nil {
		return err
	}
	defer l.Unlock()
	sbits := map[mail.UID]uint{}
	for _, uid := range uids {
		r := b.byUID[uid]
		if r == nil {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
		ub, sb, err := b.current(r)
		if err != nil {
			return err
		}
		r.ubits, sbits[uid] = ub, sb
	}
	gone := map[mail.UID]bool{}
	for _, uid := range uids {
		if err := b.field(b.byUID[uid], sbits[uid]|local.FExpunged); err != nil {
			return err
		}
		gone[uid] = true
	}
	kept := b.msgs[:0]
	for _, r := range b.msgs {
		if gone[r.uid] {
			delete(b.byUID, r.uid)
		} else {
			kept = append(kept, r)
		}
	}
	b.msgs = kept
	return b.synced()
}

// Sync does nothing: MBX changes are written at once.
func (b *Box) Sync() error { return nil }

// Append adds a message at the end, under the lock. Its c-client UID is
// 0: c-client gives one when it next opens the mailbox.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.path)
	}
	l, err := b.lock()
	if err != nil {
		return err
	}
	defer l.Unlock()
	fi, err := b.f.Stat()
	if err != nil {
		return err
	}
	if err := b.wholeEnd(fi.Size()); err != nil {
		return err
	}
	fs := flags.Clone()
	ub, err := b.userBits(fs, 0)
	if err != nil {
		return err
	}
	text := normalize(raw)
	date = local.CleanDate(date)
	line := fmt.Sprintf("%s,%d;%08x%04x-%08x\r\n", local.FormatDate(date), len(text), ub, local.SysFlags(fs), 0)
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

// wholeEnd checks that the file ends with a whole record. Under the lock
// nobody writes, so a last record that runs past the end is damaged (a
// crash while it was written). A record added after it would be read as
// part of it: the new message would not show.
func (b *Box) wholeEnd(size int64) error {
	if b.end < size {
		return fmt.Errorf("%s: the last message runs past the end of the file (damaged at byte %d); NeoPine adds no mail to it", b.path, b.end)
	}
	return nil
}

// Close closes the file.
func (b *Box) Close() error {
	if b.f == nil {
		return nil
	}
	err := b.f.Close()
	b.f = nil
	return err
}
