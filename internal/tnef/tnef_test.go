package tnef

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/tnef/tneftest"
)

func sample() []byte {
	b := tneftest.New()
	b.Attr(1, 0x00069007, append(tneftest.U32(1250), tneftest.U32(0)...))
	b.Attr(1, 0x00078008, []byte("IPM.Note\x00"))
	b.Attr(1, 0x00018004, []byte("Za\xbf\xf3\xb3\xe6\x00"))
	b.Attr(1, 0x0002800C, []byte("old body\r\nline 2\x00"))
	b.Attr(1, 0x00069003, tneftest.Props(
		tneftest.Prop{ID: 0x8501, Type: ptInt32, Vals: [][]byte{tneftest.U32(7)}, Named: "x-custom"},
		tneftest.Prop{ID: 0x0E1F, Type: ptBool, Vals: [][]byte{{1, 0}}},
		tneftest.Prop{ID: 0x1234, Type: ptMulti | ptInt32, Vals: [][]byte{tneftest.U32(1), tneftest.U32(2)}},
		tneftest.Prop{ID: 0x1235, Type: ptMulti | ptUnicode, Vals: [][]byte{tneftest.Wide("a"), tneftest.Wide("bcd")}},
		tneftest.Prop{ID: prInternetCPID, Type: ptInt32, Vals: [][]byte{tneftest.U32(1251)}},
		tneftest.Prop{ID: prBody, Type: ptUnicode, Vals: [][]byte{tneftest.Wide("Body: é€")}},
		tneftest.Prop{ID: prBodyHTML, Type: ptBinary, Vals: [][]byte{[]byte("<p>\xef\xf0</p>")}},
	))
	// A file with the old attributes only.
	b.Attr(2, 0x00069002, make([]byte, 14))
	b.Attr(2, 0x00018010, []byte("REPORT~1.TXT\x00"))
	b.Attr(2, 0x0006800F, []byte("first file"))
	// A file with MAPI properties: long name, type, content ID.
	b.Attr(2, 0x00069002, make([]byte, 14))
	b.Attr(2, 0x0006800F, []byte("\x89PNG second"))
	b.Attr(2, 0x00018010, []byte("PICTUR~1.PNG\x00"))
	b.Attr(2, 0x00069005, tneftest.Props(
		tneftest.Prop{ID: prAttachLongName, Type: ptUnicode, Vals: [][]byte{tneftest.Wide("picture one.png")}},
		tneftest.Prop{ID: prAttachMimeTag, Type: ptString8, Vals: [][]byte{[]byte("image/png\x00")}},
		tneftest.Prop{ID: prAttachCID, Type: ptUnicode, Vals: [][]byte{tneftest.Wide("img1@example")}},
	))
	// A message in the message.
	in := tneftest.New()
	in.Attr(1, 0x00018004, []byte("Inner subject\x00"))
	in.Attr(1, 0x0002800C, []byte("inner body\x00"))
	in.Attr(2, 0x00069002, make([]byte, 14))
	in.Attr(2, 0x00018010, []byte("inner.bin\x00"))
	in.Attr(2, 0x0006800F, []byte{1, 2, 3})
	b.Attr(2, 0x00069002, make([]byte, 14))
	b.Attr(2, 0x00069005, tneftest.Props(
		tneftest.Prop{ID: prAttachData, Type: ptObject, Vals: [][]byte{append(iidMessage[:], in.Bytes()...)}},
		tneftest.Prop{ID: prDisplayName, Type: ptString8, Vals: [][]byte{[]byte("Inner subject\x00")}},
	))
	return b.Bytes()
}

func TestDecode(t *testing.T) {
	f, err := Decode(sample())
	if err != nil {
		t.Fatal(err)
	}
	if f.Subject != "Zażółć" || f.Class != "IPM.Note" {
		t.Errorf("subject %q, class %q", f.Subject, f.Class)
	}
	if f.Text != "Body: é€" {
		t.Errorf("text %q", f.Text)
	}
	if f.HTML != "<p>пр</p>" {
		t.Errorf("html %q", f.HTML)
	}
	if len(f.Attachments) != 3 {
		t.Fatalf("%d attachments, want 3", len(f.Attachments))
	}
	a := f.Attachments
	if a[0].Name != "REPORT~1.TXT" || string(a[0].Data) != "first file" || a[0].Type != "" {
		t.Errorf("first: %+v", a[0])
	}
	if a[1].Name != "picture one.png" || a[1].Type != "image/png" || a[1].ContentID != "img1@example" || string(a[1].Data) != "\x89PNG second" {
		t.Errorf("second: %+v", a[1])
	}
	m := a[2].Message
	if a[2].Name != "Inner subject" || m == nil || m.Subject != "Inner subject" || m.Text != "inner body" ||
		len(m.Attachments) != 1 || m.Attachments[0].Name != "inner.bin" || !bytes.Equal(m.Attachments[0].Data, []byte{1, 2, 3}) {
		t.Errorf("third: %+v, message %+v", a[2], m)
	}
}

