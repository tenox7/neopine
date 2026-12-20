// Package tnef reads winmail.dat: the TNEF container that Outlook and
// Exchange put a message into (MS-OXTNEF). It gives the files and the
// body text that are inside.
//
// Nothing here is compressed but the RTF body, and package rtf limits
// that. The attachments are slices of the input: the result is never
// larger than what came in.
package tnef

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/codepage"
	"github.com/tenox7/neopine/internal/rtf"
)

// Signature starts every TNEF stream.
const Signature = 0x223E9F78

// Limits against hostile files.
const (
	maxAttachments = 5000
	maxDepth       = 8 // messages inside messages
	maxValues      = 4096
)

// File is what one TNEF stream holds.
type File struct {
	Subject     string
	Class       string // the message class: IPM.Note, IPM.Microsoft Schedule.MtgReq, ...
	Text        string // the body as plain text, "" when there is none
	HTML        string // the body as HTML (UTF-8), "" when there is none
	Attachments []Attachment
}

// Attachment is one file of a TNEF stream.
type Attachment struct {
	Name      string // as the sender wrote it: not safe as a file name
	Type      string // the MIME type the sender gave, "" when none
	ContentID string
	Data      []byte
	Message   *File // the attachment is a message, and this is its content
}

var (
	errNot = errors.New("winmail.dat: not a TNEF file")
	errCut = errors.New("winmail.dat: the file is cut short")
	errBad = errors.New("winmail.dat: broken data after a good start")
)

// Is reports whether b starts as a TNEF stream.
func Is(b []byte) bool {
	return len(b) >= 6 && binary.LittleEndian.Uint32(b) == Signature
}

// Decode reads a TNEF stream. With a broken stream it returns what it
// could read, and an error. The File is nil only when b is not TNEF.
func Decode(b []byte) (*File, error) { return decode(b, 0) }

// Attributes of the TNEF stream (the low half of the number).
const (
	attSubject        = 0x8004
	attMessageClass   = 0x8008
	attBody           = 0x800C
	attAttachData     = 0x800F
	attAttachTitle    = 0x8010
	attAttachRenddata = 0x9002
	attMAPIProps      = 0x9003
	attAttachment     = 0x9005
	attOemCodepage    = 0x9007
)

// MAPI properties.
const (
	prMessageClass   = 0x001A
	prSubject        = 0x0037
	prBody           = 0x1000
	prRTFCompressed  = 0x1009
	prBodyHTML       = 0x1013
	prDisplayName    = 0x3001
	prAttachData     = 0x3701
	prAttachFilename = 0x3704
	prAttachLongName = 0x3707
	prAttachMimeTag  = 0x370E
	prAttachCID      = 0x3712
	prInternetCPID   = 0x3FDE
	prMessageCP      = 0x3FFD
)

// MAPI property types.
const (
	ptInt16   = 0x0002
	ptInt32   = 0x0003
	ptFloat   = 0x0004
	ptDouble  = 0x0005
	ptMoney   = 0x0006
	ptAppTime = 0x0007
	ptError   = 0x000A
	ptBool    = 0x000B
	ptObject  = 0x000D
	ptInt64   = 0x0014
	ptString8 = 0x001E
	ptUnicode = 0x001F
	ptTime    = 0x0040
	ptGUID    = 0x0048
	ptBinary  = 0x0102
	ptMulti   = 0x1000
)

type decoder struct {
	f     *File
	depth int
	cp    int // code page of the 8-bit strings
	htmlC int // code page of the HTML body
	cur   *draft
	atts  []*draft

	body    []byte // attBody
	text    string // PR_BODY
	html    []byte
	htmlUni bool
	rtfBody []byte
	spare   draft // takes what is over maxAttachments
}

// draft is an attachment while its attributes come in.
type draft struct {
	title, long, display, short string
	mime, cid                   string
	data                        []byte
	object                      bool // the data is an object: another message or an OLE object
}

func decode(b []byte, depth int) (*File, error) {
	if !Is(b) {
		return nil, errNot
	}
	d := decoder{f: &File{}, depth: depth, cp: 1252}
	var err error
	for p := b[6:]; len(p) > 0; {
		if len(p) < 9 {
			err = errCut
			break
		}
		level, id, n := p[0], binary.LittleEndian.Uint32(p[1:])&0xFFFF, uint64(binary.LittleEndian.Uint32(p[5:]))
		if level != 1 && level != 2 {
			err = errBad
			break
		}
		if n > uint64(len(p)-9) {
			err = errCut
			break
		}
		data := p[9 : 9+n]
		p = p[9+n:]
		p = p[min(2, len(p)):] // the checksum: not checked, so a damaged file still gives its files
		d.attr(id, data)
	}
	d.finish()
	return d.f, err
}

