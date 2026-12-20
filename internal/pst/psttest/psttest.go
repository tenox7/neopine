// Package psttest writes small Outlook data files (.pst, MS-PST) for
// tests: folders, messages, recipients and attachments. It writes the
// old 32-bit kind (ANSI) and the 64-bit kind (Unicode), with or without
// the two encodings of data blocks.
//
// It writes only what a reader needs: no free maps, no search index.
package psttest

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"sort"
	"time"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"

	"github.com/tenox7/neopine/internal/pst"
)

// File describes an Outlook data file.
type File struct {
	Folders []*Folder
}

// Folder is one folder with its messages and folders.
type Folder struct {
	Name     string
	Class    string // "IPF.Note" when empty
	Messages []*Message
	Folders  []*Folder
}

// Address is a sender or recipient. Type "EX" makes an address of an
// Exchange system: Email is then not an internet address.
type Address struct {
	Name, Email, Type string
	SMTP              string // the internet address beside an EX address
	Kind              int    // 1 To (also when 0), 2 Cc, 3 Bcc
}

// Message is one item.
type Message struct {
	Class     string // "IPM.Note" when empty
	Subject   string
	Prefix    bool // put Outlook's mark for "RE: " in front of the subject
	From      Address
	To        []Address
	Headers   string // the stored internet header
	Text      string
	HTML      string
	RTF       []byte // a compressed RTF stream
	Date      time.Time
	Unread    bool
	Draft     bool
	Flagged   bool
	Replied   bool
	MessageID string
	Codepage  int // of the HTML bytes (PidTagInternetCodepage); 0 = not set
	Attach    []*Attachment
}

// Attachment is one attachment: a file, or a message when Message is
// set.
type Attachment struct {
	Name, Type, CID string
	Data            []byte
	Hidden          bool
	Message         *Message
}

// Options choose the kind of file.
type Options struct {
	ANSI  bool // the 32-bit kind of Outlook 97-2002
	Crypt byte // 0 none, 1 permute, 2 cyclic
	// Block is the most data in one block; 0 is the real limit (about
	// 8 KB). A small value makes trees of blocks from little data.
	Block int
	// NoTop leaves the top of the mail folders out of the store, as an
	// .ost file has it.
	NoTop bool
}

var le = binary.LittleEndian

type block struct {
	bid uint64
	off int64
	n   int
}

type nodeEnt struct {
	nid       uint32
	data, sub uint64
	parent    uint32
}

type writer struct {
	o      Options
	buf    bytes.Buffer
	blocks []block
	nodes  []nodeEnt
	nextB  uint64
	nextP  uint64
	r, i   [256]byte // the permute tables
	s      [256]byte
}

func (w *writer) idw() int {
	if w.o.ANSI {
		return 4
	}
	return 8
}

func (w *writer) putID(b []byte, v uint64) []byte {
	if w.o.ANSI {
		return le.AppendUint32(b, uint32(v))
	}
	return le.AppendUint64(b, v)
}

// maxBlock is the most data in one block.
func (w *writer) maxBlock() int {
	if w.o.Block > 0 {
		return w.o.Block
	}
	if w.o.ANSI {
		return 8192 - 12
	}
	return 8192 - 16
}

func crc(b []byte) uint32 { return ^crc32.Update(0xFFFFFFFF, crc32.IEEETable, b) }

func sig(off int64, bid uint64) uint16 {
	v := uint64(off) ^ bid
	return uint16(v>>16) ^ uint16(v)
}

func (w *writer) align(n int) {
	for w.buf.Len()%n != 0 {
		w.buf.WriteByte(0)
	}
}

// put writes one block and returns its ID.
func (w *writer) put(data []byte, internal bool) uint64 {
	w.nextB += 4
	bid := w.nextB
	if internal {
		bid |= 2
	} else {
		data = w.encode(data, uint32(bid))
	}
	w.align(64)
	off := int64(w.buf.Len())
	w.buf.Write(data)
	trailer := 16
	if w.o.ANSI {
		trailer = 12
	}
	for (w.buf.Len()+trailer)%64 != 0 {
		w.buf.WriteByte(0)
	}
	var t []byte
	t = le.AppendUint16(t, uint16(len(data)))
	t = le.AppendUint16(t, sig(off, bid))
	if w.o.ANSI {
		t = le.AppendUint32(t, uint32(bid))
		t = le.AppendUint32(t, crc(data))
	} else {
		t = le.AppendUint32(t, crc(data))
		t = le.AppendUint64(t, bid)
	}
	w.buf.Write(t)
	w.blocks = append(w.blocks, block{bid: bid, off: off, n: len(data)})
	return bid
}

