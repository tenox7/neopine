package pst_test

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/pst"
	"github.com/tenox7/neopine/internal/pst/psttest"
)

func open(t testing.TB, b []byte) *pst.File {
	t.Helper()
	f, err := pst.New(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return f
}

// flat lists the folders of a description as the reader gives them:
// parents first.
func flat(list []*psttest.Folder, path string, out *[]string, by map[string]*psttest.Folder) {
	for _, f := range list {
		p := path + "/" + f.Name
		*out = append(*out, p)
		by[p] = f
		flat(f.Folders, p, out, by)
	}
}

func wantAddr(a psttest.Address) pst.Address {
	switch {
	case a.Type == "EX" && a.SMTP != "":
		return pst.Address{Name: a.Name, Email: a.SMTP}
	case a.Type == "EX":
		return pst.Address{Name: a.Name}
	}
	return pst.Address{Name: a.Name, Email: a.Email}
}

func checkMessage(t *testing.T, where string, got *pst.Message, want *psttest.Message) {
	t.Helper()
	class := want.Class
	if class == "" {
		class = "IPM.Note"
	}
	if got.Subject != want.Subject || got.Class != class {
		t.Errorf("%s: subject %q class %q, want %q %q", where, got.Subject, got.Class, want.Subject, class)
	}
	if got.From != wantAddr(want.From) {
		t.Errorf("%s: from %+v, want %+v", where, got.From, wantAddr(want.From))
	}
	if len(got.Recipients) != len(want.To) {
		t.Errorf("%s: %d recipients, want %d", where, len(got.Recipients), len(want.To))
	} else {
		for i, r := range want.To {
			kind := max(1, r.Kind)
			if got.Recipients[i].Address != wantAddr(r) || got.Recipients[i].Kind != kind {
				t.Errorf("%s: recipient %d: %+v, want %+v kind %d", where, i, got.Recipients[i], wantAddr(r), kind)
			}
		}
	}
	if len(want.RTF) == 0 && (got.Text != want.Text || got.HTML != want.HTML) {
		t.Errorf("%s: text %q html %q, want %q %q", where, got.Text, got.HTML, want.Text, want.HTML)
	}
	if got.Headers != want.Headers || got.MessageID != want.MessageID {
		t.Errorf("%s: headers %q id %q", where, got.Headers, got.MessageID)
	}
	if !want.Date.IsZero() && !got.Date.Equal(want.Date) {
		t.Errorf("%s: date %v, want %v", where, got.Date, want.Date)
	}
	if read := got.Flags&pst.FlagRead != 0; read == want.Unread || got.Flagged != want.Flagged || got.Replied != want.Replied {
		t.Errorf("%s: read %v flagged %v replied %v", where, read, got.Flagged, got.Replied)
	}
	if len(got.Problems) > 0 {
		t.Errorf("%s: problems %v", where, got.Problems)
	}
	if len(got.Attachments) != len(want.Attach) {
		t.Fatalf("%s: %d attachments, want %d", where, len(got.Attachments), len(want.Attach))
	}
	for i, a := range want.Attach {
		g := got.Attachments[i]
		if g.Name != a.Name || g.Type != a.Type || g.ContentID != a.CID || g.Hidden != a.Hidden || !bytes.Equal(g.Data, a.Data) {
			t.Errorf("%s: attachment %d: %q %q %q hidden %v, %d bytes", where, i, g.Name, g.Type, g.ContentID, g.Hidden, len(g.Data))
		}
		if (g.Message != nil) != (a.Message != nil) {
			t.Fatalf("%s: attachment %d: message %v", where, i, g.Message != nil)
		}
		if a.Message != nil {
			checkMessage(t, where+" > "+a.Name, g.Message, a.Message)
		}
	}
}

func check(t *testing.T, b []byte, want *psttest.File) {
	t.Helper()
	f := open(t, b)
	folders, err := f.Folders()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	by := map[string]*psttest.Folder{}
	flat(want.Folders, "", &paths, by)
	name := map[uint32]string{}
	var got []string
	for _, fo := range folders {
		name[fo.ID] = name[fo.Parent] + "/" + fo.Name
		got = append(got, name[fo.ID])
	}
	if strings.Join(got, "\n") != strings.Join(paths, "\n") {
		t.Fatalf("folders:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(paths, "\n"))
	}
	for _, fo := range folders {
		w := by[name[fo.ID]]
		unread := 0
		for _, m := range w.Messages {
			if m.Unread {
				unread++
			}
		}
		class := w.Class
		if class == "" {
			class = "IPF.Note"
		}
		if fo.Count != len(w.Messages) || fo.Unread != unread || fo.Class != class {
			t.Errorf("%s: count %d unread %d class %q", name[fo.ID], fo.Count, fo.Unread, fo.Class)
		}
		list, err := f.Messages(fo.ID)
		if err != nil || len(list) != len(w.Messages) {
			t.Fatalf("%s: %d messages, want %d: %v", name[fo.ID], len(list), len(w.Messages), err)
		}
		for i, s := range list {
			m := w.Messages[i]
			where := fmt.Sprintf("%s #%d", name[fo.ID], i+1)
			if s.Subject != m.Subject || s.From != m.From.Name || !s.Date.Equal(m.Date) ||
				(s.Flags&pst.FlagRead != 0) == m.Unread || (s.Flags&pst.FlagHasAttach != 0) != (len(m.Attach) > 0) ||
				s.Flagged != m.Flagged || s.Replied != m.Replied {
				t.Errorf("%s: list line %+v", where, s)
			}
			full, err := f.Message(s.ID)
			if err != nil {
				t.Fatalf("%s: %v", where, err)
			}
			checkMessage(t, where, full, m)
			if a := f.From(s.ID); a != wantAddr(m.From) {
				t.Errorf("%s: From gives %+v", where, a)
			}
		}
	}
}

// Every kind of file, every encoding of the data, and small blocks that
// make trees of little data: all read the same.
func TestRead(t *testing.T) {
	for _, o := range []psttest.Options{
		{}, {Crypt: 1}, {Crypt: 2}, {ANSI: true}, {ANSI: true, Crypt: 1}, {ANSI: true, Crypt: 2},
		{Block: 200}, {Block: 200, Crypt: 1}, {ANSI: true, Block: 200}, {NoTop: true}, {ANSI: true, NoTop: true},
	} {
		t.Run(fmt.Sprintf("%+v", o), func(t *testing.T) {
			check(t, psttest.Build(psttest.Sample(), o), psttest.Sample())
		})
	}
}

// Text outside Windows-1252, a body in RTF, HTML in another code page.
func TestText(t *testing.T) {
	file := &psttest.File{Folders: []*psttest.Folder{{Name: "收件箱", Messages: []*psttest.Message{
		{Subject: "Zażółć 日本語 \U0001F600", From: psttest.Address{Name: "Анна", Email: "anna@example.org"},
			Text: "текст\n", Date: psttest.Day(1, 1)},
		{Subject: "cp1251", HTML: "<p>\xef\xf0</p>", Codepage: 1251, Date: psttest.Day(1, 2)},
		{Subject: "rtf text", RTF: psttest.StoredRTF(`{\rtf1\ansi one\par two}`), Date: psttest.Day(1, 3)},
		{Subject: "rtf html", RTF: psttest.StoredRTF(`{\rtf1\ansi\fromhtml1 {\*\htmltag1 <b>}x{\*\htmltag1 </b>}}`), Date: psttest.Day(1, 4)},
		{Subject: "both", Text: "plain", RTF: psttest.StoredRTF(`{\rtf1\ansi\fromhtml1 {\*\htmltag1 <i>}y{\*\htmltag1 </i>}}`), Date: psttest.Day(1, 5)},
	}}}}
	f := open(t, psttest.Build(file, psttest.Options{}))
	folders, err := f.Folders()
	if err != nil || len(folders) != 1 || folders[0].Name != "收件箱" {
		t.Fatalf("folders %+v, %v", folders, err)
	}
	list, _ := f.Messages(folders[0].ID)
	if len(list) != 5 || list[0].Subject != file.Folders[0].Messages[0].Subject || list[0].From != "Анна" {
		t.Fatalf("list %+v", list)
	}
	want := [][2]string{{"текст\n", ""}, {"", "<p>пр</p>"}, {"one\ntwo\n", ""}, {"", "<b>x</b>"}, {"plain", "<i>y</i>"}}
	for i, s := range list {
		m, err := f.Message(s.ID)
		if err != nil || m.Text != want[i][0] || m.HTML != want[i][1] {
			t.Errorf("%q: text %q html %q, %v", s.Subject, m.Text, m.HTML, err)
		}
	}
}

func TestNotPST(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("!BDN"), bytes.Repeat([]byte("x"), 4096), append([]byte("!BDN"), make([]byte, 4096)...)} {
		if _, err := pst.New(bytes.NewReader(b), int64(len(b))); !errors.Is(err, pst.ErrFormat) {
			t.Errorf("%d bytes: %v", len(b), err)
		}
	}
	// A file that is encrypted with a method this code does not know.
	b := psttest.Build(psttest.Sample(), psttest.Options{})
	b[513] = 0x10
	if _, err := pst.New(bytes.NewReader(b), int64(len(b))); !errors.Is(err, pst.ErrFormat) {
		t.Errorf("unknown encryption: %v", err)
	}
}

// walk reads all of a file, as a program does, and returns how many
// bytes of attachments it got.
func walk(f *pst.File) (n int) {
	folders, _ := f.Folders()
	for _, fo := range folders {
		list, _ := f.Messages(fo.ID)
		for _, s := range list {
			m, err := f.Message(s.ID)
			if err != nil {
				continue
			}
			for _, a := range m.Attachments {
				n += len(a.Data)
			}
		}
	}
	return n
}

// Damage does no harm: no panic, no endless work, no more data than the
// file has. NEOPINE_PST_DAMAGE=N tries N damaged files of each kind
// (default 2000).
func TestDamaged(t *testing.T) {
	rounds := 2000
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_PST_DAMAGE")); err == nil {
		rounds = n
	}
	for _, o := range []psttest.Options{{}, {ANSI: true, Crypt: 1}, {Block: 200, Crypt: 2}} {
		good := psttest.Build(psttest.Sample(), o)
		r := rand.New(rand.NewPCG(1, uint64(rounds)))
		start := time.Now()
		for i := 0; i < rounds; i++ {
			b := append([]byte(nil), good...)
			switch i % 5 {
			case 4: // numbers at their limits: sizes, counts and places
				for k := 0; k < 1+r.IntN(4); k++ {
					at := r.IntN(len(b) - 8)
					v := []uint64{0, 1, 0x7F, 0x80, 0xFF, 0x7FFF, 0xFFFF, 0x7FFFFFFF, 0xFFFFFFFF, uint64(len(b)), uint64(len(b)) - 1, 1 << 40}[r.IntN(12)]
					for n := range []int{1, 2, 4, 8}[r.IntN(4)] {
						b[at+n] = byte(v >> (8 * n))
					}
				}
			case 0: // cut
				b = b[:r.IntN(len(b))]
			case 1: // some bytes changed anywhere
				for k := 0; k < 1+r.IntN(20); k++ {
					b[r.IntN(len(b))] = byte(r.IntN(256))
				}
			case 2: // a run of the same byte
				at, c := r.IntN(len(b)), byte(r.IntN(256))
				for k := at; k < min(len(b), at+r.IntN(600)); k++ {
					b[k] = c
				}
			case 3: // a piece from another place
				at, from, n := r.IntN(len(b)), r.IntN(len(b)), r.IntN(2000)
				copy(b[at:min(len(b), at+n)], b[from:])
			}
			f, err := pst.New(bytes.NewReader(b), int64(len(b)))
			if err != nil {
				continue
			}
			if n := walk(f); n > 40*len(b) {
				t.Fatalf("%+v #%d: %d bytes of attachments from a file of %d", o, i, n, len(b))
			}
		}
		if d := time.Since(start); d > time.Duration(rounds)*150*time.Millisecond {
			t.Errorf("%+v: %d files took %v", o, rounds, d)
		}
	}
}

