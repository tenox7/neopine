// Package mbox is the Unix mbox format, the one of /var/mail, and MMDF,
// as Pine's c-client reads and writes them. Flags live in the Status,
// X-Status and X-Keywords headers. Flag changes and removals wait in
// memory and are written in one go (Sync), as Pine does.
package mbox

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	local.Register(format{name: "mbox"})
	local.Register(format{name: "mmdf", mmdf: true})
}

// mmdfSep starts and ends each message of an MMDF mailbox.
const mmdfSep = "\x01\x01\x01\x01\n"

type format struct {
	name string
	mmdf bool
}

func (f format) Name() string { return f.name }
func (f format) Dir() bool    { return false }

func (f format) Detect(_ string, head []byte) bool {
	if f.mmdf {
		return bytes.HasPrefix(head, []byte(mmdfSep)) || bytes.HasPrefix(head, []byte("\x01\x01\x01\x01\r\n"))
	}
	line := head
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		line = head[:i+1]
	}
	return isFrom(line)
}

// Create makes an empty mailbox. An empty file reads as mbox, so a new
// MMDF mailbox gets c-client's "FOLDER INTERNAL DATA" message, as in Pine.
func (f format) Create(path string) error {
	fd, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if f.mmdf {
		_, err = fd.WriteString(mmdfSep + pseudo() + mmdfSep)
	}
	if err == nil {
		err = fd.Sync()
	}
	if cerr := fd.Close(); err == nil {
		err = cerr
	}
	return err
}

func (f format) Delete(path string) error { return os.Remove(path) }

func (f format) Open(path string, opt local.Options) (local.Mailbox, error) {
	b := &Box{path: path, mmdf: f.mmdf, opt: opt, next: 1, byUID: map[mail.UID]*msg{}}
	if err := b.openFile(); err != nil && !(opt.Missing && errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	return b, nil
}

// pseudo is c-client's first message of a new mailbox.
func pseudo() string {
	host, _ := os.Hostname()
	now := time.Now()
	return fromLine("MAILER-DAEMON", now) +
		"Date: " + now.Format(time.RFC1123Z) + "\n" +
		"From: Mail System Internal Data <MAILER-DAEMON@" + host + ">\n" +
		"Subject: DON'T DELETE THIS MESSAGE -- FOLDER INTERNAL DATA\n" +
		fmt.Sprintf("Message-ID: <%d@%s>\n", now.Unix(), host) +
		fmt.Sprintf("X-IMAP: %010d 0000000000\n", now.Unix()) +
		"Status: RO\n\n" +
		"This text is part of the internal format of your mail folder, and is not\n" +
		"a real message.  It is created automatically by the mail system software.\n" +
		"If deleted, important folder data will be lost, and it will be re-created\n" +
		"with the data reset to initial values.\n\n"
}

// Box is an open mbox or MMDF mailbox.
type Box struct {
	path  string
	mmdf  bool
	opt   local.Options
	f     *os.File // nil while the file does not exist
	ro    bool
	fi    os.FileInfo // the file as last parsed
	msgs  []*msg      // in file order, the hidden ones too
	byUID map[mail.UID]*msg
	next  mail.UID
	heads [2][]byte // first bytes of the first and last message, to see rewrites
}

// msg is one message in the file.
type msg struct {
	uid     mail.UID
	start   int64 // its first byte: the From line (MMDF: the ^A^A^A^A line)
	hdr     int64 // its first header line
	body    int64 // its body, after the blank line
	end     int64 // end of its text (without the blank line or ^A^A^A^A after it)
	next    int64 // start of the next message
	date    time.Time
	flags   mail.Flags // now
	orig    mail.Flags // as in the file
	pseudo  bool       // c-client's FOLDER INTERNAL DATA: never shown
	removed bool
	old     bool            // "Status: O" in the file: not new any more (c-client's fOLD)
	mkOld   bool            // write "Status: O" at the next Sync (set by Close)
	sum     [sha1.Size]byte // of the text without Status headers: the same message after a rewrite
}

func (m *msg) flagsChanged() bool { return !sameFlags(m.flags, m.orig) }

// statusChanged: the Status headers must be written again.
func (m *msg) statusChanged() bool { return m.flagsChanged() || m.mkOld && !m.old }
func (m *msg) dirty() bool         { return m.removed || m.statusChanged() }

func sameFlags(a, b mail.Flags) bool {
	n := 0
	for f, on := range a {
		if on {
			if !b.Has(f) {
				return false
			}
			n++
		}
	}
	for _, on := range b {
		if on {
			n--
		}
	}
	return n == 0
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

// ReadOnly tells that the file cannot be written. Flags then change only
// while NeoPine runs.
func (b *Box) ReadOnly() bool { return b.ro }

// changed tells whether the file is not what was parsed.
func (b *Box) changed() bool {
	fi, err := os.Stat(b.path)
	if err != nil {
		return b.f != nil || b.fi != nil
	}
	return b.fi == nil || !os.SameFile(fi, b.fi) || fi.Size() != b.fi.Size() || !fi.ModTime().Equal(b.fi.ModTime())
}

// update rereads the file when it changed, under the lock when it can.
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
		// Not to read half a delivery. When a lock stays, read anyway.
		if l, err := local.LockFileWait(b.f, b.path, 2*time.Second); err == nil {
			defer l.Unlock()
		}
	}
	return b.refresh()
}