func (w *writer) encode(data []byte, key uint32) []byte {
	out := append([]byte(nil), data...)
	switch w.o.Crypt {
	case 1:
		for i, c := range out {
			out[i] = w.r[c]
		}
	case 2:
		k := uint16(key ^ key>>16)
		for i, c := range out {
			c += byte(k)
			c = w.r[c]
			c += byte(k >> 8)
			c = w.s[c]
			c -= byte(k >> 8)
			c = w.i[c]
			c -= byte(k)
			out[i] = c
			k++
		}
	}
	return out
}

// list writes a list of blocks (XBLOCK, and XXBLOCK when one list is
// not enough) and returns its ID.
func (w *writer) list(bids []uint64, total int, level byte) uint64 {
	per := (w.maxBlock() - 8) / w.idw()
	if per < 2 {
		per = 2
	}
	if len(bids) > per {
		var lists []uint64
		for len(bids) > 0 {
			n := min(per, len(bids))
			lists = append(lists, w.list(bids[:n], 0, level))
			bids = bids[n:]
		}
		return w.list(lists, total, level+1)
	}
	b := []byte{1, level}
	b = le.AppendUint16(b, uint16(len(bids)))
	b = le.AppendUint32(b, uint32(total))
	for _, id := range bids {
		b = w.putID(b, id)
	}
	return w.put(b, true)
}

// tree writes data as a tree of blocks: 0 for no data.
func (w *writer) tree(parts [][]byte) uint64 {
	switch len(parts) {
	case 0:
		return 0
	case 1:
		return w.put(parts[0], false)
	}
	var bids []uint64
	total := 0
	for _, p := range parts {
		bids = append(bids, w.put(p, false))
		total += len(p)
	}
	return w.list(bids, total, 1)
}

func (w *writer) data(b []byte) uint64 {
	var parts [][]byte
	for len(b) > 0 {
		n := min(w.maxBlock(), len(b))
		parts = append(parts, b[:n])
		b = b[n:]
	}
	return w.tree(parts)
}

type sub struct {
	nid       uint32
	data, sub uint64
}

// subs writes a subnode tree.
func (w *writer) subs(list []sub) uint64 {
	if len(list) == 0 {
		return 0
	}
	sort.Slice(list, func(i, j int) bool { return list[i].nid < list[j].nid })
	head := 8
	if w.o.ANSI {
		head = 4
	}
	per := max(2, (w.maxBlock()-head)/(3*w.idw()))
	leaf := func(part []sub) uint64 {
		b := []byte{2, 0}
		b = le.AppendUint16(b, uint16(len(part)))
		if !w.o.ANSI {
			b = le.AppendUint32(b, 0)
		}
		for _, s := range part {
			b = w.putID(b, uint64(s.nid))
			b = w.putID(b, s.data)
			b = w.putID(b, s.sub)
		}
		return w.put(b, true)
	}
	if len(list) <= per {
		return leaf(list)
	}
	b := []byte{2, 1, 0, 0}
	if !w.o.ANSI {
		b = le.AppendUint32(b, 0)
	}
	n := 0
	for len(list) > 0 {
		k := min(per, len(list))
		b = w.putID(b, uint64(list[0].nid))
		b = w.putID(b, leaf(list[:k]))
		list = list[k:]
		n++
	}
	le.PutUint16(b[2:], uint16(n))
	return w.put(b, true)
}

// heap builds the heap of one node (HN), with the subnodes that hold
// what is too large for it.
type heap struct {
	w      *writer
	client byte
	blocks [][]byte // finished blocks
	cur    []byte   // the block that fills now
	offs   []int    // where the items of cur begin; the last is its end
	subs   []sub
	nextS  uint32
}

