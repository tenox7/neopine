// Package codepage turns text in a Windows code page into UTF-8. Outlook
// data (winmail.dat, .pst files, RTF bodies) names its text encodings by
// code page number.
package codepage

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// UTF8 is the code page number of UTF-8.
const UTF8 = 65001

// bad stands for bytes that are no text.
const bad = string(utf8.RuneError)

var pages = map[int]encoding.Encoding{
	437:   charmap.CodePage437,
	850:   charmap.CodePage850,
	852:   charmap.CodePage852,
	855:   charmap.CodePage855,
	858:   charmap.CodePage858,
	860:   charmap.CodePage860,
	862:   charmap.CodePage862,
	863:   charmap.CodePage863,
	865:   charmap.CodePage865,
	866:   charmap.CodePage866,
	874:   charmap.Windows874,
	932:   japanese.ShiftJIS,
	936:   simplifiedchinese.GBK,
	949:   korean.EUCKR,
	950:   traditionalchinese.Big5,
	1250:  charmap.Windows1250,
	1251:  charmap.Windows1251,
	1252:  charmap.Windows1252,
	1253:  charmap.Windows1253,
	1254:  charmap.Windows1254,
	1255:  charmap.Windows1255,
	1256:  charmap.Windows1256,
	1257:  charmap.Windows1257,
	1258:  charmap.Windows1258,
	10000: charmap.Macintosh,
	10007: charmap.MacintoshCyrillic,
	20866: charmap.KOI8R,
	21866: charmap.KOI8U,
	20932: japanese.EUCJP,
	50220: japanese.ISO2022JP,
	50221: japanese.ISO2022JP,
	50222: japanese.ISO2022JP,
	51932: japanese.EUCJP,
	51949: korean.EUCKR,
	52936: simplifiedchinese.HZGB2312,
	54936: simplifiedchinese.GB18030,
	28591: charmap.ISO8859_1,
	28592: charmap.ISO8859_2,
	28593: charmap.ISO8859_3,
	28594: charmap.ISO8859_4,
	28595: charmap.ISO8859_5,
	28596: charmap.ISO8859_6,
	28597: charmap.ISO8859_7,
	28598: charmap.ISO8859_8,
	28599: charmap.ISO8859_9,
	28603: charmap.ISO8859_13,
	28605: charmap.ISO8859_15,
}

// Known reports whether Decode has a table for the code page.
func Known(cp int) bool {
	switch cp {
	case UTF8, 20127, 1200, 1201:
		return true
	}
	return pages[cp] != nil
}

// Decode returns b, text in code page cp, as UTF-8. An unknown code page
// is read as Windows-1252, the most common one. Bytes that are no text
// become U+FFFD. The result is never longer than 4 times the input.
func Decode(cp int, b []byte) string {
	switch cp {
	case UTF8:
		return strings.ToValidUTF8(string(b), bad)
	case 20127:
		return ascii(b)
	case 1200:
		return UTF16(b)
	case 1201:
		sw := make([]byte, len(b)&^1)
		for i := 0; i+1 < len(b); i += 2 {
			sw[i], sw[i+1] = b[i+1], b[i]
		}
		return UTF16(sw)
	}
	stateful := cp == 50220 || cp == 50221 || cp == 50222 || cp == 52936
	if !stateful && plain(b) {
		return string(b)
	}
	enc := pages[cp]
	if enc == nil {
		enc = charmap.Windows1252
	}
	out, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return ascii(b)
	}
	return string(out)
}

// UTF16 returns b, little-endian UTF-16, as UTF-8. An odd last byte is
// dropped.
func UTF16(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	var sb strings.Builder
	sb.Grow(len(u))
	for _, r := range utf16.Decode(u) {
		if r == utf8.RuneError {
			sb.WriteString(bad)
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func plain(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

func ascii(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b))
	for _, c := range b {
		if c >= 0x80 {
			sb.WriteString(bad)
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// OfCharset is the code page of an RTF font charset (\fcharsetN) or a
// Windows LOGFONT charset; 0 when it names none.
func OfCharset(n int) int {
	switch n {
	case 0:
		return 1252
	case 77:
		return 10000
	case 128:
		return 932
	case 129, 130:
		return 949
	case 134:
		return 936
	case 136:
		return 950
	case 161:
		return 1253
	case 162:
		return 1254
	case 163:
		return 1258
	case 177:
		return 1255
	case 178:
		return 1256
	case 186:
		return 1257
	case 204:
		return 1251
	case 222:
		return 874
	case 238:
		return 1250
	}
	return 0
}