// refresh rereads what changed in the file. The caller holds the lock,
// or reads only. Messages keep their UIDs, flags waiting for Sync and
// removals: by place when mail was only added, else by content.
func (b *Box) refresh() error {
	fi, err := os.Stat(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		// The spool goes away when empty, with some mail programs.
		if b.f != nil {
			b.f.Close()
			b.f = nil
		}
		b.fi, b.msgs, b.byUID = nil, nil, map[mail.UID]*msg{}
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
		b.fi = nil // a new file: parse it all
	}
	from := int64(0)
	keep := 0 // messages before from, kept as they are
	if b.fi != nil && fi.Size() > b.fi.Size() && b.intact() {
		if n := len(b.msgs); n > 0 {
			from, keep = b.msgs[n-1].start, n-1 // the last one may have grown
		}
	}
	found, err := parse(b.f, from, fi.Size(), b.mmdf)
	if err != nil {
		return err
	}
	b.adopt(found, keep)
	b.fi = fi
	b.heads = [2][]byte{b.headAt(0), b.headAt(len(b.msgs) - 1)}
	return nil
}

// headAt reads the first bytes of message i.
func (b *Box) headAt(i int) []byte {
	if i < 0 || i >= len(b.msgs) {
		return nil
	}
	m := b.msgs[i]
	n := min(m.next-m.start, 256)
	buf := make([]byte, n)
	if _, err := b.f.ReadAt(buf, m.start); err != nil {
		return nil
	}
	return buf
}

// intact tells whether the first and last message are where they were:
// then mail was only added at the end.
func (b *Box) intact() bool {
	if len(b.msgs) == 0 {
		return true
	}
	return bytes.Equal(b.headAt(0), b.heads[0]) && bytes.Equal(b.headAt(len(b.msgs)-1), b.heads[1])
}

// adopt puts newly parsed messages after the first keep messages. Each
// takes the pending state of the old message with the same content, and
// its UID while UIDs still grow in file order; the rest get new UIDs.
func (b *Box) adopt(found []*msg, keep int) {
	pool := map[[sha1.Size]byte][]*msg{}
	for _, o := range b.msgs[keep:] {
		pool[o.sum] = append(pool[o.sum], o)
	}
	last := mail.UID(0)
	if keep > 0 {
		last = b.msgs[keep-1].uid
	}
	for _, n := range found {
		n.flags = n.orig.Clone()
		n.uid = 0
		if list := pool[n.sum]; len(list) > 0 {
			o := list[0]
			pool[n.sum] = list[1:]
			n.removed, n.mkOld = o.removed, o.mkOld
			if o.flagsChanged() {
				n.flags = o.flags.Clone()
			}
			if o.uid > last {
				n.uid = o.uid
			}
		}
		if n.uid == 0 {
			n.uid = b.next
			b.next++
		}
		last = n.uid
	}
	b.msgs = append(b.msgs[:keep:keep], found...)
	b.byUID = make(map[mail.UID]*msg, len(b.msgs))
	for _, m := range b.msgs {
		b.byUID[m.uid] = m
	}
}