func (w *writer) heap(client byte) *heap {
	h := &heap{w: w, client: client}
	h.start()
	return h
}

// maxItem is the most that one item of a heap holds.
func (h *heap) maxItem() int { return min(3580, h.w.maxBlock()/2) }

func (h *heap) start() {
	switch k := len(h.blocks); {
	case k == 0:
		h.cur = make([]byte, 12) // ibHnpm, 0xEC, client, root, fill
		h.cur[2], h.cur[3] = 0xEC, h.client
	case k%128 == 8:
		h.cur = make([]byte, 66) // ibHnpm, fill levels
	default:
		h.cur = make([]byte, 2)
	}
	h.offs = []int{len(h.cur)}
}

func (h *heap) close() {
	if len(h.cur)%2 != 0 {
		h.cur = append(h.cur, 0)
	}
	le.PutUint16(h.cur, uint16(len(h.cur)))
	n := len(h.offs) - 1
	h.cur = le.AppendUint16(h.cur, uint16(n))
	h.cur = le.AppendUint16(h.cur, 0)
	for _, o := range h.offs {
		h.cur = le.AppendUint16(h.cur, uint16(o))
	}
	h.blocks = append(h.blocks, h.cur)
}

// alloc puts an item in the heap and returns its number (HID).
func (h *heap) alloc(b []byte) uint32 {
	need := len(h.cur) + len(b) + 1 + 4 + 2*(len(h.offs)+1)
	if need > h.w.maxBlock() && len(h.offs) > 1 {
		h.close()
		h.start()
	}
	h.cur = append(h.cur, b...)
	h.offs = append(h.offs, len(h.cur))
	return uint32(len(h.offs)-1)<<5 | uint32(len(h.blocks))<<16
}

// value stores a value and returns what names it (HNID): a place in
// the heap, or a subnode when it is large. No value is 0.
func (h *heap) value(b []byte) uint32 {
	if len(b) == 0 {
		return 0
	}
	if len(b) <= h.maxItem() {
		return h.alloc(b)
	}
	return h.node(h.w.data(b), 0, 0x1F)
}

// node adds a subnode and returns its ID.
func (h *heap) node(data, subs uint64, typ uint32) uint32 {
	h.nextS++
	nid := (0x400+h.nextS)<<5 | typ
	h.subs = append(h.subs, sub{nid: nid, data: data, sub: subs})
	return nid
}

// finish writes the heap and its subnodes.
func (h *heap) finish(root uint32) (data, subs uint64) {
	h.close()
	le.PutUint32(h.blocks[0][4:], root)
	return h.w.tree(h.blocks), h.w.subs(h.subs)
}

// bth writes a B-tree of one level into the heap and returns the place
// of its header.
func (h *heap) bth(keySize, dataSize int, recs []byte) uint32 {
	root := uint32(0)
	if len(recs) > 0 {
		root = h.alloc(recs)
	}
	hdr := []byte{0xB5, byte(keySize), byte(dataSize), 0}
	return h.alloc(le.AppendUint32(hdr, root))
}

// Property types.
const (
	tInt32   = 0x0003
	tBool    = 0x000B
	tObject  = 0x000D
	tInt64   = 0x0014
	tString8 = 0x001E
	tUnicode = 0x001F
	tTime    = 0x0040
	tBinary  = 0x0102
	tText    = 0xFFFF // tString8 or tUnicode, as the file is
)

type prop struct {
	id, typ uint16
	val     []byte
}

func num(id uint16, v int) prop { return prop{id, tInt32, le.AppendUint32(nil, uint32(v))} }
func flag(id uint16, on bool) prop {
	v := []byte{0, 0, 0, 0}
	if on {
		v[0] = 1
	}
	return prop{id, tBool, v}
}
func str(id uint16, s string) prop { return prop{id, tText, []byte(s)} }
func bin(id uint16, b []byte) prop { return prop{id, tBinary, b} }
func when(id uint16, t time.Time) prop {
	return prop{id, tTime, le.AppendUint64(nil, uint64(t.UnixNano()/100+116444736000000000))}
}

