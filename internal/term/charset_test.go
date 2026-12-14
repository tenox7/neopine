package term

import (
	"bytes"
	"os"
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
// character cut between two writes is not lost.
func TestCharsetWriter(t *testing.T) {
	l1, _ := LookupCharset("latin1")
	var out bytes.Buffer
	w := NewCharsetWriter(&out, l1)
	w.Write([]byte("\x1b[38;2;1;2;3mCaf\xc3"))
	w.Write([]byte("\xa9 ─\x1b]0;tytuł\x07🚀"))
	want := "\x1b[38;2;1;2;3mCaf\xe9 -\x1b]0;tytuł\x07??"
	if got := out.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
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