// --- parsing ---

// internal headers belong to the mailbox, not to the message.
func internal(name string) bool {
	switch strings.ToLower(name) {
	case "status", "x-status", "x-keywords", "x-uid", "x-imap", "x-imapbase", "content-length":
		return true
	}
	return false
}

// statusHeader: the ones Sync writes again.
func statusHeader(name string) bool {
	switch strings.ToLower(name) {
	case "status", "x-status", "x-keywords":
		return true
	}
	return false
}

func headerName(line []byte) string {
	if i := bytes.IndexByte(line, ':'); i > 0 {
		return string(bytes.TrimRight(line[:i], " \t"))
	}
	return ""
}

func isBlank(line []byte) bool {
	return len(line) == 1 && line[0] == '\n' || len(line) == 2 && line[0] == '\r' && line[1] == '\n'
}

func isSep(line []byte) bool {
	return string(line) == mmdfSep || string(line) == "\x01\x01\x01\x01\r\n"
}

// parser reads messages line by line.
type parser struct {
	mmdf    bool
	out     []*msg
	cur     *msg
	inHdr   bool
	first   bool // MMDF: next line may be the From line
	hdrName string
	status  map[string]string
	sum     hash.Hash
	blanks  [][]byte // blank body lines not yet in sum: the last one is the separator
	lastLen int64    // length of the last line, when blank
	n       int      // messages so far, for the pseudo message
}