// text gives the type and the bytes of a text value in this file.
func (w *writer) text(s string) (uint16, []byte) {
	if w.o.ANSI {
		b, err := charmap.Windows1252.NewEncoder().Bytes([]byte(s))
		if err != nil {
			b = []byte(s)
		}
		return tString8, b
	}
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = le.AppendUint16(b, u)
	}
	return tUnicode, b
}

// props writes a property list into a heap and returns its root.
func (h *heap) props(ps []prop) uint32 {
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].id < ps[j].id })
	var recs []byte
	for _, p := range ps {
		typ, val := p.typ, p.val
		if typ == tText {
			typ, val = h.w.text(string(val))
		}
		recs = le.AppendUint16(recs, p.id)
		recs = le.AppendUint16(recs, typ)
		switch typ {
		case tInt32, tBool:
			recs = append(recs, val[:4]...)
		default:
			recs = le.AppendUint32(recs, h.value(val))
		}
	}
	return h.bth(2, 6, recs)
}

// row is one row of a table: its number and its cells.
type row struct {
	id    uint32
	cells []prop
}

// table writes a table into a heap and returns its root. cols are the
// columns (the two that every table has are added).
func (h *heap) table(cols []prop, rows []row) uint32 {
	cols = append([]prop{{0x67F2, tInt32, nil}, {0x67F3, tInt32, nil}}, cols...)
	for i := range cols {
		if cols[i].typ == tText {
			cols[i].typ, _ = h.w.text("")
		}
	}
	size := func(t uint16) int {
		switch t {
		case tBool:
			return 1
		case tInt64, tTime:
			return 8
		}
		return 4
	}
	type col struct {
		prop
		off, size, bit int
	}
	layout := make([]col, len(cols))
	off := 0
	var ends [4]int
	for pass, want := range []func(int) bool{func(n int) bool { return n >= 4 }, func(n int) bool { return n == 2 }, func(n int) bool { return n == 1 }} {
		for i, c := range cols {
			if n := size(c.typ); want(n) {
				layout[i] = col{prop: c, off: off, size: n, bit: i}
				off += n
			}
		}
		ends[pass] = off
	}
	ends[3] = off + (len(cols)+7)/8
	rowSize := ends[3]
	// The rows.
	var matrix, index []byte
	sort.Slice(rows, func(i, j int) bool { return rows[i].id < rows[j].id })
	for n, r := range rows {
		b := make([]byte, rowSize)
		set := func(c col, v []byte) {
			copy(b[c.off:c.off+c.size], v)
			b[ends[2]+c.bit/8] |= 0x80 >> (c.bit % 8)
		}
		set(layout[0], le.AppendUint32(nil, r.id))
		set(layout[1], le.AppendUint32(nil, uint32(n+1)))
		for _, cell := range r.cells {
			for _, c := range layout {
				if c.id != cell.id {
					continue
				}
				val := cell.val
				switch c.typ {
				case tString8, tUnicode:
					_, val = h.w.text(string(val))
					fallthrough
				case tBinary:
					if len(val) == 0 {
						break
					}
					set(c, le.AppendUint32(nil, h.value(val)))
				default:
					set(c, val)
				}
			}
		}
		matrix = append(matrix, b...)
		index = le.AppendUint32(index, r.id)
		if h.w.o.ANSI {
			index = le.AppendUint16(index, uint16(n))
		} else {
			index = le.AppendUint32(index, uint32(n))
		}
	}
	idxSize := 4
	if h.w.o.ANSI {
		idxSize = 2
	}
	rowIndex := h.bth(4, idxSize, index)
	rowsAt := uint32(0)
	switch {
	case len(matrix) == 0:
	case len(matrix) <= h.maxItem():
		rowsAt = h.alloc(matrix)
	default:
		// A subnode: each block holds whole rows.
		per := max(1, h.w.maxBlock()/rowSize) * rowSize
		var parts [][]byte
		for m := matrix; len(m) > 0; {
			n := min(per, len(m))
			parts = append(parts, m[:n])
			m = m[n:]
		}
		rowsAt = h.node(h.w.tree(parts), 0, 0x1F)
	}
	info := []byte{0x7C, byte(len(cols))}
	for _, e := range ends {
		info = le.AppendUint16(info, uint16(e))
	}
	info = le.AppendUint32(info, rowIndex)
	info = le.AppendUint32(info, rowsAt)
	info = le.AppendUint32(info, 0)
	sorted := append([]col(nil), layout...)
	sort.Slice(sorted, func(i, j int) bool {
		return uint32(sorted[i].id)<<16|uint32(sorted[i].typ) < uint32(sorted[j].id)<<16|uint32(sorted[j].typ)
	})
	for _, c := range sorted {
		info = le.AppendUint16(info, c.typ)
		info = le.AppendUint16(info, c.id)
		info = le.AppendUint16(info, uint16(c.off))
		info = append(info, byte(c.size), byte(c.bit))
	}
	return h.alloc(info)
}