// The old body attribute, and the RTF body, when the properties have no
// text.
func TestBodies(t *testing.T) {
	b := tneftest.New()
	b.Attr(1, 0x00069007, append(tneftest.U32(1252), tneftest.U32(0)...))
	b.Attr(1, 0x0002800C, []byte("caf\xe9\r\nline 2\x00"))
	f, err := Decode(b.Bytes())
	if err != nil || f.Text != "café\nline 2" || f.HTML != "" {
		t.Errorf("attBody: %q, %q, %v", f.Text, f.HTML, err)
	}

	b = tneftest.New()
	b.Attr(1, 0x00069003, tneftest.Props(tneftest.Prop{ID: prRTFCompressed, Type: ptBinary, Vals: [][]byte{tneftest.StoredRTF(`{\rtf1\ansi one\par two}`)}}))
	f, _ = Decode(b.Bytes())
	if f.Text != "one\ntwo\n" || f.HTML != "" {
		t.Errorf("RTF text: %q, %q", f.Text, f.HTML)
	}
	b = tneftest.New()
	b.Attr(1, 0x00069003, tneftest.Props(tneftest.Prop{ID: prRTFCompressed, Type: ptBinary, Vals: [][]byte{tneftest.StoredRTF(`{\rtf1\ansi\fromhtml1 {\*\htmltag1 <b>}x{\*\htmltag1 </b>}}`)}}))
	f, _ = Decode(b.Bytes())
	if f.HTML != "<b>x</b>" || f.Text != "" {
		t.Errorf("RTF HTML: %q, %q", f.Text, f.HTML)
	}
}

// A broken stream gives what was read before the break.
func TestBroken(t *testing.T) {
	good := sample()
	if f, err := Decode([]byte("not TNEF at all")); f != nil || err == nil {
		t.Errorf("no TNEF: %v, %v", f, err)
	}
	if Is(nil) || Is(good[:5]) || !Is(good[:6]) {
		t.Error("Is")
	}
	f, err := Decode(append(append([]byte{}, good...), "garbage at the end"...))
	if err == nil || len(f.Attachments) != 3 {
		t.Errorf("garbage at the end: %d attachments, %v", len(f.Attachments), err)
	}
	for n := 6; n < len(good); n += 7 {
		f, _ := Decode(good[:n])
		if f == nil {
			t.Fatalf("cut at %d: nothing", n)
		}
	}
	// A message in a message in a message ...: the depth has a limit.
	deep := tneftest.New().Attr(1, 0x00018004, []byte("bottom\x00")).Bytes()
	for i := 0; i < 50; i++ {
		b := tneftest.New()
		b.Attr(2, 0x00069002, make([]byte, 14))
		b.Attr(2, 0x00069005, tneftest.Props(tneftest.Prop{ID: prAttachData, Type: ptObject, Vals: [][]byte{append(iidMessage[:], deep...)}}))
		deep = b.Bytes()
	}
	f, err = Decode(deep)
	n := 0
	for f != nil && len(f.Attachments) == 1 {
		f = f.Attachments[0].Message
		n++
	}
	if err != nil || n != maxDepth+1 {
		t.Errorf("depth %d, want %d (%v)", n, maxDepth+1, err)
	}
	// Too many attachments.
	b := tneftest.New()
	for i := 0; i < maxAttachments+10; i++ {
		b.Attr(2, 0x00069002, make([]byte, 14))
		b.Attr(2, 0x0006800F, []byte{byte(i)})
	}
	if f, _ := Decode(b.Bytes()); len(f.Attachments) != maxAttachments {
		t.Errorf("%d attachments", len(f.Attachments))
	}
}

// TestSamples reads real winmail.dat files: NEOPINE_TEST_TNEF_DIR names
// their folder. It prints what each one holds, to compare with another
// TNEF reader.
func TestSamples(t *testing.T) {
	dir := os.Getenv("NEOPINE_TEST_TNEF_DIR")
	if dir == "" {
		t.Skip("NEOPINE_TEST_TNEF_DIR is not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	sort.Strings(files)
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := Decode(b)
		fmt.Printf("== %s (%v)\n", filepath.Base(name), err)
		if f == nil {
			continue
		}
		show(f, "")
	}
}

func show(f *File, in string) {
	fmt.Printf("%ssubject %q class %q text %d html %d\n", in, f.Subject, f.Class, len(f.Text), len(f.HTML))
	for _, a := range f.Attachments {
		sum := sha256.Sum256(a.Data)
		fmt.Printf("%s%x %d %q %q %q\n", in, sum[:8], len(a.Data), a.Name, a.Type, a.ContentID)
		if a.Message != nil {
			show(a.Message, in+"    ")
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(sample())
	f.Add(sample()[:200])
	f.Fuzz(func(t *testing.T, in []byte) {
		file, _ := Decode(in)
		if file == nil {
			return
		}
		var total func(f *File, depth int) int
		total = func(f *File, depth int) int {
			if depth > maxDepth {
				t.Fatalf("depth %d", depth)
			}
			for _, s := range []string{f.Subject, f.Class, f.Text, f.HTML} {
				if !utf8.ValidString(s) || strings.Contains(f.Subject, "\x00") {
					t.Fatalf("bad text %q", s)
				}
			}
			n := len(f.Text) + len(f.HTML)
			for _, a := range f.Attachments {
				n += len(a.Data)
				if a.Message != nil {
					n += total(a.Message, depth+1)
				}
			}
			return n
		}
		// A message in a message is a slice of the input again, so each
		// level can count the same bytes once more.
		if n := total(file, 0); n > (maxDepth+2)*(32*len(in)+64) {
			t.Fatalf("%d bytes in gave %d", len(in), n)
		}
	})
}
