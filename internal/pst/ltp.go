package pst

import (
	"time"

	"github.com/tenox7/neopine/internal/codepage"
)

// Limits against hostile files.
const (
	maxRecords = 1 << 20 // records of one B-tree in a heap; rows of a table
	maxBTHDeep = 8
)

// MAPI property types.
const (
	ptInt16   = 0x0002
	ptInt32   = 0x0003
	ptFloat   = 0x0004
	ptError   = 0x000A
	ptBool    = 0x000B
	ptObject  = 0x000D
	ptInt64   = 0x0014
	ptString8 = 0x001E
	ptUnicode = 0x001F
	ptTime    = 0x0040
	ptBinary  = 0x0102
)

// heap is the heap in the data of a node (HN): small pieces of data with
// a number each. Property lists and tables are made of them.
type heap struct {
	f      *File
	blocks [][]byte
	sub    map[uint32]node // the subnodes of the node
	client byte            // what the heap holds: 0xBC properties, 0x7C a table
	root   uint32
	cp     int // code page of the 8-bit strings
}

const (
	clientProps = 0xBC
	clientTable = 0x7C
)

// open reads the heap of a node.
func (f *File) open(n node) (*heap, error) {
	bl, err := f.blocks(n.data)
	if err != nil {
		return nil, err
	}
	if len(bl) == 0 || len(bl[0]) < 12 || bl[0][2] != 0xEC {
		return nil, damaged("a node has no heap")
	}
	sub, err := f.subnodes(n.sub)
	if err != nil {
		return nil, err
	}
	return &heap{f: f, blocks: bl, sub: sub, client: bl[0][3], root: le.Uint32(bl[0][4:]), cp: 1252}, nil
}

// item returns the piece of the heap with the number hid.
func (h *heap) item(hid uint32) ([]byte, error) {
	if hid == 0 {
		return nil, nil
	}
	if hid&0x1F != 0 {
		return nil, damaged("%#x is not a place in a heap", hid)
	}
	idx, blk := int(hid>>5)&0x7FF, int(hid>>16)
	if h.f.kind == fmt4K {
		idx, blk = int(hid>>5)&0x3FFF, int(hid>>19)
	}
	if blk >= len(h.blocks) || idx == 0 {
		return nil, damaged("heap item %#x is not there", hid)
	}
	b := h.blocks[blk]
	if len(b) < 2 {
		return nil, damaged("an empty heap block")
	}
	// The map of the block: a count, then the place of each item.
	m := int(le.Uint16(b))
	if m+4 > len(b) {
		return nil, damaged("heap item %#x: no map", hid)
	}
	if n := int(le.Uint16(b[m:])); idx > n || m+4+2*(n+1) > len(b) {
		return nil, damaged("heap item %#x: the block has %d", hid, n)
	}
	from, to := int(le.Uint16(b[m+4+2*(idx-1):])), int(le.Uint16(b[m+4+2*idx:]))
	if from > to || to > m {
		return nil, damaged("heap item %#x: from %d to %d", hid, from, to)
	}
	return b[from:to], nil
}

// value returns what a HNID names: a piece of the heap, or all data of a
// subnode.
func (h *heap) value(hnid uint32) ([]byte, error) {
	if hnid&0x1F == 0 {
		return h.item(hnid)
	}
	n, ok := h.sub[hnid]
	if !ok {
		return nil, damaged("subnode %#x is not there", hnid)
	}
	return h.f.bytesOf(n.data)
}

// bth walks a B-tree in the heap (BTH) and calls fn for each record.
func (h *heap) bth(hid uint32, keySize, dataSize int, fn func(key, data []byte)) error {
	hdr, err := h.item(hid)
	if err != nil {
		return err
	}
	if len(hdr) < 8 || hdr[0] != 0xB5 || int(hdr[1]) != keySize || int(hdr[2]) != dataSize || hdr[3] > maxBTHDeep {
		return damaged("a B-tree in a heap has a wrong header")
	}
	left := maxRecords
	return h.bthLevel(le.Uint32(hdr[4:]), int(hdr[3]), keySize, dataSize, &left, fn)
}

