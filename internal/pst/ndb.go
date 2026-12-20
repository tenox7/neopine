// Package pst reads Outlook data files (.pst and .ost, MS-PST): the
// folders, the messages and their attachments. It only reads: no call
// changes the file.
//
// The three layers of the format are in three files: ndb.go (pages,
// blocks and the two B-trees that find them), ltp.go (heaps, property
// lists and tables in the blocks) and pst.go (folders and messages).
//
// A .pst file can be hostile. Every size in it is checked against the
// file and against a limit before memory is taken for it, and every walk
// of a tree has a limit of depth and of steps.
package pst

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// Limits against hostile files.
const (
	maxBlock    = 1 << 20 // one block, also after zlib
	maxTreeDeep = 24      // levels of a B-tree
	maxData     = 1 << 30 // the data of one node (an attachment)
	maxSubnodes = 1 << 20 // subnodes of one node
	maxPages    = 2048    // B-tree pages kept in memory
	maxSteps    = 1 << 22 // blocks read for one node
	zlibFactor  = 32      // what a compressed file may grow to, per node
)

// The kinds of file.
const (
	fmtANSI    = iota // Outlook 97 to 2002: 32-bit
	fmtUnicode        // Outlook 2003 and later: 64-bit
	fmt4K             // .ost of Outlook 2013 and later: 64-bit, 4 KB pages, zlib
)

// The encodings of data blocks (bCryptMethod).
const (
	cryptNone    = 0
	cryptPermute = 1
	cryptCyclic  = 2
)

const (
	pageBBT = 0x80 // the block B-tree
	pageNBT = 0x81 // the node B-tree
)

var le = binary.LittleEndian

// ErrFormat is the error for a file that is not a PST file, or is one
// this code cannot read.
var ErrFormat = errors.New("not an Outlook data file (.pst, .ost) that NeoPine can read")

// errDamaged wraps what is wrong inside a file that began well.
type errDamaged struct{ what string }

func (e *errDamaged) Error() string { return "damaged Outlook data file: " + e.what }

func damaged(format string, args ...any) error {
	return &errDamaged{what: fmt.Sprintf(format, args...)}
}

// File is an open Outlook data file.
type File struct {
	r     io.ReaderAt
	c     io.Closer
	size  int64
	kind  int
	crypt byte
	nbt   int64 // offsets of the root pages
	bbt   int64
	limit int64 // the most data one node may give

	mu    sync.Mutex
	pages map[int64]*page
}

// Open opens the file at path.
func Open(path string) (*File, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := fh.Stat()
	if err != nil {
		fh.Close()
		return nil, err
	}
	f, err := New(fh, st.Size())
	if err != nil {
		fh.Close()
		return nil, err
	}
	f.c = fh
	return f, nil
}

// New reads a file of size bytes through r.
func New(r io.ReaderAt, size int64) (*File, error) {
	f := &File{r: r, size: size, pages: map[int64]*page{}}
	hdr := make([]byte, 564)
	if size < int64(len(hdr)) {
		return nil, ErrFormat
	}
	if _, err := r.ReadAt(hdr, 0); err != nil {
		return nil, err
	}
	if string(hdr[:4]) != "!BDN" {
		return nil, ErrFormat
	}
	switch ver := le.Uint16(hdr[10:]); {
	case ver == 14 || ver == 15:
		f.kind = fmtANSI
		f.nbt, f.bbt = int64(le.Uint32(hdr[188:])), int64(le.Uint32(hdr[196:]))
		f.crypt = hdr[461]
	case ver >= 36:
		f.kind = fmt4K
	case ver >= 20:
		f.kind = fmtUnicode
	default:
		return nil, fmt.Errorf("%w: version %d", ErrFormat, ver)
	}
	if f.kind != fmtANSI {
		nbt, bbt := le.Uint64(hdr[224:]), le.Uint64(hdr[240:])
		if nbt > uint64(size) || bbt > uint64(size) {
			return nil, damaged("the header points past the end of the file")
		}
		f.nbt, f.bbt = int64(nbt), int64(bbt)
		f.crypt = hdr[513]
	}
	switch f.crypt {
	case cryptNone, cryptPermute, cryptCyclic:
	default:
		return nil, fmt.Errorf("%w: it is encrypted (method %#x)", ErrFormat, f.crypt)
	}
	f.limit = min(maxData, size)
	if f.kind == fmt4K {
		f.limit = min(maxData, size*zlibFactor)
	}
	return f, nil
}

// Close closes the file.
func (f *File) Close() error {
	if f.c == nil {
		return nil
	}
	return f.c.Close()
}

// Kind tells the kind of file in words, for the user.
func (f *File) Kind() string {
	switch f.kind {
	case fmtANSI:
		return "Outlook 97-2002 (ANSI)"
	case fmt4K:
		return "Outlook 2013 or later (Unicode, 4K)"
	}
	return "Outlook 2003 or later (Unicode)"
}