func (w *writer) addNode(nid uint32, data, subs uint64, parent uint32) {
	w.nodes = append(w.nodes, nodeEnt{nid: nid, data: data, sub: subs, parent: parent})
}

// propNode writes a node that is a property list.
func (w *writer) propNode(nid uint32, parent uint32, ps []prop) {
	h := w.heap(0xBC)
	data, subs := h.finish(h.props(ps))
	w.addNode(nid, data, subs, parent)
}

// tableNode writes a node that is a table.
func (w *writer) tableNode(nid uint32, cols []prop, rows []row) {
	h := w.heap(0x7C)
	data, subs := h.finish(h.table(cols, rows))
	w.addNode(nid, data, subs, 0)
}

var (
	hierarchyCols = []prop{{0x3001, tText, nil}, {0x3602, tInt32, nil}, {0x3603, tInt32, nil}, {0x360A, tBool, nil}, {0x3613, tText, nil}}
	contentsCols  = []prop{{0x0017, tInt32, nil}, {0x001A, tText, nil}, {0x0037, tText, nil}, {0x0039, tTime, nil},
		{0x0042, tText, nil}, {0x0057, tBool, nil}, {0x0E03, tText, nil}, {0x0E04, tText, nil}, {0x0E06, tTime, nil},
		{0x0E07, tInt32, nil}, {0x0E08, tInt32, nil}, {0x0E17, tInt32, nil}, {0x1081, tInt32, nil}, {0x1090, tInt32, nil}, {0x3008, tTime, nil}}
	recipientCols = []prop{{0x0C15, tInt32, nil}, {0x0E0F, tBool, nil}, {0x3001, tText, nil}, {0x3002, tText, nil},
		{0x3003, tText, nil}, {0x39FE, tText, nil}}
	attachmentCols = []prop{{0x0E20, tInt32, nil}, {0x3704, tText, nil}, {0x3705, tInt32, nil}, {0x370B, tInt32, nil}}
)

type ids struct{ folder, message uint32 }

func (m *Message) class() string {
	if m.Class == "" {
		return "IPM.Note"
	}
	return m.Class
}

func (m *Message) flags() int {
	f := 0
	if !m.Unread {
		f |= 0x01
	}
	if m.Draft {
		f |= 0x08
	}
	if len(m.Attach) > 0 {
		f |= 0x10
	}
	return f
}

func (m *Message) subject() string {
	if m.Prefix {
		return "\x01\x05" + m.Subject
	}
	return m.Subject
}

func (m *Message) displayTo() string {
	s := ""
	for _, a := range m.To {
		if a.Kind <= 1 {
			if s != "" {
				s += "; "
			}
			s += a.Name
		}
	}
	return s
}

func addrType(a Address) string {
	if a.Type != "" {
		return a.Type
	}
	return "SMTP"
}