// parse reads the messages of f from offset from (a message start) to size.
func parse(f io.ReaderAt, from, size int64, mmdf bool) ([]*msg, error) {
	p := &parser{mmdf: mmdf}
	if from > 0 {
		p.n = 1 // not the first message: no pseudo message here
	}
	br := bufio.NewReaderSize(io.NewSectionReader(f, from, size-from), 64<<10)
	pos := from
	atStart := true
	for {
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			p.line(line, pos, atStart, err == io.EOF)
			atStart = line[len(line)-1] == '\n'
			pos += int64(len(line))
		}
		if err == io.EOF {
			break
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
	p.finish(pos, pos)
	return p.out, nil
}

func (p *parser) start(pos, hdr int64, fromLn []byte) {
	p.cur = &msg{start: pos, hdr: hdr, orig: mail.Flags{}}
	if fromLn != nil {
		p.cur.date = fromDate(fromLn)
	}
	p.inHdr, p.hdrName = true, ""
	p.status = map[string]string{}
	p.sum = sha1.New()
	p.blanks = nil
}

// line reads one line; eof: it is the last, without its line end.
func (p *parser) line(line []byte, pos int64, atStart, eof bool) {
	switch {
	case p.mmdf && atStart && eof && p.cur != nil && (string(line) == "\x01\x01\x01\x01" || string(line) == "\x01\x01\x01\x01\r"):
		// The closing ^A^A^A^A without its line end (a cut file): the
		// message ends here, as if it had one.
		p.finish(pos, pos+int64(len(line)))
		return
	case p.mmdf && atStart && isSep(line):
		if p.cur == nil {
			p.start(pos, pos+int64(len(line)), nil)
			p.first = true
		} else {
			p.finish(pos, pos+int64(len(line)))
		}
		return
	case !p.mmdf && atStart && isFrom(line):
		p.finish(pos, pos)
		p.start(pos, pos+int64(len(line)), line)
		return
	case p.cur == nil:
		return // not in a message: bytes before the first one
	}
	if p.first {
		p.first = false
		if atStart && isFrom(line) { // c-client writes one in MMDF too
			p.cur.hdr = pos + int64(len(line))
			p.cur.date = fromDate(line)
			return
		}
	}
	if p.inHdr {
		if atStart && isBlank(line) {
			p.inHdr = false
			p.cur.body = pos + int64(len(line))
			p.sum.Write(line)
			return
		}
		if atStart && line[0] != ' ' && line[0] != '\t' {
			p.hdrName = headerName(line)
		}
		if internal(p.hdrName) {
			k := strings.ToLower(p.hdrName)
			v := string(line)
			if atStart && line[0] != ' ' && line[0] != '\t' {
				v = v[strings.IndexByte(v, ':')+1:]
			}
			p.status[k] += strings.TrimSpace(v) + " "
			return
		}
		p.sum.Write(line)
		return
	}
	if atStart && isBlank(line) {
		p.blanks = append(p.blanks, line)
		p.lastLen = int64(len(line))
		return
	}
	for _, bl := range p.blanks {
		p.sum.Write(bl)
	}
	p.blanks, p.lastLen = nil, 0
	p.sum.Write(line)
}

// finish ends the current message: its text ends at end, the next
// message starts at next.
func (p *parser) finish(end, next int64) {
	m := p.cur
	if m == nil {
		return
	}
	p.cur = nil
	if p.inHdr {
		m.body = end
	}
	m.end, m.next = end, next
	if !p.mmdf && len(p.blanks) > 0 && m.end-p.lastLen >= m.body {
		m.end -= p.lastLen // the blank line before the next From line
		p.blanks = p.blanks[:len(p.blanks)-1]
	}
	for _, bl := range p.blanks {
		p.sum.Write(bl)
	}
	p.blanks, p.lastLen = nil, 0
	copy(m.sum[:], p.sum.Sum(nil))
	st := p.status
	for _, c := range st["status"] {
		switch c {
		case 'R':
			m.orig[mail.FlagSeen] = true
		case 'O':
			m.old = true
		}
	}
	for _, c := range st["x-status"] {
		switch c {
		case 'D':
			m.orig[mail.FlagDeleted] = true
		case 'F':
			m.orig[mail.FlagFlagged] = true
		case 'A':
			m.orig[mail.FlagAnswered] = true
		case 'T':
			m.orig[mail.FlagDraft] = true
		}
	}
	for _, k := range strings.FieldsFunc(st["x-keywords"], func(r rune) bool { return r == ' ' || r == ',' || r == '\t' }) {
		m.orig[mail.Flag(k)] = true
	}
	_, m.pseudo = st["x-imap"]
	m.pseudo = m.pseudo && p.n == 0
	p.n++
	p.out = append(p.out, m)
}

// --- reading ---

// Scan rereads the mailbox when it changed.
func (b *Box) Scan() ([]local.Msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.msgs))
	for _, m := range b.msgs {
		if m.pseudo || m.removed {
			continue
		}
		date := m.date
		if date.IsZero() && b.fi != nil {
			date = b.fi.ModTime()
		}
		out = append(out, local.Msg{UID: m.uid, Flags: m.flags.Clone(), Date: date, Size: m.end - m.hdr})
	}
	return out, nil
}

func (b *Box) get(uid mail.UID) (*msg, error) {
	if err := b.update(); err != nil {
		return nil, err
	}
	m := b.byUID[uid]
	if m == nil || m.removed || m.pseudo || b.f == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return m, nil
}

func (b *Box) readAt(from, to int64) ([]byte, error) {
	buf := make([]byte, to-from)
	if _, err := b.f.ReadAt(buf, from); err != nil && !(errors.Is(err, io.EOF) && to == from) {
		return nil, err
	}
	return buf, nil
}

// cleanHeader drops the mailbox's own headers.
func cleanHeader(h []byte, drop func(string) bool) []byte {
	var out bytes.Buffer
	skip := false
	for len(h) > 0 {
		i := bytes.IndexByte(h, '\n')
		line := h
		if i >= 0 {
			line = h[:i+1]
		}
		h = h[len(line):]
		if line[0] != ' ' && line[0] != '\t' {
			skip = drop(headerName(line))
		}
		if !skip {
			out.Write(line)
		}
	}
	return out.Bytes()
}

// Header returns the header of a message.
func (b *Box) Header(uid mail.UID) ([]byte, error) {
	m, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	h, err := b.readAt(m.hdr, m.body)
	if err != nil {
		return nil, err
	}
	return cleanHeader(h, internal), nil
}

