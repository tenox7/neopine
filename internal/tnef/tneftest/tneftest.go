// Package tneftest writes winmail.dat (TNEF) streams for tests.
package tneftest

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
)

// Property types (MAPI).
const (
	Int32   = 0x0003
	Bool    = 0x000B
	Object  = 0x000D
	String8 = 0x001E
	Unicode = 0x001F
	Binary  = 0x0102
	Multi   = 0x1000
)

// IIDMessage starts the data of an attachment that is a message.
var IIDMessage = []byte{0x07, 0x03, 0x02, 0, 0, 0, 0, 0, 0xC0, 0, 0, 0, 0, 0, 0, 0x46}

// Builder writes one TNEF stream.
type Builder struct{ bytes.Buffer }

// New starts a stream.
func New() *Builder {
	b := &Builder{}
	binary.Write(b, binary.LittleEndian, uint32(0x223E9F78))
	binary.Write(b, binary.LittleEndian, uint16(1))
	return b
}

// Attr adds an attribute: level 1 is the message, 2 an attachment.
func (b *Builder) Attr(level byte, id uint32, data []byte) *Builder {
	b.WriteByte(level)
	binary.Write(b, binary.LittleEndian, id)
	binary.Write(b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	var sum uint16
	for _, c := range data {
		sum += uint16(c)
	}
	binary.Write(b, binary.LittleEndian, sum)
	return b
}

// Subject sets the subject of the message.
func (b *Builder) Subject(s string) *Builder { return b.Attr(1, 0x00018004, []byte(s+"\x00")) }

// Body sets the plain text body (the old attribute).
func (b *Builder) Body(s string) *Builder { return b.Attr(1, 0x0002800C, []byte(s+"\x00")) }

// MessageProps adds MAPI properties of the message.
func (b *Builder) MessageProps(ps ...Prop) *Builder { return b.Attr(1, 0x00069003, Props(ps...)) }

// File adds an attachment with a name and data, and MAPI properties when
// there are some.
func (b *Builder) File(name string, data []byte, ps ...Prop) *Builder {
	b.Attr(2, 0x00069002, make([]byte, 14))
	if name != "" {
		b.Attr(2, 0x00018010, []byte(name+"\x00"))
	}
	if data != nil {
		b.Attr(2, 0x0006800F, data)
	}
	if len(ps) > 0 {
		b.Attr(2, 0x00069005, Props(ps...))
	}
	return b
}

// Message adds an attachment that is a message: another TNEF stream.
func (b *Builder) Message(name string, inner []byte) *Builder {
	return b.File("", nil,
		Prop{ID: 0x3701, Type: Object, Vals: [][]byte{append(append([]byte{}, IIDMessage...), inner...)}},
		Prop{ID: 0x3001, Type: String8, Vals: [][]byte{[]byte(name + "\x00")}})
}

// Prop is one MAPI property.
type Prop struct {
	ID, Type uint16
	Vals     [][]byte
	Named    string // a named property with this name
}

// Text is a Unicode text property.
func Text(id uint16, s string) Prop { return Prop{ID: id, Type: Unicode, Vals: [][]byte{Wide(s)}} }

// Bytes is a binary property.
func Bytes(id uint16, b []byte) Prop { return Prop{ID: id, Type: Binary, Vals: [][]byte{b}} }

// Number is a 32-bit number property.
func Number(id uint16, n uint32) Prop { return Prop{ID: id, Type: Int32, Vals: [][]byte{U32(n)}} }

// U32 is a 32-bit number as the stream has it.
func U32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// Wide is s as UTF-16 with its end mark.
func Wide(s string) []byte {
	var out []byte
	for _, u := range utf16.Encode([]rune(s + "\x00")) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func fixed(typ uint16) bool {
	switch typ {
	case 0x0002, Int32, 0x0004, 0x0005, 0x0006, 0x0007, 0x000A, Bool, 0x0014, 0x0040, 0x0048:
		return true
	}
	return false
}

// Props is a list of MAPI properties as the stream has it.
func Props(ps ...Prop) []byte {
	out := U32(uint32(len(ps)))
	pad := func() {
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	for _, p := range ps {
		out = binary.LittleEndian.AppendUint16(out, p.Type)
		out = binary.LittleEndian.AppendUint16(out, p.ID)
		if p.Named != "" {
			out = append(out, make([]byte, 16)...)
			out = append(out, U32(1)...)
			n := Wide(p.Named)
			out = append(out, U32(uint32(len(n)))...)
			out = append(out, n...)
			pad()
		}
		if fixed(p.Type) {
			out = append(out, p.Vals[0]...)
			pad()
			continue
		}
		out = append(out, U32(uint32(len(p.Vals)))...)
		for _, v := range p.Vals {
			if !fixed(p.Type &^ Multi) {
				out = append(out, U32(uint32(len(v)))...)
			}
			out = append(out, v...)
			pad()
		}
	}
	return out
}

// StoredRTF is an RTF document as a compressed RTF stream of the stored
// kind (no compression).
func StoredRTF(doc string) []byte {
	out := append(U32(uint32(len(doc)+12)), U32(uint32(len(doc)))...)
	out = append(out, U32(0x414C454D)...)
	out = append(out, U32(0)...)
	return append(out, doc...)
}