func (f *File) pageSize() int {
	if f.kind == fmt4K {
		return 4096
	}
	return 512
}

// idSize is the size of a block ID and of a B-tree key in the file.
func (f *File) idSize() int {
	if f.kind == fmtANSI {
		return 4
	}
	return 8
}

// id reads a block ID or a key at b.
func (f *File) id(b []byte) uint64 {
	if f.kind == fmtANSI {
		return uint64(le.Uint32(b))
	}
	return le.Uint64(b)
}

func (f *File) readAt(off int64, n int) ([]byte, error) {
	if off < 0 || n < 0 || off > f.size || int64(n) > f.size-off {
		return nil, damaged("a block at %d of %d bytes is not in the file", off, n)
	}
	b := make([]byte, n)
	if _, err := f.r.ReadAt(b, off); err != nil {
		return nil, err
	}
	return b, nil
}

// page is one page of a B-tree.
type page struct {
	ent   []byte // the entries
	n     int    // how many
	size  int    // of one entry
	level int    // 0 is a leaf
}

func (f *File) page(off int64, kind byte) (*page, error) {
	f.mu.Lock()
	p := f.pages[off]
	f.mu.Unlock()
	if p != nil {
		return p, nil
	}
	b, err := f.readAt(off, f.pageSize())
	if err != nil {
		return nil, err
	}
	var meta, trailer int
	p = &page{}
	switch f.kind {
	case fmtANSI:
		meta, trailer = 496, 500
	case fmtUnicode:
		meta, trailer = 488, 496
	case fmt4K:
		meta, trailer = 4056, 4072
	}
	if f.kind == fmt4K {
		p.n, p.size, p.level = int(le.Uint16(b[meta:])), int(b[meta+4]), int(b[meta+5])
	} else {
		p.n, p.size, p.level = int(b[meta]), int(b[meta+2]), int(b[meta+3])
	}
	if b[trailer] != kind || b[trailer+1] != kind {
		return nil, damaged("the page at %d is not a B-tree page of kind %#x", off, kind)
	}
	if p.size < 2*f.idSize() || p.n*p.size > meta {
		return nil, damaged("the page at %d has %d entries of %d bytes", off, p.n, p.size)
	}
	p.ent = b[:p.n*p.size]
	f.mu.Lock()
	if len(f.pages) >= maxPages {
		clear(f.pages)
	}
	f.pages[off] = p
	f.mu.Unlock()
	return p, nil
}

// find returns the leaf entry with the key in the B-tree at root, nil
// when the tree has none.
func (f *File) find(root int64, kind byte, key uint64) ([]byte, error) {
	off, last := root, maxTreeDeep
	for {
		p, err := f.page(off, kind)
		if err != nil {
			return nil, err
		}
		if p.level >= last {
			return nil, damaged("a B-tree does not get smaller toward its leaves")
		}
		last = p.level
		if p.level == 0 {
			for i := 0; i < p.n; i++ {
				if e := p.ent[i*p.size : (i+1)*p.size]; f.leafKey(e, kind) == key {
					return e, nil
				}
			}
			return nil, nil
		}
		if p.size < 3*f.idSize() {
			return nil, damaged("a B-tree page has entries of %d bytes", p.size)
		}
		// The last entry whose key is not over the one we look for.
		next := int64(-1)
		for i := 0; i < p.n; i++ {
			e := p.ent[i*p.size : (i+1)*p.size]
			if f.id(e) > key {
				break
			}
			next = int64(f.id(e[2*f.idSize():]))
		}
		if next < 0 {
			return nil, nil
		}
		off = next
	}
}

// leafKey is the key of a leaf entry: a node ID (32 bits are used), or a
// block ID without its lowest bit.
func (f *File) leafKey(e []byte, kind byte) uint64 {
	if kind == pageNBT {
		return f.id(e) & 0xFFFFFFFF
	}
	return f.id(e) &^ 1
}

// node is a node of the file: where its data and its subnodes are.
type node struct {
	data, sub uint64 // block IDs, 0 for none
}

// node finds a node by its ID.
func (f *File) node(nid uint32) (node, bool, error) {
	e, err := f.find(f.nbt, pageNBT, uint64(nid))
	if err != nil || e == nil {
		return node{}, false, err
	}
	w := f.idSize()
	if len(e) < 3*w {
		return node{}, false, damaged("a node entry of %d bytes", len(e))
	}
	return node{data: f.id(e[w:]), sub: f.id(e[2*w:])}, true, nil
}

// internal reports a block that holds the structure of a tree, not data.
func internal(bid uint64) bool { return bid&2 != 0 }