func (d *decoder) attr(id uint32, data []byte) {
	switch id {
	case attOemCodepage:
		if len(data) >= 4 {
			if cp := int(binary.LittleEndian.Uint32(data)); codepage.Known(cp) {
				d.cp = cp
			}
		}
	case attSubject:
		if d.f.Subject == "" {
			d.f.Subject = d.str8(data)
		}
	case attMessageClass:
		if d.f.Class == "" {
			d.f.Class = d.str8(data)
		}
	case attBody:
		d.body = data
	case attMAPIProps:
		props(data, d.messageProp)
	case attAttachRenddata:
		d.next()
	case attAttachTitle:
		d.att().title = d.str8(data)
	case attAttachData:
		if a := d.att(); a.data == nil {
			a.data = data
		}
	case attAttachment:
		props(data, d.attachProp)
	}
}

// next starts a new attachment.
func (d *decoder) next() {
	if len(d.atts) >= maxAttachments {
		d.spare = draft{}
		d.cur = &d.spare
		return
	}
	d.cur = &draft{}
	d.atts = append(d.atts, d.cur)
}

// att is the attachment the attributes are for now.
func (d *decoder) att() *draft {
	if d.cur == nil {
		d.next()
	}
	return d.cur
}

func (d *decoder) messageProp(id, typ uint16, vals [][]byte) {
	if len(vals) == 0 {
		return
	}
	v := vals[0]
	switch id {
	case prSubject:
		if s, ok := d.str(typ, v); ok && s != "" {
			d.f.Subject = s
		}
	case prMessageClass:
		if s, ok := d.str(typ, v); ok && s != "" {
			d.f.Class = s
		}
	case prBody:
		if s, ok := d.str(typ, v); ok {
			d.text = s
		}
	case prBodyHTML:
		switch typ {
		case ptBinary, ptString8:
			d.html, d.htmlUni = v, false
		case ptUnicode:
			d.html, d.htmlUni = v, true
		}
	case prRTFCompressed:
		if typ == ptBinary {
			d.rtfBody = v
		}
	case prInternetCPID:
		if cp := num(typ, v); codepage.Known(cp) {
			d.htmlC = cp
		}
	case prMessageCP:
		if cp := num(typ, v); codepage.Known(cp) {
			d.cp = cp
		}
	}
}

func (d *decoder) attachProp(id, typ uint16, vals [][]byte) {
	if len(vals) == 0 {
		return
	}
	a, v := d.att(), vals[0]
	text := func(dst *string) {
		if s, ok := d.str(typ, v); ok && s != "" {
			*dst = s
		}
	}
	switch id {
	case prAttachLongName:
		text(&a.long)
	case prAttachFilename:
		text(&a.short)
	case prDisplayName:
		text(&a.display)
	case prAttachMimeTag:
		text(&a.mime)
	case prAttachCID:
		text(&a.cid)
	case prAttachData:
		switch typ {
		case ptBinary:
			a.data, a.object = v, false
		case ptObject:
			a.data, a.object = v, true
		}
	}
}

// iidMessage is IID_IMessage: the object is a message, as TNEF.
var iidMessage = [16]byte{0x07, 0x03, 0x02, 0, 0, 0, 0, 0, 0xC0, 0, 0, 0, 0, 0, 0, 0x46}

func (d *decoder) finish() {
	f := d.f
	switch {
	case d.text != "":
		f.Text = d.text
	case len(d.body) > 0:
		f.Text = d.str8(d.body)
	}
	switch {
	case len(d.html) > 0 && d.htmlUni:
		f.HTML = cut(codepage.UTF16(d.html))
	case len(d.html) > 0:
		f.HTML = cut(htmlText(d.html, d.htmlC))
	}
	if len(d.rtfBody) > 0 && (f.HTML == "" || f.Text == "") {
		// A stream that is cut still gives the start of the text.
		if doc, _ := rtf.Decompress(d.rtfBody); len(doc) > 0 {
			if h, ok := rtf.HTML(doc); ok && f.HTML == "" {
				f.HTML = h
			} else if !ok && f.Text == "" && f.HTML == "" {
				f.Text = rtf.Text(doc)
			}
		}
	}
	f.Text = strings.ReplaceAll(f.Text, "\r\n", "\n")
	for _, a := range d.atts {
		out := Attachment{Type: a.mime, ContentID: a.cid, Data: a.data}
		for _, n := range []string{a.long, a.display, a.short, a.title} {
			if n != "" {
				out.Name = n
				break
			}
		}
		if a.object && len(a.data) >= 16 {
			out.Data = a.data[16:]
			if [16]byte(a.data[:16]) == iidMessage && d.depth < maxDepth {
				// What could be read of it is good enough to show.
				out.Message, _ = decode(out.Data, d.depth+1)
			}
		}
		if out.Data == nil && out.Name == "" && out.Message == nil {
			continue // an attachment with nothing in it
		}
		f.Attachments = append(f.Attachments, out)
	}
}

