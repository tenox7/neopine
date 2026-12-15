package term

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestLookupCharset(t *testing.T) {
	for name, want := range map[string]string{
		"latin1": "iso 8859-1", "ISO8859-2": "iso 8859-2", "iso_8859-15": "iso 8859-15", "latin9": "iso 8859-15",
		"KOI8-R": "koi8-r", "cp437": "ibm code page 437", "CP1250": "windows 1250", "windows-1251": "windows 1251",
		"C": "ascii", "US-ASCII": "ascii", "ANSI_X3.4-1968": "ascii",
	} {
		cs, err := LookupCharset(name)
		if err != nil || cs == nil || cs.Name != want {
			t.Errorf("%s: got %v %v, want %s", name, cs, err, want)
		}
	}
	for _, name := range []string{"", "auto", "UTF-8", "utf8"} {
		if cs, err := LookupCharset(name); cs != nil || err != nil {
			t.Errorf("%q: got %v %v, want UTF-8", name, cs, err)
		}
	}
	if _, err := LookupCharset("eucJP"); err == nil {
		t.Error("eucJP: no error")
	}
}

func TestLocaleCodeset(t *testing.T) {
	for _, tc := range []struct{ all, ctype, lang, want string }{
		{"", "", "", ""},
		{"", "", "pl_PL.ISO8859-2", "ISO8859-2"},
		{"", "UTF-8", "C", "UTF-8"},
		{"C", "en_US.UTF-8", "", "ascii"},
		{"", "", "ru_RU.KOI8-R@cyrillic", "KOI8-R"},
		{"", "", "en_US", ""},
	} {
		t.Setenv("LC_ALL", tc.all)
		t.Setenv("LC_CTYPE", tc.ctype)
		t.Setenv("LANG", tc.lang)
		if got := LocaleCodeset(); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestCharsetText(t *testing.T) {
	l1, _ := LookupCharset("latin1")
	l2, _ := LookupCharset("latin2")
	for _, tc := range []struct {
		cs       *Charset
		in, want string
	}{
		{l1, "Café “x” 🚀 ł", `Café "x" ?? l`},
		{l2, "Zażółć ü ß", "Zażółć ü ß"},
		{l1, "é", "é"}, // combining accent: composed first
		{ASCII, "Café", "Cafe"},
	} {
		if got := tc.cs.Text(tc.in, false); got != tc.want {
			t.Errorf("%s %q: got %q want %q", tc.cs.Name, tc.in, got, tc.want)
		}
	}
}

// TestCharsetWriter: text in Latin-1 bytes, sequences unchanged, and a
// character cut between two writes is not lost. The text of a title is
// in the charset too.
func TestCharsetWriter(t *testing.T) {
	l1, _ := LookupCharset("latin1")
	var out bytes.Buffer
	w := NewCharsetWriter(&out, l1)
	w.Write([]byte("\x1b[38;2;1;2;3mCaf\xc3"))
	w.Write([]byte("\xa9 ─\x1b]0;tytuł é\x07🚀"))
	want := "\x1b[38;2;1;2;3mCaf\xe9 -\x1b]0;tytul \xe9\x07??"
	if got := out.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// TestCharsetWriterTitle: "М" is D0 9C in UTF-8. Sent raw to a KOI8-R
// terminal, 9C is ST and ends the title early: the rest shows as text.
func TestCharsetWriterTitle(t *testing.T) {
	koi, _ := LookupCharset("koi8-r")
	var out bytes.Buffer
	NewCharsetWriter(&out, koi).Write([]byte("\x1b]2;NeoPine - Мусор\x1b\\"))
	want := "\x1b]2;NeoPine - \xed\xd5\xd3\xcf\xd2\x1b\\"
	if got := out.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// TestVTSequenceAbort: ESC, CAN and SUB end a sequence at any point, as
// on a real VT; the text after it is not lost or eaten.
func TestVTSequenceAbort(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b\x1b[7mA":     "\x1b[0;7mA", // ESC ESC
		"\x1b[1\x1b[7mA":   "\x1b[0;7mA", // ESC in a CSI
		"\x1b(\x1b[7mA":    "\x1b[0;7mA", // ESC after an intermediate
		"\x1b]0;t\x1b[7mA": "\x1b[0;7mA", // ESC ends a title without ST
		"\x1bPq#0\x1b[7mA": "\x1b[0;7mA", // and a DCS
		"\x1b]0;t\x18A":    "A",          // CAN ends a string
		"\x1b[1\x1aA":      "A",          // SUB ends a CSI
		"\x1b[1\nA":        "\n\x1b[1A",  // LF inside a CSI runs at once
		"\x1b[\xc3\xa9AB":  "B",          // UTF-8 in a CSI: dropped, 7-bit out
		"\x1b\xc3\xa9":     "e",          // ESC before text: the text stays
		"\x1b[" + strings.Repeat("1;", 200) + "mA": "A", // too long
	} {
		var out bytes.Buffer
		NewVTWriter(&out).Write([]byte(in))
		if got := out.String(); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

// TestVTPolish: ś is C5 9B in UTF-8; 9B must not start a control sequence.
func TestVTPolish(t *testing.T) {
	var out bytes.Buffer
	NewVTWriter(&out).Write([]byte("gęśla"))
	if got := out.String(); got != "gesla" {
		t.Errorf("got %q", got)
	}
	l2, _ := LookupCharset("latin2")
	out.Reset()
	v := NewVTWriter(&out)
	v.Charset = l2
	v.Write([]byte("ś─"))
	if got := out.String(); got != "\xb6\x0eq\x0f" {
		t.Errorf("latin2 VT: got %q", got)
	}
}

func TestInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	l1, _ := LookupCharset("latin1")
	w.Write([]byte("a\xe9\x1b[A\x9b"))
	w.Close()
	buf := make([]byte, 64)
	n, _ := NewInput(r, l1).Read(buf)
	if got := string(buf[:n]); got != "aé\x1b[A\x9b" {
		t.Errorf("got %q", got)
	}
}

// TestVTSaveRestore: DECSC saves the shift state. "─" left G1 on, so
// DECRC brought G1 back and "y" showed as a DEC graphic. RIS forgets G1.
func TestVTSaveRestore(t *testing.T) {
	for in, want := range map[string]string{
		"─\x1b7x\x1b8y":                    "\x0eq\x0f\x1b7x\x1b8y",
		"\x1b[7m\x1b7\x1b[0m\x1b8\x1b[1mX": "\x1b[0;7m\x1b7\x1b[0m\x1b8\x1b[0;1;7mX",
		"─\x1bc─x":                         "\x0eq\x1bc\x1b F\x1b(B\x1b)0\x0f\x0eq\x0fx",
	} {
		var out bytes.Buffer
		NewVTWriter(&out).Write([]byte(in))
		if got := out.String(); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
