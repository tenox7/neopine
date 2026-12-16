// Package mix is Alpine's MIX mailbox format, as c-client writes it. A
// MIX mailbox is a directory:
//
//	.mixmeta    sequence, UID validity, last UID, current message file, keywords
//	.mixindex   sequence, then one record a message: UID, date, size, place
//	.mixstatus  sequence, then one record a message: UID, flags, modseq
//	.mixXXXXXXXX message files: a ":msg:" record, then the message text
//
// Each of the three small files starts with a sequence number that grows
// on every change, so readers know to read it again. Locks are flock:
// shared on .mixmeta while the mailbox is open, exclusive on .mixindex to
// add or remove messages, exclusive on .mixstatus to change flags.
package mix

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

func init() { local.Register(format{}) }

const (
	mixName  = ".mix"
	metaFile = ".mixmeta"
	idxFile  = ".mixindex"
	statFile = ".mixstatus"
	msgTok   = ":msg:"
	// dataRoll: a message file this big gets no more messages (c-client
	// MIXDATAROLL).
	dataRoll = 1 << 20
	// metaMax: c-client refuses a bigger metadata file.
	metaMax = 1<<20 - 1
)

type format struct{}

func (format) Name() string { return "mix" }
func (format) Dir() bool    { return true }

// Detect: a directory with a .mixmeta file, as c-client's mix_isvalid.
func (format) Detect(path string, _ []byte) bool {
	fi, err := os.Stat(filepath.Join(path, metaFile))
	return err == nil && fi.Mode().IsRegular()
}

// Create makes a mailbox as mix_create does: metadata, empty index and
// status, and an empty first message file named by the time.
func (format) Create(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	now := uint32(time.Now().Unix())
	meta := seqLine(now) + fmt.Sprintf("V%08x\r\nL%08x\r\nN%08x\r\n", now, 0, now)
	files := []struct {
		name string
		data string
	}{{metaFile, meta}, {idxFile, ""}, {statFile, ""}, {dataName(now), ""}}
	for _, f := range files {
		if err := writeNew(filepath.Join(path, f.name), f.data); err != nil {
			return err
		}
	}
	return nil
}

func writeNew(path, data string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Delete removes the mailbox as mix_delete does: only when nobody has it
// open (exclusive lock on .mixmeta), then every .mix file, then the
// directory. A directory that still holds subfolders or other files stays.
// Normalize returns raw as Read gives it back after Append.
func (format) Normalize(raw []byte) []byte { return crlf(raw) }

func (format) Delete(path string) error {
	meta := filepath.Join(path, metaFile)
	f, err := os.OpenFile(meta, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if ok, err := flock(f, true); err != nil || !ok {
		return fmt.Errorf("%s: %w", path, local.ErrLocked)
	}
	if err := os.Remove(meta); err != nil {
		return err
	}
	ents, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), mixName) && !e.IsDir() {
			if err := os.Remove(filepath.Join(path, e.Name())); err != nil {
				return err
			}
		}
	}
	_ = os.Remove(path) // fails when subfolders stay: wanted
	return nil
}

func (format) Open(path string, _ local.Options) (local.Mailbox, error) {
	b := &Box{dir: path, byUID: map[mail.UID]*entry{}}
	f, err := os.OpenFile(filepath.Join(path, metaFile), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrPermission) {
		f, err = os.Open(filepath.Join(path, metaFile))
		b.ro = err == nil
	}
	if err != nil {
		return nil, err
	}
	// The shared lock tells other programs the mailbox is open, so they
	// neither delete it nor compact its message files.
	if err := waitLock(f, false); err != nil {
		f.Close()
		return nil, err
	}
	b.mfd = f
	return b, nil
}

// --- file names, records ---

func dataName(n uint32) string {
	if n == 0 {
		return mixName // the experimental versions of MIX
	}
	return fmt.Sprintf("%s%08x", mixName, n)
}

func seqLine(seq uint32) string { return fmt.Sprintf("S%08x\r\n", seq) }

// modseq is c-client's mix_modseq: the time now, but always more than old.
func modseq(old uint32) uint32 {
	n := uint32(time.Now().Unix())
	if n <= old {
		n = old + 1
	}
	return n
}