func (h *heap) bthLevel(hid uint32, level, keySize, dataSize int, left *int, fn func(key, data []byte)) error {
	recs, err := h.item(hid)
	if err != nil {
		return err
	}
	size := keySize + dataSize
	if level > 0 {
		size = keySize + 4
	}
	for ; len(recs) >= size; recs = recs[size:] {
		if *left--; *left < 0 {
			return damaged("a B-tree in a heap is too large")
		}
		if level > 0 {
			if err := h.bthLevel(le.Uint32(recs[keySize:]), level-1, keySize, dataSize, left, fn); err != nil {
				return err
			}
			continue
		}
		fn(recs[:keySize], recs[keySize:size])
	}
	return nil
}

// props is a property list (PC): what a folder, a message or an
// attachment is made of.
type props struct {
	h *heap
	m map[uint16]propRef
}

type propRef struct {
	typ uint16
	val [4]byte // the value when it is small, else where it is
}

// props reads the heap as a property list.
func (h *heap) props() (*props, error) {
	if h.client != clientProps {
		return nil, damaged("a node is not a property list")
	}
	p := &props{h: h, m: map[uint16]propRef{}}
	err := h.bth(h.root, 2, 6, func(key, data []byte) {
		p.m[le.Uint16(key)] = propRef{typ: le.Uint16(data), val: [4]byte(data[2:6])}
	})
	if err != nil {
		return nil, err
	}
	if cp, ok := p.num(pMessageCodepage); ok && codepage.Known(int(cp)) {
		h.cp = int(cp)
	}
	return p, nil
}

// raw returns the bytes of a property and its type. ok is false when the
// list has no such property or its data cannot be read.
func (p *props) raw(id uint16) (b []byte, typ uint16, ok bool) {
	r, ok := p.m[id]
	if !ok {
		return nil, 0, false
	}
	switch r.typ {
	case ptInt16, ptInt32, ptFloat, ptError, ptBool:
		return r.val[:], r.typ, true
	}
	b, err := p.h.value(le.Uint32(r.val[:]))
	if err != nil {
		return nil, r.typ, false
	}
	return b, r.typ, true
}

// str is a text property as UTF-8.
func (p *props) str(id uint16) string {
	b, typ, ok := p.raw(id)
	if !ok {
		return ""
	}
	return text(b, typ, p.h.cp)
}

// text is the bytes of a text value as UTF-8, cut at a NUL.
func text(b []byte, typ uint16, cp int) string {
	var s string
	switch typ {
	case ptUnicode:
		s = codepage.UTF16(b)
	case ptString8:
		s = codepage.Decode(cp, b)
	default:
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return s[:i]
		}
	}
	return s
}

// num is a number property.
func (p *props) num(id uint16) (int64, bool) {
	b, typ, ok := p.raw(id)
	if !ok {
		return 0, false
	}
	return number(b, typ)
}

func number(b []byte, typ uint16) (int64, bool) {
	switch {
	case typ == ptInt16 && len(b) >= 2:
		return int64(int16(le.Uint16(b))), true
	case typ == ptInt32 && len(b) >= 4:
		return int64(int32(le.Uint32(b))), true
	case typ == ptBool && len(b) >= 1:
		if b[0] != 0 {
			return 1, true
		}
		return 0, true
	case typ == ptInt64 && len(b) >= 8:
		return int64(le.Uint64(b)), true
	}
	return 0, false
}

// bin is a binary property.
func (p *props) bin(id uint16) []byte {
	b, typ, ok := p.raw(id)
	if !ok || typ != ptBinary {
		return nil
	}
	return b
}

// time is a time property; the zero time when there is none.
func (p *props) time(id uint16) time.Time {
	b, typ, ok := p.raw(id)
	if !ok || typ != ptTime {
		return time.Time{}
	}
	return fileTime(b)
}

// fileTime is a Windows FILETIME: 100 ns steps since 1601.
func fileTime(b []byte) time.Time {
	if len(b) < 8 {
		return time.Time{}
	}
	const toUnix = 116444736000000000
	v := int64(le.Uint64(b))
	if v <= 0 {
		return time.Time{}
	}
	v -= toUnix
	return time.Unix(v/1e7, v%1e7*100).UTC()
}

// table is a table (TC): the list of the messages of a folder, of the
// folders in a folder, of the attachments and recipients of a message.
type table struct {
	h    *heap
	cols map[uint16]column
	rows [][]byte
	ceb  int             // where in a row the bits are that tell which cells have a value
	own  map[uint32]bool // the places of the heap that hold the table itself: never a value
	bad  map[uint16]bool // columns that badCol looked at
}

type column struct {
	typ  uint16
	off  int
	size int
	bit  int
}