// messageNode writes the heap and the subnodes of a message and returns
// where they are.
func (w *writer) messageNode(m *Message) (data, subs uint64) {
	h := w.heap(0xBC)
	ps := []prop{
		str(0x001A, m.class()), num(0x0017, 1), num(0x0E07, m.flags()),
		num(0x0E08, len(m.Text)+len(m.HTML)+100), when(0x3007, m.Date), when(0x3008, m.Date),
	}
	add := func(id uint16, s string) {
		if s != "" {
			ps = append(ps, str(id, s))
		}
	}
	add(0x0037, m.subject())
	add(0x007D, m.Headers)
	add(0x1000, m.Text)
	add(0x1035, m.MessageID)
	add(0x0E04, m.displayTo())
	add(0x0042, m.From.Name)
	add(0x0C1A, m.From.Name)
	if m.From.Email != "" || m.From.Type != "" {
		add(0x0064, addrType(m.From))
		add(0x0065, m.From.Email)
		add(0x0C1E, addrType(m.From))
		add(0x0C1F, m.From.Email)
	}
	add(0x5D01, m.From.SMTP) // only the sender has it: the reader takes it for both
	if m.HTML != "" {
		ps = append(ps, bin(0x1013, []byte(m.HTML)))
	}
	if m.Codepage != 0 {
		ps = append(ps, num(0x3FDE, m.Codepage))
	}
	if len(m.RTF) > 0 {
		ps = append(ps, bin(0x1009, m.RTF))
	}
	if !m.Date.IsZero() {
		ps = append(ps, when(0x0039, m.Date), when(0x0E06, m.Date))
	}
	if m.Flagged {
		ps = append(ps, num(0x1090, 2))
	}
	if m.Replied {
		ps = append(ps, num(0x1081, 102))
	}
	root := h.props(ps)

	// The recipients.
	var rows []row
	for i, a := range m.To {
		kind := a.Kind
		if kind == 0 {
			kind = 1
		}
		rows = append(rows, row{id: uint32(i), cells: []prop{num(0x0C15, kind), str(0x3001, a.Name),
			str(0x3002, addrType(a)), str(0x3003, a.Email), str(0x39FE, a.SMTP)}})
	}
	rh := w.heap(0x7C)
	rd, rs := rh.finish(rh.table(recipientCols, rows))
	h.subs = append(h.subs, sub{nid: 0x692, data: rd, sub: rs})

	// The attachments: a table, and a property list for each.
	if len(m.Attach) > 0 {
		rows = nil
		for i, a := range m.Attach {
			ah := w.heap(0xBC)
			method := 1
			aps := []prop{num(0x0E20, len(a.Data)), num(0x370B, -1)}
			if a.Name != "" {
				aps = append(aps, str(0x3707, a.Name), str(0x3704, a.Name), str(0x3001, a.Name))
			}
			if a.Type != "" {
				aps = append(aps, str(0x370E, a.Type))
			}
			if a.CID != "" {
				aps = append(aps, str(0x3712, a.CID))
			}
			if a.Hidden {
				aps = append(aps, flag(0x7FFE, true))
			}
			switch {
			case a.Message != nil:
				method = 5
				md, ms := w.messageNode(a.Message)
				nid := ah.node(md, ms, 0x04)
				aps = append(aps, prop{0x3701, tObject, le.AppendUint32(le.AppendUint32(nil, nid), 0)})
			case a.Data != nil:
				aps = append(aps, bin(0x3701, a.Data))
			}
			aps = append(aps, num(0x3705, method))
			ad, as := ah.finish(ah.props(aps))
			nid := uint32(0x8000+i)<<5 | 0x05
			h.subs = append(h.subs, sub{nid: nid, data: ad, sub: as})
			rows = append(rows, row{id: nid, cells: []prop{num(0x0E20, len(a.Data)), str(0x3704, a.Name), num(0x3705, method), num(0x370B, -1)}})
		}
		th := w.heap(0x7C)
		td, ts := th.finish(th.table(attachmentCols, rows))
		h.subs = append(h.subs, sub{nid: 0x671, data: td, sub: ts})
	}
	return h.finish(root)
}