// Read returns a message without the From line and Status headers.
func (b *Box) Read(uid mail.UID) ([]byte, error) {
	m, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	h, err := b.readAt(m.hdr, m.body)
	if err != nil {
		return nil, err
	}
	body, err := b.readAt(m.body, m.end)
	if err != nil {
		return nil, err
	}
	return append(cleanHeader(h, internal), body...), nil
}

// --- changes ---

// SetFlags changes flags in memory; Sync writes them.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	for _, uid := range uids {
		m := b.byUID[uid]
		if m == nil || m.removed || m.pseudo {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
		fs := m.flags.Clone()
		for _, f := range flags {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		m.flags = fs
	}
	return nil
}

// Remove marks messages to go at the next Sync.
func (b *Box) Remove(uids []mail.UID) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.path)
	}
	for _, uid := range uids {
		m := b.byUID[uid]
		if m == nil || m.removed || m.pseudo {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
	}
	for _, uid := range uids {
		b.byUID[uid].removed = true
	}
	return nil
}

func (b *Box) pending() int {
	for i, m := range b.msgs {
		if m.dirty() {
			return i
		}
	}
	return -1
}

// Sync writes flag changes and removals. Under the lock it first reads
// what other programs wrote, then rewrites the file from the first
// changed message on (see local.Rewrite).
func (b *Box) Sync() error {
	if b.ro || b.f == nil || b.pending() < 0 {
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
	first := b.pending()
	if first < 0 {
		return nil
	}
	off := b.msgs[first].start
	var kept []*msg
	size, err := local.Rewrite(b.f, b.path, off, b.opt.TempDir, func(w io.Writer) error {
		for _, m := range b.msgs[first:] {
			if m.removed && !m.pseudo {
				continue
			}
			if err := b.writeMsg(w, m); err != nil {
				return err
			}
			kept = append(kept, m)
		}
		return nil
	})
	if err != nil {
		return err
	}
	found, err := parse(b.f, off, size, b.mmdf)
	if err == nil && len(found) == len(kept) {
		for i, n := range found {
			n.uid, n.flags, n.pseudo = kept[i].uid, n.orig.Clone(), kept[i].pseudo
		}
		b.msgs = append(b.msgs[:first:first], found...)
		b.byUID = make(map[mail.UID]*msg, len(b.msgs))
		for _, m := range b.msgs {
			b.byUID[m.uid] = m
		}
	} else {
		b.fi = nil // cannot happen; read it all again, by content
	}
	b.touch()
	if b.fi == nil {
		return b.refresh()
	}
	b.fi, err = os.Stat(b.path)
	b.heads = [2][]byte{b.headAt(0), b.headAt(len(b.msgs) - 1)}
	return err
}

// touch sets the file times the way mail programs read them: accessed
// before modified means new mail.
func (b *Box) touch() {
	now := time.Now()
	atime := now
	for _, m := range b.msgs {
		if !m.pseudo && !m.flags.Has(mail.FlagSeen) {
			atime = now.Add(-time.Second)
			break
		}
	}
	_ = os.Chtimes(b.path, atime, now)
}

// writeMsg writes one message for Sync: as it is, or with new Status
// headers when its flags changed.
func (b *Box) writeMsg(w io.Writer, m *msg) error {
	if !m.statusChanged() {
		_, err := io.Copy(w, io.NewSectionReader(b.f, m.start, m.next-m.start))
		return err
	}
	pre, err := b.readAt(m.start, m.hdr)
	if err != nil {
		return err
	}
	if len(pre) > 0 && pre[len(pre)-1] != '\n' {
		// A From line at the end of the file, without its line end: the
		// Status line must not join it.
		pre = append(pre, '\n')
	}
	h, err := b.readAt(m.hdr, m.body)
	if err != nil {
		return err
	}
	blank := []byte("\n")
	if m.body < m.next || m.body > m.hdr {
		// The header ends with its blank line: write the status before it.
		if bytes.HasSuffix(h, []byte("\n\r\n")) || bytes.Equal(h, []byte("\r\n")) {
			h, blank = h[:len(h)-2], []byte("\r\n")
		} else if bytes.HasSuffix(h, []byte("\n\n")) || bytes.Equal(h, []byte("\n")) {
			h = h[:len(h)-1]
		}
	}
	h = cleanHeader(h, statusHeader)
	switch {
	case bytes.Equal(h, []byte("\r")) || bytes.HasSuffix(h, []byte("\n\r")):
		// A last line of only CR, without its LF: with one it would be a
		// blank line before the Status lines. It is the blank line after.
		h, blank = h[:len(h)-1], []byte("\r\n")
	case len(h) > 0 && h[len(h)-1] != '\n':
		h = append(h, '\n')
	}
	for _, part := range [][]byte{pre, h, []byte(statusLines(m.flags)), blank} {
		if _, err := w.Write(part); err != nil {
			return err
		}
	}
	_, err = io.Copy(w, io.NewSectionReader(b.f, m.body, m.next-m.body))
	return err
}

// statusLines are c-client's flag headers.
func statusLines(fs mail.Flags) string {
	var s strings.Builder
	s.WriteString("Status: ")
	if fs.Has(mail.FlagSeen) {
		s.WriteByte('R')
	}
	s.WriteString("O\nX-Status: ")
	for _, x := range []struct {
		f mail.Flag
		c byte
	}{{mail.FlagDeleted, 'D'}, {mail.FlagFlagged, 'F'}, {mail.FlagAnswered, 'A'}, {mail.FlagDraft, 'T'}} {
		if fs.Has(x.f) {
			s.WriteByte(x.c)
		}
	}
	s.WriteString("\n")
	var kw []string
	for f, on := range fs {
		if on && !local.IsSystem(f) && local.KeywordOK(f) {
			kw = append(kw, string(f))
		}
	}
	if len(kw) > 0 {
		sort.Strings(kw)
		s.WriteString("X-Keywords: " + strings.Join(kw, " ") + "\n")
	}
	return s.String()
}

// Append adds a message at the end of the file, under the lock.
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
	size := fi.Size()
	var pre string
	enc := encode(raw, flags, date, b.mmdf)
	if size > 0 && b.mmdf {
		var reuse bool
		if pre, reuse, err = b.mmdfPre(size); err != nil {
			return err
		}
		if reuse {
			enc = enc[len(mmdfSep):]
		}
	}
	if size > 0 && !b.mmdf {
		// The From line must follow a blank line.
		tail := make([]byte, min(size, 2))
		if _, err := b.f.ReadAt(tail, size-int64(len(tail))); err != nil {
			return err
		}
		switch {
		case tail[len(tail)-1] != '\n':
			pre = "\n\n"
		case len(tail) < 2 || tail[0] != '\n':
			pre = "\n"
		}
	}
	data := append([]byte(pre), enc...)
	if _, err := b.f.WriteAt(data, size); err != nil {
		_ = b.f.Truncate(size) // leave the mailbox as it was
		return err
	}
	if err := b.f.Sync(); err != nil {
		return err
	}
	return b.refresh()
}