// table reads the heap as a table.
func (h *heap) table() (*table, error) {
	if h.client != clientTable {
		return nil, damaged("a node is not a table")
	}
	info, err := h.item(h.root)
	if err != nil {
		return nil, err
	}
	if len(info) < 22 || info[0] != 0x7C || 22+8*int(info[1]) > len(info) {
		return nil, damaged("a table has a wrong header")
	}
	t := &table{h: h, cols: map[uint16]column{}, ceb: int(le.Uint16(info[6:])),
		own: map[uint32]bool{h.root: true, le.Uint32(info[10:]): true, le.Uint32(info[14:]): true}}
	if idx, err := h.item(le.Uint32(info[10:])); err == nil && len(idx) >= 8 {
		t.own[le.Uint32(idx[4:])] = true // the first page of the index of the rows
	}
	rowSize := int(le.Uint16(info[8:]))
	if rowSize < 4 || t.ceb > rowSize {
		return nil, damaged("a table has rows of %d bytes", rowSize)
	}
	for i := 0; i < int(info[1]); i++ {
		d := info[22+8*i:]
		c := column{typ: le.Uint16(d), off: int(le.Uint16(d[4:])), size: int(d[6]), bit: int(d[7])}
		if c.off+c.size > rowSize || t.ceb+c.bit/8 >= rowSize {
			return nil, damaged("a table column is outside the row")
		}
		t.cols[le.Uint16(d[2:])] = c
	}
	// The rows: in the heap, or in the blocks of a subnode. A row never
	// crosses a block.
	var data [][]byte
	switch hnid := le.Uint32(info[14:]); {
	case hnid == 0:
	case hnid&0x1F == 0:
		b, err := h.item(hnid)
		if err != nil {
			return nil, err
		}
		data = [][]byte{b}
	default:
		n, ok := h.sub[hnid]
		if !ok {
			return nil, damaged("the rows of a table are not there")
		}
		if data, err = h.f.blocks(n.data); err != nil {
			return nil, err
		}
	}
	for _, b := range data {
		for ; len(b) >= rowSize; b = b[rowSize:] {
			if len(t.rows) >= maxRecords {
				return nil, damaged("a table has too many rows")
			}
			t.rows = append(t.rows, b[:rowSize])
		}
	}
	return t, nil
}

// id is the number of a row: the node the row is about.
func (t *table) id(row []byte) uint32 { return le.Uint32(row) }

// cell returns the bytes of a cell and its type; ok is false when the
// row has no value there.
func (t *table) cell(row []byte, id uint16) (b []byte, typ uint16, ok bool) {
	c, ok := t.cols[id]
	if !ok || row[t.ceb+c.bit/8]&(0x80>>(c.bit%8)) == 0 {
		return nil, 0, false
	}
	b = row[c.off : c.off+c.size]
	switch c.typ {
	case ptString8, ptUnicode, ptBinary, ptObject:
		if len(b) < 4 || t.badCol(id, c) {
			return nil, c.typ, false
		}
		v, err := t.h.value(le.Uint32(b))
		if err != nil {
			return nil, c.typ, false
		}
		return v, c.typ, true
	}
	if c.typ&0x1000 != 0 { // many values: not read
		return nil, c.typ, false
	}
	return b, c.typ, true
}

// badCol reports a column whose cells cannot be trusted: one of them
// names a piece of the table itself as its value. Some files (an .ost of
// an IMAP account) have such a column for the name of the sender: the
// cells say they have a value and hold stale numbers.
func (t *table) badCol(id uint16, c column) bool {
	if bad, ok := t.bad[id]; ok {
		return bad
	}
	bad := false
	for _, row := range t.rows {
		if row[t.ceb+c.bit/8]&(0x80>>(c.bit%8)) != 0 && t.own[le.Uint32(row[c.off:])] {
			bad = true
			break
		}
	}
	if t.bad == nil {
		t.bad = map[uint16]bool{}
	}
	t.bad[id] = bad
	return bad
}

func (t *table) str(row []byte, id uint16) string {
	b, typ, ok := t.cell(row, id)
	if !ok {
		return ""
	}
	return text(b, typ, t.h.cp)
}

func (t *table) num(row []byte, id uint16) (int64, bool) {
	b, typ, ok := t.cell(row, id)
	if !ok {
		return 0, false
	}
	return number(b, typ)
}

func (t *table) time(row []byte, id uint16) time.Time {
	b, typ, ok := t.cell(row, id)
	if !ok || typ != ptTime {
		return time.Time{}
	}
	return fileTime(b)
}