// folder writes a folder with all that is in it, and returns its row for
// the table of its parent.
func (w *writer) folder(f *Folder, nid, parent uint32, next *ids) row {
	class := f.Class
	if class == "" {
		class = "IPF.Note"
	}
	unread := 0
	var msgs []row
	for _, m := range f.Messages {
		next.message++
		mid := next.message<<5 | 0x04
		data, subs := w.messageNode(m)
		w.addNode(mid, data, subs, nid)
		if m.Unread {
			unread++
		}
		cells := []prop{num(0x0017, 1), str(0x001A, m.class()), str(0x0037, m.subject()), str(0x0042, m.From.Name),
			str(0x0E04, m.displayTo()), num(0x0E07, m.flags()), num(0x0E08, len(m.Text)+len(m.HTML)+100), when(0x3008, m.Date)}
		if !m.Date.IsZero() {
			cells = append(cells, when(0x0039, m.Date), when(0x0E06, m.Date))
		}
		if m.Flagged {
			cells = append(cells, num(0x1090, 2))
		}
		if m.Replied {
			cells = append(cells, num(0x1081, 102))
		}
		msgs = append(msgs, row{id: mid, cells: cells})
	}
	var kids []row
	for _, k := range f.Folders {
		next.folder++
		kids = append(kids, w.folder(k, next.folder<<5|0x02, nid, next))
	}
	cells := []prop{str(0x3001, f.Name), num(0x3602, len(f.Messages)), num(0x3603, unread), flag(0x360A, len(f.Folders) > 0), str(0x3613, class)}
	w.propNode(nid, parent, cells)
	w.tableNode(nid&^0x1F|0x0D, hierarchyCols, kids)
	w.tableNode(nid&^0x1F|0x0E, contentsCols, msgs)
	w.tableNode(nid&^0x1F|0x0F, contentsCols, nil)
	return row{id: nid, cells: cells}
}

// pages writes a B-tree over the entries (each of size bytes, in the
// order of their keys) and returns the place and the ID of its root.
func (w *writer) pages(kind byte, entries []byte, size int) (off int64, bid uint64) {
	area, meta := 488, 488
	if w.o.ANSI {
		area, meta = 496, 496
	}
	level := byte(0)
	for {
		per := area / size
		var up []byte
		n := len(entries) / size
		for at := 0; at == 0 || at < n; at += per {
			k := min(per, n-at)
			w.align(512)
			off = int64(w.buf.Len())
			w.nextP += 4
			bid = w.nextP | 1
			p := make([]byte, 512)
			copy(p, entries[at*size:(at+k)*size])
			p[meta], p[meta+1], p[meta+2], p[meta+3] = byte(k), byte(per), byte(size), level
			if w.o.ANSI {
				p[500], p[501] = kind, kind
				le.PutUint16(p[502:], sig(off, bid))
				le.PutUint32(p[504:], uint32(bid))
				le.PutUint32(p[508:], crc(p[:500]))
			} else {
				p[496], p[497] = kind, kind
				le.PutUint16(p[498:], sig(off, bid))
				le.PutUint32(p[500:], crc(p[:496]))
				le.PutUint64(p[504:], bid)
			}
			w.buf.Write(p)
			if k > 0 {
				key := entries[at*size : at*size+w.idw()]
				up = append(up, key...)
			} else {
				up = w.putID(up, 0)
			}
			up = w.putID(up, bid)
			up = w.putID(up, uint64(off))
		}
		if len(up) == 3*w.idw() {
			return off, bid
		}
		entries, size = up, 3*w.idw()
		level++
	}
}