// mmdfPre is what Append writes before a message in an MMDF file of size
// bytes: a line end when the file has none at its end, and ^A^A^A^A when
// the last message is not closed (a cut file). Else the new message
// would join the last one, or be read as bytes between messages. reuse:
// the file ends in a cut ^A^A^A^A that the line end makes the opening
// line of the new message (else an empty message would show).
func (b *Box) mmdfPre(size int64) (pre string, reuse bool, err error) {
	from := int64(0)
	if n := len(b.msgs); n > 0 && b.msgs[n-1].start < size {
		from = b.msgs[n-1].start
	}
	tail, err := b.readAt(from, size)
	if err != nil {
		return "", false, err
	}
	if tail[len(tail)-1] != '\n' {
		pre = "\n"
	}
	all := int64(len(tail) + len(pre))
	found, err := parse(bytes.NewReader(append(tail, pre...)), 0, all, true)
	if err != nil {
		return "", false, err
	}
	if n := len(found); n > 0 && found[n-1].end == found[n-1].next {
		if pre == "\n" && found[n-1].hdr == all {
			return pre, true, nil
		}
		pre += mmdfSep
	}
	return pre, false, nil
}

// encode makes the mailbox text of a message: From line, header with
// Status, body, blank line. Header and body lines that start with "From "
// get a ">" (MMDF: lines that start with ^A^A^A^A lose the ^A), so no
// line of the message can start a new one.
func encode(raw []byte, flags mail.Flags, date time.Time, mmdf bool) []byte {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	he := mailfile.HeaderEnd(raw)
	h, body := cutBlank(raw[:he]), raw[he:]
	h = cleanHeader(h, internal)
	var out bytes.Buffer
	if mmdf {
		out.WriteString(mmdfSep)
	}
	out.WriteString(fromLine(sender(h), date))
	writeQuoted(&out, h, mmdf, true)
	if b := out.Bytes(); b[len(b)-1] != '\n' {
		out.WriteByte('\n')
	}
	out.WriteString(statusLines(flags))
	out.WriteByte('\n')
	writeQuoted(&out, body, mmdf, false)
	if b := out.Bytes(); b[len(b)-1] != '\n' {
		out.WriteByte('\n')
	}
	if mmdf {
		out.WriteString(mmdfSep)
	} else {
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// Normalize returns raw as Read gives it back after Append: what encode
// writes, read as a message of the file is read.
func (f format) Normalize(raw []byte) []byte {
	enc := encode(raw, nil, time.Unix(0, 0).UTC(), f.mmdf)
	found, err := parse(bytes.NewReader(enc), 0, int64(len(enc)), f.mmdf)
	if err != nil || len(found) == 0 {
		return raw
	}
	m := found[0]
	return append(cleanHeader(enc[m.hdr:m.body], internal), enc[m.body:m.end]...)
}

// cutBlank takes the blank line (LF or CR LF) off the end of a header.
func cutBlank(h []byte) []byte {
	switch {
	case bytes.Equal(h, []byte("\n")) || bytes.Equal(h, []byte("\r\n")):
		return nil
	case bytes.HasSuffix(h, []byte("\n\r\n")):
		return h[:len(h)-2]
	case bytes.HasSuffix(h, []byte("\n\n")):
		return h[:len(h)-1]
	}
	return h
}

// writeQuoted writes text line by line, quoted as encode says. In a
// header, a line that is blank once quoted and ended goes: it would end
// the header.
func writeQuoted(out *bytes.Buffer, text []byte, mmdf, header bool) {
	for len(text) > 0 {
		i := bytes.IndexByte(text, '\n')
		line := text
		if i >= 0 {
			line = text[:i+1]
		}
		text = text[len(line):]
		switch {
		case !mmdf && bytes.HasPrefix(line, []byte("From ")):
			out.WriteByte('>')
		case mmdf && bytes.HasPrefix(line, []byte("\x01\x01\x01\x01")):
			line = bytes.TrimLeft(line, "\x01")
		}
		if header && (len(line) == 0 || isBlank(line) || string(line) == "\r") {
			continue
		}
		out.Write(line)
	}
}

// sender is the envelope sender for the From line.
func sender(h []byte) string {
	for _, key := range []string{"Return-Path", "From"} {
		var val string
		for _, line := range bytes.Split(h, []byte("\n")) {
			if strings.EqualFold(headerName(line), key) {
				val = string(line[bytes.IndexByte(line, ':')+1:])
				break
			}
		}
		if i := strings.LastIndexByte(val, '<'); i >= 0 {
			val = val[i+1:]
			if j := strings.IndexByte(val, '>'); j >= 0 {
				val = val[:j]
			}
		}
		if val = strings.TrimSpace(val); val != "" && !strings.ContainsAny(val, " \t") {
			return val
		}
	}
	return "MAILER-DAEMON"
}

// Close writes what waits and closes the file. As c-client at the end of
// a session, it marks the messages it has seen as old ("Status: O"), so
// Pine no longer shows them as new. A file where all are old stays as it is.
func (b *Box) Close() error {
	if !b.ro {
		for _, m := range b.msgs {
			if !m.pseudo && !m.removed && !m.old {
				m.mkOld = true
			}
		}
	}
	err := b.Sync()
	if b.f != nil {
		if cerr := b.f.Close(); err == nil {
			err = cerr
		}
		b.f = nil
	}
	return err
}
