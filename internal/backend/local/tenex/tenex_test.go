package tenex

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

var formats = []format{{name: "tenex"}, {name: "mtx", crlf: true}}

func msgText(i int) string {
	return fmt.Sprintf("From: a%d@example.com\nSubject: test %d\n\nbody %d\nline two\n", i, i, i)
}

// stored is msg as the format keeps it.
func stored(f format, s string) string {
	if f.crlf {
		return strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

func open(t *testing.T, f format, path string) *Box {
	t.Helper()
	mb, err := f.Open(path, local.Options{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return mb.(*Box)
}

func scan(t *testing.T, b *Box) []local.Msg {
	t.Helper()
	msgs, err := b.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

var date0 = time.Date(2026, 12, 10, 12, 0, 1, 0, time.FixedZone("", 3600))

func fill(t *testing.T, f format) (string, *Box) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "box")
	if err := f.Create(path); err != nil {
		t.Fatal(err)
	}
	b := open(t, f, path)
	for i := 1; i <= 3; i++ {
		fl := mail.NewFlags()
		if i == 2 {
			fl = mail.NewFlags(mail.FlagSeen, mail.FlagAnswered)
		}
		if err := b.Append([]byte(msgText(i)), fl, date0.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	return path, b
}

func TestAppendReopen(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path, b := fill(t, f)
			b.Close()
			head, _ := os.ReadFile(path)
			if !f.Detect(path, head) {
				t.Fatalf("Detect: no")
			}
			other := format{name: "x", crlf: !f.crlf}
			if other.Detect(path, head) {
				t.Fatalf("Detect: the other line end says yes")
			}
			b = open(t, f, path)
			defer b.Close()
			msgs := scan(t, b)
			if len(msgs) != 3 {
				t.Fatalf("%d messages", len(msgs))
			}
			for i, m := range msgs {
				raw, err := b.Read(m.UID)
				if err != nil {
					t.Fatal(err)
				}
				if string(raw) != stored(f, msgText(i+1)) {
					t.Errorf("message %d: %q", i+1, raw)
				}
				if !m.Date.Equal(date0.Add(time.Duration(i+1) * time.Hour)) {
					t.Errorf("message %d date %v", i+1, m.Date)
				}
				h, _ := b.Header(m.UID)
				if !strings.HasSuffix(string(h), stored(f, "test "+fmt.Sprint(i+1)+"\n\n")) {
					t.Errorf("header %q", h)
				}
			}
			if !msgs[1].Flags.Has(mail.FlagSeen) || !msgs[1].Flags.Has(mail.FlagAnswered) || msgs[0].Flags.Has(mail.FlagSeen) {
				t.Errorf("flags %v %v", msgs[0].Flags, msgs[1].Flags)
			}
		})
	}
}

func TestSetFlagsPersist(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path, b := fill(t, f)
			msgs := scan(t, b)
			if err := b.SetFlags([]mail.UID{msgs[0].UID, msgs[2].UID}, []mail.Flag{mail.FlagFlagged, mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}
			if err := b.SetFlags([]mail.UID{msgs[1].UID}, []mail.Flag{mail.FlagSeen}, false); err != nil {
				t.Fatal(err)
			}
			if got := scan(t, b); got[0].UID != msgs[0].UID || !got[0].Flags.Has(mail.FlagFlagged) {
				t.Fatalf("after SetFlags: %v", got)
			}
			b.Close()
			b = open(t, f, path)
			defer b.Close()
			got := scan(t, b)
			if !got[0].Flags.Has(mail.FlagFlagged) || !got[2].Flags.Has(mail.FlagDeleted) ||
				got[1].Flags.Has(mail.FlagSeen) || !got[1].Flags.Has(mail.FlagAnswered) {
				t.Errorf("flags after reopen: %v / %v / %v", got[0].Flags, got[1].Flags, got[2].Flags)
			}
		})
	}
}