// Build writes the file.
func Build(f *File, o Options) []byte {
	w := &writer{o: o, nextP: 0x100}
	w.r, w.s, w.i = pst.Tables()
	w.buf.Write(make([]byte, 0x4400+512)) // the header, and the place of the first free map

	next := &ids{folder: 0x400, message: 0x10000}
	next.folder++
	top := next.folder<<5 | 0x02
	var kids []row
	for _, k := range f.Folders {
		next.folder++
		kids = append(kids, w.folder(k, next.folder<<5|0x02, top, next))
	}
	// The top of the mail folders, and the root above it. An .ost file
	// does not name the top in its store: readers know it by its name.
	name := "Top of Outlook data file"
	if o.NoTop {
		name = "IPM_SUBTREE"
	}
	topCells := []prop{str(0x3001, name), num(0x3602, 0), num(0x3603, 0), flag(0x360A, true)}
	w.propNode(top, 0x122, topCells)
	w.tableNode(top&^0x1F|0x0D, hierarchyCols, kids)
	w.tableNode(top&^0x1F|0x0E, contentsCols, nil)
	w.tableNode(top&^0x1F|0x0F, contentsCols, nil)
	w.propNode(0x122, 0x122, []prop{str(0x3001, ""), num(0x3602, 0), num(0x3603, 0), flag(0x360A, true)})
	w.tableNode(0x12D, hierarchyCols, []row{{id: top, cells: topCells}})
	w.tableNode(0x12E, contentsCols, nil)
	w.tableNode(0x12F, contentsCols, nil)
	// The store.
	entry := make([]byte, 20, 24)
	copy(entry[4:], "NeoPine test key")
	store := []prop{bin(0x0FF9, []byte("NeoPine test key")), str(0x3001, "Test"), num(0x67FF, 0)}
	if !o.NoTop {
		store = append(store, bin(0x35E0, le.AppendUint32(entry, top)))
	}
	w.propNode(0x21, 0, store)
	// The map of property names: empty.
	// One name, so readers that want a map find one: number 0x8501 of
	// the public strings set is property 0x8000.
	w.propNode(0x61, 0, []prop{num(0x0001, 251), bin(0x0002, make([]byte, 16)),
		bin(0x0003, []byte{0x01, 0x85, 0, 0, 0x04, 0, 0, 0}), bin(0x0004, make([]byte, 4))})

	// The two B-trees.
	sort.Slice(w.nodes, func(i, j int) bool { return w.nodes[i].nid < w.nodes[j].nid })
	var ne []byte
	for _, n := range w.nodes {
		ne = w.putID(ne, uint64(n.nid))
		ne = w.putID(ne, n.data)
		ne = w.putID(ne, n.sub)
		ne = le.AppendUint32(ne, n.parent)
		if !o.ANSI {
			ne = le.AppendUint32(ne, 0)
		}
	}
	sort.Slice(w.blocks, func(i, j int) bool { return w.blocks[i].bid < w.blocks[j].bid })
	var be []byte
	for _, b := range w.blocks {
		be = w.putID(be, b.bid)
		be = w.putID(be, uint64(b.off))
		be = le.AppendUint16(be, uint16(b.n))
		be = le.AppendUint16(be, 2)
		if !o.ANSI {
			be = le.AppendUint32(be, 0)
		}
	}
	nsize, bsize := 32, 24
	if o.ANSI {
		nsize, bsize = 16, 12
	}
	nOff, nBid := w.pages(0x81, ne, nsize)
	bOff, bBid := w.pages(0x80, be, bsize)
	w.align(512)

	out := w.buf.Bytes()
	h := out[:564]
	copy(h, "!BDN")
	le.PutUint16(h[8:], 0x4D53)
	le.PutUint16(h[12:], 19)
	h[14], h[15] = 1, 1
	size := uint64(len(out))
	if o.ANSI {
		le.PutUint16(h[10:], 14)
		le.PutUint32(h[24:], uint32(w.nextB+4))
		le.PutUint32(h[28:], uint32(w.nextP+4))
		le.PutUint32(h[168:], uint32(size))
		le.PutUint32(h[172:], 0x4400)
		le.PutUint32(h[184:], uint32(nBid))
		le.PutUint32(h[188:], uint32(nOff))
		le.PutUint32(h[192:], uint32(bBid))
		le.PutUint32(h[196:], uint32(bOff))
		h[200] = 1
		for i := 204; i < 460; i++ {
			h[i] = 0xFF
		}
		h[460], h[461] = 0x80, o.Crypt
		le.PutUint32(h[4:], crc(h[8:479]))
	} else {
		le.PutUint16(h[10:], 23)
		le.PutUint64(h[32:], w.nextP+4)
		le.PutUint64(h[184:], size)
		le.PutUint64(h[192:], 0x4400)
		le.PutUint64(h[216:], nBid)
		le.PutUint64(h[224:], uint64(nOff))
		le.PutUint64(h[232:], bBid)
		le.PutUint64(h[240:], uint64(bOff))
		h[248] = 1
		for i := 256; i < 512; i++ {
			h[i] = 0xFF
		}
		h[512], h[513] = 0x80, o.Crypt
		le.PutUint64(h[516:], w.nextB+4)
		le.PutUint32(h[4:], crc(h[8:479]))
		le.PutUint32(h[524:], crc(h[8:524]))
	}
	return out
}
