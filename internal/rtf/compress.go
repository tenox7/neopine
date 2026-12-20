// Package rtf reads the RTF bodies of Outlook mail (winmail.dat and .pst
// files): the compressed form (MS-OXRTFCP), the HTML document that
// Outlook wraps in RTF (MS-OXRTFEX), and the text of other RTF.
package rtf

import (
	"encoding/binary"
	"errors"
)

// MaxSize is the largest decompressed body Decompress gives.
const MaxSize = 32 << 20

const (
	typeLZFu = 0x75465A4C // "LZFu": compressed
	typeMELA = 0x414C454D // "MELA": stored
)

// The dictionary starts with this text (MS-OXRTFCP 2.1.2.1).
const preload = "{\\rtf1\\ansi\\mac\\deff0\\deftab720{\\fonttbl;}{\\f0\\fnil \\froman \\fswiss \\fmodern \\fscript \\fdecor MS Sans SerifSymbolArialTimes New RomanCourier{\\colortbl\\red0\\green0\\blue0\r\n\\par \\pard\\plain\\f0\\fs20\\b\\i\\u\\tab\\tx"

var (
	errShort = errors.New("compressed RTF: too short")
	errType  = errors.New("compressed RTF: unknown type")
	errCut   = errors.New("compressed RTF: cut short")
	errBig   = errors.New("compressed RTF: too large")
)

// Decompress returns the RTF of a compressed RTF stream (the value of
// PR_RTF_COMPRESSED). The result is at most MaxSize, and about 8 times
// the input at most: no input makes it large. With a stream that is cut it
// returns what it read, and an error.
func Decompress(b []byte) ([]byte, error) {
	if len(b) < 16 {
		return nil, errShort
	}
	compSize := int64(binary.LittleEndian.Uint32(b[0:]))
	rawSize := int64(binary.LittleEndian.Uint32(b[4:]))
	typ := binary.LittleEndian.Uint32(b[8:])
	body := b[16:]
	// compSize counts the bytes after its own field.
	if n := compSize - 12; n >= 0 && n < int64(len(body)) {
		body = body[:n]
	}
	switch typ {
	case typeMELA:
		if rawSize > int64(len(body)) {
			return append([]byte(nil), body...), errCut
		}
		return append([]byte(nil), body[:rawSize]...), nil
	case typeLZFu:
	default:
		return nil, errType
	}
	if rawSize > MaxSize {
		return nil, errBig
	}
	// A control byte and 8 references (17 bytes) give at most 136 bytes.
	out := make([]byte, 0, min(rawSize, 8*int64(len(body))+16))
	var dict [4096]byte
	w := copy(dict[:], preload)
	put := func(c byte) {
		out = append(out, c)
		dict[w] = c
		w = (w + 1) & 4095
	}
	for i := 0; i < len(body) && int64(len(out)) < rawSize; {
		ctl := body[i]
		i++
		for bit := 0; bit < 8 && int64(len(out)) < rawSize; bit++ {
			if ctl&(1<<bit) == 0 {
				if i >= len(body) {
					return out, errCut
				}
				put(body[i])
				i++
				continue
			}
			if i+2 > len(body) {
				return out, errCut
			}
			ref := int(body[i])<<8 | int(body[i+1])
			i += 2
			off, n := ref>>4, ref&15+2
			if off == w {
				return out, nil // the end mark
			}
			for k := 0; k < n && int64(len(out)) < rawSize; k++ {
				put(dict[(off+k)&4095])
			}
		}
	}
	if int64(len(out)) < rawSize {
		return out, errCut
	}
	return out, nil
}