func FuzzRead(f *testing.F) {
	small := &psttest.File{Folders: []*psttest.Folder{{Name: "Inbox", Messages: psttest.Sample().Folders[0].Messages[:2]}}}
	for _, o := range []psttest.Options{{}, {ANSI: true}, {Crypt: 1, Block: 200}} {
		f.Add(psttest.Build(small, o))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		file, err := pst.New(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return
		}
		start := time.Now()
		if n := walk(file); n > 40*len(b)+1024 {
			t.Fatalf("%d bytes of attachments from a file of %d", n, len(b))
		}
		if d := time.Since(start); d > 20*time.Second {
			t.Fatalf("%d bytes took %v", len(b), d)
		}
	})
}

// TestWriteSamples writes the test files to the folder that
// NEOPINE_TEST_PST_WRITE names, to read them with another PST reader.
func TestWriteSamples(t *testing.T) {
	dir := os.Getenv("NEOPINE_TEST_PST_WRITE")
	if dir == "" {
		t.Skip("NEOPINE_TEST_PST_WRITE is not set")
	}
	for name, o := range map[string]psttest.Options{
		"unicode.pst": {}, "unicode-permute.pst": {Crypt: 1}, "unicode-cyclic.pst": {Crypt: 2},
		"ansi.pst": {ANSI: true}, "ansi-permute.pst": {ANSI: true, Crypt: 1}, "small-blocks.pst": {Block: 200, Crypt: 1},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), psttest.Build(psttest.Sample(), o), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