// htmlText is an HTML body as UTF-8. cp is the code page the message
// names, 0 when it names none.
func htmlText(b []byte, cp int) string {
	switch {
	case cp != 0:
		return codepage.Decode(cp, b)
	case utf8.Valid(b):
		return string(b)
	}
	return codepage.Decode(1252, b)
}

// cut ends a string at its first NUL.
func cut(s string) string {
	if i := strings.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

// str8 is an 8-bit string of the stream as UTF-8.
func (d *decoder) str8(b []byte) string { return cut(codepage.Decode(d.cp, b)) }

// str is the value of a text property; ok is false for another type.
func (d *decoder) str(typ uint16, v []byte) (string, bool) {
	switch typ {
	case ptString8:
		return d.str8(v), true
	case ptUnicode:
		return cut(codepage.UTF16(v)), true
	}
	return "", false
}

// num is the value of a number property, 0 for another type.
func num(typ uint16, v []byte) int {
	switch {
	case typ == ptInt32 && len(v) >= 4:
		return int(int32(binary.LittleEndian.Uint32(v)))
	case typ == ptInt16 && len(v) >= 2:
		return int(int16(binary.LittleEndian.Uint16(v)))
	}
	return 0
}

// fixed is the size of a property type that has one size, 0 for the
// others.
func fixed(typ uint16) int {
	switch typ {
	case ptInt16, ptBool:
		return 2
	case ptInt32, ptFloat, ptError:
		return 4
	case ptDouble, ptMoney, ptAppTime, ptInt64, ptTime:
		return 8
	case ptGUID:
		return 16
	}
	return 0
}

// props reads a list of MAPI properties (MS-OXTNEF 2.1.3.4) and calls fn
// for each one with its values. It stops at the first thing it cannot
// read: the properties before it stay.
func props(b []byte, fn func(id, typ uint16, vals [][]byte)) {
	if len(b) < 4 {
		return
	}
	count := binary.LittleEndian.Uint32(b)
	b = b[4:]
	take := func(n uint64) ([]byte, bool) {
		pad := (n + 3) &^ 3
		if n > uint64(len(b)) {
			return nil, false
		}
		v := b[:n]
		b = b[min(pad, uint64(len(b))):]
		return v, true
	}
	u32 := func() (uint32, bool) {
		v, ok := take(4)
		if !ok {
			return 0, false
		}
		return binary.LittleEndian.Uint32(v), true
	}
	for i := uint32(0); i < count && len(b) >= 4; i++ {
		typ := binary.LittleEndian.Uint16(b)
		id := binary.LittleEndian.Uint16(b[2:])
		b = b[4:]
		if id >= 0x8000 {
			// A named property: a GUID, then a number or a name.
			if _, ok := take(16); !ok {
				return
			}
			kind, ok := u32()
			if !ok {
				return
			}
			if kind == 0 {
				if _, ok := u32(); !ok {
					return
				}
			} else {
				n, ok := u32()
				if !ok {
					return
				}
				if _, ok := take(uint64(n)); !ok {
					return
				}
			}
		}
		base := typ &^ ptMulti
		size := fixed(base)
		var vals [][]byte
		switch {
		case size > 0 && typ&ptMulti == 0:
			v, ok := take(uint64(size))
			if !ok {
				return
			}
			vals = [][]byte{v}
		case size > 0, base == ptString8, base == ptUnicode, base == ptBinary, base == ptObject:
			n, ok := u32()
			if !ok {
				return
			}
			for range n {
				vsize := uint64(size)
				if size == 0 {
					l, ok := u32()
					if !ok {
						return
					}
					vsize = uint64(l)
				}
				v, ok := take(vsize)
				if !ok {
					return
				}
				if len(vals) < maxValues {
					vals = append(vals, v)
				}
			}
		default:
			return // a type with a size that is not known
		}
		fn(id, base, vals)
	}
}