// block reads one block: decoded, and unpacked when the file packs it.
func (f *File) block(bid uint64) ([]byte, error) {
	e, err := f.find(f.bbt, pageBBT, bid&^1)
	if err != nil {
		return nil, err
	}
	w := f.idSize()
	if e == nil || len(e) < 2*w+4 {
		return nil, damaged("block %#x is not in the file", bid)
	}
	off, size := int64(f.id(e[w:])), int(le.Uint16(e[2*w:]))
	b, err := f.readAt(off, size)
	if err != nil {
		return nil, err
	}
	if full := int(le.Uint16(e[2*w+2:])); f.kind == fmt4K && full != size && size > 0 {
		// Packed with zlib. The entry says how large it gets.
		zr, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, damaged("block %#x: %v", bid, err)
		}
		out, err := io.ReadAll(io.LimitReader(zr, int64(min(full, maxBlock))))
		if err != nil && len(out) == 0 {
			return nil, damaged("block %#x: %v", bid, err)
		}
		b = out
	}
	if !internal(bid) {
		f.decode(b, uint32(bid))
	}
	return b, nil
}

// decode takes the encoding off a data block, in place.
func (f *File) decode(b []byte, key uint32) {
	switch f.crypt {
	case cryptPermute:
		for i, c := range b {
			b[i] = mpbbI[c]
		}
	case cryptCyclic:
		w := uint16(key ^ key>>16)
		for i, c := range b {
			c += byte(w)
			c = mpbbR[c]
			c += byte(w >> 8)
			c = mpbbS[c]
			c -= byte(w >> 8)
			c = mpbbI[c]
			c -= byte(w)
			b[i] = c
			w++
		}
	}
}

// budget counts what one read of a node takes, against hostile files that
// name the same block many times.
type budget struct {
	bytes int64
	steps int
}

func (f *File) spend(bg *budget, n int) error {
	bg.bytes += int64(n)
	bg.steps++
	if bg.bytes > f.limit || bg.steps > maxSteps {
		return damaged("a node is larger than the file can hold")
	}
	return nil
}

// blocks reads the data blocks of a data tree: one block, or the blocks
// that an XBLOCK or XXBLOCK lists.
func (f *File) blocks(bid uint64) ([][]byte, error) {
	if bid == 0 {
		return nil, nil
	}
	var out [][]byte
	var bg budget
	err := f.walkData(bid, 3, &bg, &out)
	return out, err
}

func (f *File) walkData(bid uint64, deep int, bg *budget, out *[][]byte) error {
	b, err := f.block(bid)
	if err != nil {
		return err
	}
	if err := f.spend(bg, len(b)); err != nil {
		return err
	}
	if !internal(bid) {
		*out = append(*out, b)
		return nil
	}
	if deep == 0 || len(b) < 8 || b[0] != 1 {
		return damaged("block %#x is not a list of data blocks", bid)
	}
	n, w := int(le.Uint16(b[2:])), f.idSize()
	if 8+n*w > len(b) {
		return damaged("block %#x lists %d blocks", bid, n)
	}
	for i := 0; i < n; i++ {
		kid := f.id(b[8+i*w:])
		// A list of level 1 names data blocks only.
		if b[1] <= 1 && internal(kid) {
			return damaged("block %#x: a data block list in a data block list", bid)
		}
		if err := f.walkData(kid, deep-1, bg, out); err != nil {
			return err
		}
	}
	return nil
}

// bytesOf reads the data of a data tree as one piece.
func (f *File) bytesOf(bid uint64) ([]byte, error) {
	bl, err := f.blocks(bid)
	if err != nil {
		return nil, err
	}
	if len(bl) == 1 {
		return bl[0], nil
	}
	return bytes.Join(bl, nil), nil
}

// subnodes reads the subnode tree at bid: the nodes that belong to one
// node (the attachments of a message, the rows of a large table).
func (f *File) subnodes(bid uint64) (map[uint32]node, error) {
	out := map[uint32]node{}
	if bid == 0 {
		return out, nil
	}
	var bg budget
	return out, f.walkSub(bid, 2, &bg, out)
}

func (f *File) walkSub(bid uint64, deep int, bg *budget, out map[uint32]node) error {
	b, err := f.block(bid)
	if err != nil {
		return err
	}
	if err := f.spend(bg, len(b)); err != nil {
		return err
	}
	if !internal(bid) || len(b) < 8 || b[0] != 2 {
		return damaged("block %#x is not a list of subnodes", bid)
	}
	n, w, at := int(le.Uint16(b[2:])), f.idSize(), 8
	if f.kind == fmtANSI {
		at = 4
	}
	if b[1] == 0 {
		if at+n*3*w > len(b) {
			return damaged("block %#x lists %d subnodes", bid, n)
		}
		for i := 0; i < n; i++ {
			e := b[at+i*3*w:]
			if len(out) >= maxSubnodes {
				return damaged("a node has too many subnodes")
			}
			out[uint32(f.id(e))] = node{data: f.id(e[w:]), sub: f.id(e[2*w:])}
		}
		return nil
	}
	if deep == 0 || at+n*2*w > len(b) {
		return damaged("block %#x lists %d subnode lists", bid, n)
	}
	for i := 0; i < n; i++ {
		if err := f.walkSub(f.id(b[at+i*2*w+w:]), deep-1, bg, out); err != nil {
			return err
		}
	}
	return nil
}