func TestRemoveOnlyGiven(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path, b := fill(t, f)
			msgs := scan(t, b)
			before, _ := os.ReadFile(path)
			recs := append([]*rec(nil), b.msgs...)
			part := func(r *rec) []byte { return before[r.start : r.text+r.size] }
			if err := b.Remove([]mail.UID{msgs[1].UID}); err != nil {
				t.Fatal(err)
			}
			if got := scan(t, b); len(got) != 2 || got[0].UID != msgs[0].UID || got[1].UID != msgs[2].UID {
				t.Fatalf("Scan does not hide it: %v", got)
			}
			if err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(path)
			want := append(append([]byte(nil), part(recs[0])...), part(recs[2])...)
			if !bytes.Equal(after, want) {
				t.Fatalf("file after Remove:\n%q\nwant\n%q", after, want)
			}
			got := scan(t, b)
			if len(got) != 2 || got[0].UID != msgs[0].UID || got[1].UID != msgs[2].UID {
				t.Fatalf("UIDs after Sync: %v", got)
			}
			raw, _ := b.Read(got[1].UID)
			if string(raw) != stored(f, msgText(3)) {
				t.Errorf("message 3 after Sync: %q", raw)
			}
			b.Close()
		})
	}
}

func TestExternalChanges(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			path, b := fill(t, f)
			defer b.Close()
			msgs := scan(t, b)
			// Another program delivers a message.
			text := stored(f, msgText(4))
			line := fmt.Sprintf("11-Dec-2026 08:00:00 +0000,%d;000000000000%s", len(text), f.eol())
			fd, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			fd.WriteString(line + text)
			fd.Close()
			got := scan(t, b)
			if len(got) != 4 || got[0].UID != msgs[0].UID || got[2].UID != msgs[2].UID || got[3].UID <= msgs[2].UID {
				t.Fatalf("after delivery: %v", got)
			}
			// Another program removes the first message (c-client expunge).
			data, _ := os.ReadFile(path)
			r1 := b.msgs[1].start
			if err := os.WriteFile(path, data[r1:], 0o600); err != nil {
				t.Fatal(err)
			}
			old := map[mail.UID]string{}
			for i, m := range got {
				old[m.UID] = msgText(i + 1)
			}
			got = scan(t, b)
			if len(got) != 3 {
				t.Fatalf("after rewrite: %d messages", len(got))
			}
			for i, m := range got {
				raw, _ := b.Read(m.UID)
				if want, ok := old[m.UID]; ok && stored(f, want) != string(raw) {
					t.Errorf("UID %d now names other mail: %q", m.UID, raw)
				}
				if string(raw) != stored(f, msgText(i+2)) {
					t.Errorf("message %d: %q", i, raw)
				}
			}
		})
	}
}

func TestCClientFile(t *testing.T) {
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			m1 := stored(f, "Subject: one\n\nfirst\n")
			m2 := stored(f, "Subject: two\n\nsecond\n")
			eol := f.eol()
			// As c-client writes it: date, size, 10 octal user flag
			// digits, 2 octal system flag digits (seen+flagged+old).
			data := fmt.Sprintf(" 2-Dec-1992 05:53:22 -0700,%d;000000000025%s%s", len(m1), eol, m1) +
				fmt.Sprintf("10-Dec-2026 23:59:59 +0100,%d;000000000032%s%s", len(m2), eol, m2)
			path := filepath.Join(t.TempDir(), "box")
			os.WriteFile(path, []byte(data), 0o600)
			if !f.Detect(path, []byte(data)) {
				t.Fatal("Detect: no")
			}
			b := open(t, f, path)
			defer b.Close()
			got := scan(t, b)
			if len(got) != 2 {
				t.Fatalf("%d messages", len(got))
			}
			if !got[0].Flags.Has(mail.FlagSeen) || !got[0].Flags.Has(mail.FlagFlagged) || got[0].Flags.Has(mail.FlagDeleted) {
				t.Errorf("flags 1: %v", got[0].Flags)
			}
			if !got[1].Flags.Has(mail.FlagDeleted) || !got[1].Flags.Has(mail.FlagAnswered) || got[1].Flags.Has(mail.FlagSeen) {
				t.Errorf("flags 2: %v", got[1].Flags) // 032 = deleted, answered, old
			}
			want := time.Date(1992, 12, 2, 5, 53, 22, 0, time.FixedZone("", -7*3600))
			if !got[0].Date.Equal(want) {
				t.Errorf("date %v", got[0].Date)
			}
			raw, _ := b.Read(got[1].UID)
			if string(raw) != m2 {
				t.Errorf("text %q", raw)
			}
			// A flag change keeps the other bytes.
			if err := b.SetFlags([]mail.UID{got[0].UID}, []mail.Flag{mail.FlagSeen}, false); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(path)
			if want := strings.Replace(data, "000000000025", "000000000024", 1); string(after) != want {
				t.Errorf("file after SetFlags:\n%q", after)
			}
		})
	}
}