// records splits a file into its non-empty lines, without CR LF.
func records(data []byte) []string {
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSuffix(l, "\r")
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// readSeq reads the sequence record that starts a file. An empty file
// has sequence 1, as in mix_read_sequence.
func readSeq(recs []string) (uint32, []string, error) {
	if len(recs) == 0 {
		return 1, nil, nil
	}
	r := recs[0]
	if len(r) < 2 || r[0] != 'S' {
		return 0, nil, fmt.Errorf("bad sequence record %q", r)
	}
	n, err := strconv.ParseUint(r[1:], 16, 32)
	if err != nil {
		return 0, nil, fmt.Errorf("bad sequence record %q", r)
	}
	return uint32(n), recs[1:], nil
}

// fields splits ":a:b:c:" into a, b, c (and any expansion values).
func fields(r string) ([]string, bool) {
	if !strings.HasPrefix(r, ":") || !strings.HasSuffix(r, ":") || len(r) < 2 {
		return nil, false
	}
	return strings.Split(r[1:len(r)-1], ":"), true
}

func hex32(s string) (uint32, bool) {
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	return uint32(n), err == nil
}

// mixDate is the index and message record date: yyyymmddhhmmss+zzzz.
func mixDate(t time.Time) string {
	_, off := t.Zone()
	sign := byte('+')
	if off < 0 {
		sign, off = '-', -off
	}
	return fmt.Sprintf("%04d%02d%02d%02d%02d%02d%c%02d%02d", t.Year(), int(t.Month()), t.Day(),
		t.Hour(), t.Minute(), t.Second(), sign, off/3600, off%3600/60)
}

func parseMixDate(s string) (time.Time, bool) {
	if len(s) != 19 || (s[14] != '+' && s[14] != '-') {
		return time.Time{}, false
	}
	for i, c := range s {
		if i != 14 && (c < '0' || c > '9') {
			return time.Time{}, false
		}
	}
	n := func(i, j int) int { v, _ := strconv.Atoi(s[i:j]); return v }
	off := n(15, 17)*3600 + n(17, 19)*60
	if s[14] == '-' {
		off = -off
	}
	loc := time.FixedZone("", off)
	return time.Date(n(0, 4), time.Month(n(4, 6)), n(6, 8), n(8, 10), n(10, 12), n(12, 14), 0, loc), true
}

// --- the mailbox ---

// entry is one message: its index record and its status record.
type entry struct {
	uid  uint32 // the MIX UID
	date string // as in the index, written back the same
	size uint32 // message size
	file uint32 // message file number
	pos  uint32 // offset of its :msg: record in the file
	hpos uint32 // from pos to the message text
	hsiz uint32 // header size, blank line included
	uf   uint32 // user flags (keyword bits)
	sf   uint32 // system flags, fOLD too
	mod  uint32 // modseq
}

// Box is an open MIX mailbox.
type Box struct {
	dir string
	ro  bool
	mfd *os.File // .mixmeta, shared lock while open

	metaSeq, idxSeq, statSeq uint32
	validity, last, newmsg   uint32
	keywords                 []string

	ents  []*entry // index order: UIDs grow
	byUID map[mail.UID]*entry
	base  mail.UID // session UID = base + MIX UID; grows when UIDVALIDITY changes
	high  mail.UID // highest session UID given

	dfd   *os.File // the message file open for reading
	dfile uint32
}

func (b *Box) ReadOnly() bool { return b.ro }

func (b *Box) sessionUID(e *entry) mail.UID { return b.base + mail.UID(e.uid) }

// waitLock waits a while for an flock, as c-client does without limit.
func waitLock(f *os.File, exclusive bool) error {
	deadline := time.Now().Add(local.LockTimeout)
	for {
		ok, err := flock(f, exclusive)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: %w", f.Name(), local.ErrLocked)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// locked opens .mixindex and .mixstatus with their locks: shared to read,
// exclusive on the index to add or remove messages, exclusive on the
// status to change flags. Lock order as c-client: index, then status.
type locked struct {
	idx, stat *os.File
}

func (l *locked) close() {
	for _, f := range []*os.File{l.stat, l.idx} {
		if f != nil {
			funlock(f)
			f.Close()
		}
	}
}

func (b *Box) lock(idxEx, statEx bool) (*locked, error) {
	l := &locked{}
	open := func(name string, ex bool) (*os.File, error) {
		flag := os.O_RDONLY
		if ex {
			flag = os.O_RDWR
		}
		f, err := os.OpenFile(filepath.Join(b.dir, name), flag, 0)
		if err != nil {
			return nil, err
		}
		if err := waitLock(f, ex); err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	var err error
	if l.idx, err = open(idxFile, idxEx); err != nil {
		return nil, err
	}
	if l.stat, err = open(statFile, statEx); err != nil {
		l.close()
		return nil, err
	}
	return l, nil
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

// refresh reads the metadata, index and status again when their
// sequence changed. The caller holds the index and status locks.
func (b *Box) refresh(l *locked) error {
	meta, err := readAll(b.mfd)
	if err != nil {
		return err
	}
	if len(meta) > metaMax {
		return fmt.Errorf("%s: metadata file too big", b.dir)
	}
	recs := records(meta)
	mseq, recs, err := readSeq(recs)
	if err != nil {
		return fmt.Errorf("%s: metadata: %w", b.dir, err)
	}
	oldValidity := b.validity
	metaChanged := mseq != b.metaSeq
	if metaChanged {
		var kw []string
		for _, r := range recs {
			v := r[1:]
			switch r[0] {
			case 'V':
				n, ok := hex32(v)
				if !ok || n == 0 {
					return fmt.Errorf("%s: bad UIDVALIDITY record %q", b.dir, r)
				}
				b.validity = n
			case 'L':
				n, ok := hex32(v)
				if !ok {
					return fmt.Errorf("%s: bad UIDLAST record %q", b.dir, r)
				}
				b.last = n
			case 'N':
				n, ok := hex32(v)
				if !ok {
					return fmt.Errorf("%s: bad message file record %q", b.dir, r)
				}
				b.newmsg = n
			case 'K':
				kw = strings.Split(v, " ")
				if len(kw) > 30 {
					kw = kw[:30]
				}
			}
		}
		b.keywords, b.metaSeq = kw, mseq
	}
	if oldValidity != 0 && b.validity != oldValidity {
		b.base = b.high // a new mailbox under the same name: new UIDs
	}

	data, err := readAll(l.idx)
	if err != nil {
		return err
	}
	iseq, irecs, err := readSeq(records(data))
	if err != nil {
		return fmt.Errorf("%s: index: %w", b.dir, err)
	}
	idxChanged := iseq != b.idxSeq || b.validity != oldValidity
	if idxChanged {
		old := map[uint32]*entry{}
		for _, e := range b.ents {
			old[e.uid] = e
		}
		ents := make([]*entry, 0, len(irecs))
		for _, r := range irecs {
			f, ok := fields(r)
			if !ok || len(f) < 7 {
				return fmt.Errorf("%s: bad index record %q", b.dir, r)
			}
			e := &entry{date: f[1]}
			var ok1, ok2, ok3, ok4, ok5, ok6 bool
			e.uid, ok1 = hex32(f[0])
			e.size, ok2 = hex32(f[2])
			e.file, ok3 = hex32(f[3])
			e.pos, ok4 = hex32(f[4])
			e.hpos, ok5 = hex32(f[5])
			e.hsiz, ok6 = hex32(f[6])
			if _, okd := parseMixDate(e.date); !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && okd) || e.uid == 0 {
				return fmt.Errorf("%s: bad index record %q", b.dir, r)
			}
			if o := old[e.uid]; o != nil {
				e.uf, e.sf, e.mod = o.uf, o.sf, o.mod
			}
			ents = append(ents, e)
		}
		b.ents, b.idxSeq = ents, iseq
	}

	data, err = readAll(l.stat)
	if err != nil {
		return err
	}
	sseq, srecs, err := readSeq(records(data))
	if err != nil {
		return fmt.Errorf("%s: status: %w", b.dir, err)
	}
	if sseq != b.statSeq || idxChanged {
		byMix := make(map[uint32]*entry, len(b.ents))
		for _, e := range b.ents {
			byMix[e.uid] = e
		}
		for _, r := range srecs {
			f, ok := fields(r)
			if !ok || len(f) < 4 {
				continue // c-client fixes a bad record at its next write
			}
			uid, ok1 := hex32(f[0])
			uf, ok2 := hex32(f[1])
			sf, ok3 := hex32(f[2])
			mod, ok4 := hex32(f[3])
			if e := byMix[uid]; e != nil && ok1 && ok2 && ok3 && ok4 {
				e.uf, e.sf, e.mod = uf, sf, mod
			}
		}
		b.statSeq = sseq
	}

	b.byUID = make(map[mail.UID]*entry, len(b.ents))
	for _, e := range b.ents {
		u := b.sessionUID(e)
		b.byUID[u] = e
		if u > b.high {
			b.high = u
		}
	}
	return nil
}

func (b *Box) flags(e *entry) mail.Flags {
	fs := local.FromSysFlags(uint(e.sf))
	local.AddUserFlags(fs, e.uf, b.keywords)
	return fs
}

// Scan reads the mailbox again when another program changed it.
func (b *Box) Scan() ([]local.Msg, error) {
	l, err := b.lock(false, false)
	if err != nil {
		return nil, err
	}
	err = b.refresh(l)
	l.close()
	if err != nil {
		return nil, err
	}
	out := make([]local.Msg, 0, len(b.ents))
	for _, e := range b.ents {
		d, _ := parseMixDate(e.date)
		out = append(out, local.Msg{UID: b.sessionUID(e), Flags: b.flags(e), Date: d, Size: int64(e.size)})
	}
	return out, nil
}

func (b *Box) get(uid mail.UID) (*entry, error) {
	e := b.byUID[uid]
	if e == nil {
		if _, err := b.Scan(); err != nil { // not seen yet: read again
			return nil, err
		}
		e = b.byUID[uid]
	}
	if e == nil {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return e, nil
}

// record reads the :msg: record and the header of a message, checked as
// mix_header does: the UID and size must match the index.
func (b *Box) record(e *entry) ([]byte, error) {
	if b.dfd == nil || b.dfile != e.file {
		if b.dfd != nil {
			b.dfd.Close()
			b.dfd = nil
		}
		f, err := os.Open(filepath.Join(b.dir, dataName(e.file)))
		if err != nil {
			return nil, err
		}
		b.dfd, b.dfile = f, e.file
	}
	// The index gives the sizes: check them against the file before
	// making a buffer that big.
	fi, err := b.dfd.Stat()
	if err != nil {
		return nil, err
	}
	if end := int64(e.pos) + int64(e.hpos); end+int64(e.hsiz) > fi.Size() || end+int64(e.size) > fi.Size() || e.hsiz > e.size {
		return nil, fmt.Errorf("%s: message UID %x runs past the end of its file", b.dir, e.uid)
	}
	buf := make([]byte, int(e.hpos)+int(e.hsiz))
	if _, err := b.dfd.ReadAt(buf, int64(e.pos)); err != nil {
		return nil, fmt.Errorf("%s: message UID %x: %w", b.dir, e.uid, err)
	}
	rec := buf[:e.hpos]
	f, ok := fields(strings.TrimRight(string(rec), "\r\n"))
	if !bytes.HasPrefix(rec, []byte(msgTok)) || !ok || len(f) < 4 {
		return nil, fmt.Errorf("%s: bad message record for UID %x", b.dir, e.uid)
	}
	if uid, ok := hex32(f[1]); !ok || uid != e.uid {
		return nil, fmt.Errorf("%s: message record UID %q is not %x", b.dir, f[1], e.uid)
	}
	return buf, nil
}

// Header returns the header of a message, blank line included.
func (b *Box) Header(uid mail.UID) ([]byte, error) {
	e, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	buf, err := b.record(e)
	if err != nil {
		return nil, err
	}
	return buf[e.hpos:], nil
}

// Read returns the whole message text.
func (b *Box) Read(uid mail.UID) ([]byte, error) {
	e, err := b.get(uid)
	if err != nil {
		return nil, err
	}
	if _, err := b.record(e); err != nil {
		return nil, err
	}
	buf := make([]byte, e.size)
	if _, err := b.dfd.ReadAt(buf, int64(e.pos)+int64(e.hpos)); err != nil {
		return nil, fmt.Errorf("%s: message UID %x: %w", b.dir, e.uid, err)
	}
	return buf, nil
}

// --- writing ---

// writeFile writes a small MIX file in place, as c-client does (other
// programs hold locks on it, so it is never replaced). With grow, it first
// makes the file big enough with zeros, so a full disk cannot leave it
// half written (c-client's "expansion check").
func writeFile(f *os.File, data []byte, grow bool) error {
	if grow {
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if n := int64(len(data)) - fi.Size(); n > 0 {
			if _, err := f.WriteAt(make([]byte, n), fi.Size()); err != nil {
				_ = f.Truncate(fi.Size())
				return err
			}
			if err := f.Sync(); err != nil {
				return err
			}
		}
	}
	if _, err := f.WriteAt(data, 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(data))); err != nil {
		return err
	}
	return f.Sync()
}

// writeMeta is mix_meta_update: a new sequence, then V, L, N and K.
// The index must be locked.
func (b *Box) writeMeta() error {
	b.metaSeq = modseq(b.metaSeq)
	s := seqLine(b.metaSeq) + fmt.Sprintf("V%08x\r\nL%08x\r\nN%08x\r\n", b.validity, b.last, b.newmsg)
	if len(b.keywords) > 0 {
		s += "K" + strings.Join(b.keywords, " ") + "\r\n"
	}
	return writeFile(b.mfd, []byte(s), false)
}

// writeIndex is mix_index_update.
func (b *Box) writeIndex(f *os.File, grow bool) error {
	var s strings.Builder
	s.WriteString(seqLine(b.idxSeq))
	for _, e := range b.ents {
		fmt.Fprintf(&s, ":%08x:%s:%08x:%08x:%08x:%08x:%08x:\r\n", e.uid, e.date, e.size, e.file, e.pos, e.hpos, e.hsiz)
	}
	return writeFile(f, []byte(s.String()), grow)
}

// writeStatus is mix_status_update.
func (b *Box) writeStatus(f *os.File, grow bool) error {
	var s strings.Builder
	s.WriteString(seqLine(b.statSeq))
	for _, e := range b.ents {
		if e.mod == 0 {
			e.mod = b.statSeq
		}
		fmt.Fprintf(&s, ":%08x:%08x:%04x:%08x:\r\n", e.uid, e.uf, e.sf, e.mod)
	}
	return writeFile(f, []byte(s.String()), grow)
}

// SetFlags changes flags and writes the status file, as mix_flag does.
// In a read-only mailbox the flags change only while NeoPine runs.
func (b *Box) SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error {
	if b.ro {
		return b.setFlags(uids, flags, add, 0)
	}
	l, err := b.lock(false, true)
	if err != nil {
		return err
	}
	defer l.close()
	if err := b.refresh(l); err != nil {
		return err
	}
	nkw := len(b.keywords)
	seq := modseq(b.statSeq)
	if err := b.setFlags(uids, flags, add, seq); err != nil {
		return err
	}
	if len(b.keywords) > nkw {
		if err := b.writeMeta(); err != nil {
			return err
		}
	}
	b.statSeq = seq
	return b.writeStatus(l.stat, false)
}

func (b *Box) setFlags(uids []mail.UID, flags []mail.Flag, add bool, seq uint32) error {
	for _, uid := range uids {
		if b.byUID[uid] == nil {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
	}
	for _, uid := range uids {
		e := b.byUID[uid]
		fs := b.flags(e)
		for _, f := range flags {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		sf := uint32(local.SysFlags(fs)) | e.sf&local.FOld
		uf := local.UserFlags(fs, &b.keywords)
		if sf != e.sf || uf != e.uf {
			e.sf, e.uf = sf, uf
			if seq != 0 {
				e.mod = seq
			}
		}
	}
	return nil
}

// crlf gives the message CR LF line ends, as c-client keeps messages.
func crlf(raw []byte) []byte {
	out := make([]byte, 0, len(raw)+len(raw)/32)
	for i, c := range raw {
		if c == '\n' && (i == 0 || raw[i-1] != '\r') {
			out = append(out, '\r')
		}
		out = append(out, c)
	}
	return out
}

// Append adds a message as mix_append does: the text to the current
// message file (a new one past 1 MB), then metadata (new last UID),
// index and status, each synced.
func (b *Box) Append(raw []byte, flags mail.Flags, date time.Time) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.dir)
	}
	raw = crlf(raw)
	if len(raw) == 0 {
		return fmt.Errorf("%s: empty message", b.dir)
	}
	l, err := b.lock(true, true)
	if err != nil {
		return err
	}
	defer l.close()
	if err := b.refresh(l); err != nil {
		return err
	}
	// More than all three: an index written again under its old number
	// is not read by other programs, and their next write drops the
	// new message.
	seq := modseq(max(b.metaSeq, b.idxSeq, b.statSeq))
	e := &entry{uid: b.last + 1, date: mixDate(local.CleanDate(date)), size: uint32(len(raw)), mod: seq}
	rec := fmt.Sprintf("%s%08x:%s:%08x:\r\n", msgTok, e.uid, e.date, e.size)
	e.hpos = uint32(len(rec))
	e.hsiz = e.size
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		e.hsiz = uint32(i + 4)
	}
	fs := flags.Clone()
	e.sf = uint32(local.SysFlags(fs))       // not fOLD: recent for the next reader
	e.uf = local.UserFlags(fs, &b.keywords) // new keywords go in the metadata below

	df, off, err := b.dataOpen(int64(len(rec) + len(raw)))
	if err != nil {
		return err
	}
	e.file, e.pos = b.newmsg, uint32(off)
	data := append([]byte(rec), raw...)
	if _, err := df.WriteAt(data, off); err != nil {
		_ = df.Truncate(off)
		df.Close()
		return err
	}
	if err := df.Sync(); err != nil {
		_ = df.Truncate(off)
		df.Close()
		return err
	}
	df.Close()

	b.last = e.uid
	b.ents = append(b.ents, e)
	b.metaSeq, b.idxSeq, b.statSeq = seq, seq, seq
	if err := b.writeMeta(); err != nil {
		return err
	}
	if err := b.writeIndex(l.idx, true); err != nil {
		return err
	}
	if err := b.writeStatus(l.stat, true); err != nil {
		return err
	}
	u := b.sessionUID(e)
	b.byUID[u] = e
	if u > b.high {
		b.high = u
	}
	return nil
}

// dataOpen is mix_data_open: the current message file when the new text
// fits, else a new file named by a new sequence. It returns the file and
// where to write.
func (b *Box) dataOpen(need int64) (*os.File, int64, error) {
	curend := int64(0)
	if n := len(b.ents); n > 0 && b.ents[n-1].file == b.newmsg {
		e := b.ents[n-1]
		curend = int64(e.pos) + int64(e.hpos) + int64(e.size)
	}
	flag := os.O_RDWR
	if curend == 0 {
		flag |= os.O_CREATE
	}
	mode := os.FileMode(0o600)
	f, err := os.OpenFile(filepath.Join(b.dir, dataName(b.newmsg)), flag, mode)
	if err == nil {
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		mode = fi.Mode().Perm()
		if curend <= fi.Size() && (fi.Size() == 0 || fi.Size()+need <= dataRoll) {
			return f, fi.Size(), nil
		}
		f.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, err
	}
	for i := 0; i < 1000; i++ { // roll to a new file
		b.newmsg = modseq(b.newmsg)
		f, err := os.OpenFile(filepath.Join(b.dir, dataName(b.newmsg)), os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
		if err == nil {
			return f, 0, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, 0, err
		}
	}
	return nil, 0, fmt.Errorf("%s: cannot make a new message file", b.dir)
}

// Remove drops messages from the index and status, as mix_expunge does.
// Their text stays in the message files until c-client compacts them.
func (b *Box) Remove(uids []mail.UID) error {
	if b.ro {
		return fmt.Errorf("%s: read-only", b.dir)
	}
	l, err := b.lock(true, true)
	if err != nil {
		return err
	}
	defer l.close()
	if err := b.refresh(l); err != nil {
		return err
	}
	gone := map[*entry]bool{}
	for _, uid := range uids {
		e := b.byUID[uid]
		if e == nil {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
		gone[e] = true
	}
	if len(gone) == 0 {
		return nil
	}
	keep := b.ents[:0:0]
	for _, e := range b.ents {
		if !gone[e] {
			keep = append(keep, e)
		}
	}
	b.ents = keep
	for _, uid := range uids {
		delete(b.byUID, uid)
	}
	b.idxSeq = modseq(b.idxSeq)
	if err := b.writeIndex(l.idx, false); err != nil {
		return err
	}
	b.statSeq = modseq(b.statSeq)
	return b.writeStatus(l.stat, false)
}

// Sync does nothing: MIX writes at once.
func (b *Box) Sync() error { return nil }

// Close drops the shared lock.
func (b *Box) Close() error {
	if b.dfd != nil {
		b.dfd.Close()
		b.dfd = nil
	}
	if b.mfd != nil {
		funlock(b.mfd)
		err := b.mfd.Close()
		b.mfd = nil
		return err
	}
	return nil
}
