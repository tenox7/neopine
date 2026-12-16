package mbox

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

// expectMbox is what Read must give back for a message Append got: the
// changes the format makes, written here apart from encode. CR LF becomes
// LF, the mailbox's own headers go, the header ends with one blank line,
// body lines that start with "From " get a ">" (MMDF: lines that start
// with ^A^A^A^A lose the ^A), and the text ends with a line end.
func expectMbox(raw []byte, mmdf bool) []byte {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	lines := splitLines(raw)
	var out bytes.Buffer
	i := 0
	skip := false
	for ; i < len(lines); i++ {
		l := lines[i]
		if string(l) == "\n" || string(l) == "\r\n" {
			i++
			break
		}
		if l[0] != ' ' && l[0] != '\t' {
			skip = internal(headerName(l))
		}
		q := quote(l, mmdf)
		if skip || len(q) == 0 || string(q) == "\n" || string(q) == "\r\n" || string(q) == "\r" {
			continue
		}
		out.Write(q)
		if q[len(q)-1] != '\n' {
			out.WriteByte('\n')
		}
	}
	out.WriteByte('\n')
	n := out.Len()
	for ; i < len(lines); i++ {
		out.Write(quote(lines[i], mmdf))
	}
	if b := out.Bytes(); out.Len() > n && b[len(b)-1] != '\n' {
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func quote(l []byte, mmdf bool) []byte {
	switch {
	case !mmdf && bytes.HasPrefix(l, []byte("From ")):
		return append([]byte(">"), l...)
	case mmdf && bytes.HasPrefix(l, []byte("\x01\x01\x01\x01")):
		return bytes.TrimLeft(l, "\x01")
	}
	return l
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, b)
			break
		}
		out = append(out, b[:i+1])
		b = b[i+1:]
	}
	return out
}

func fuzzOpen(t *testing.T, p string, mmdf bool, opt local.Options) *Box {
	t.Helper()
	name := "mbox"
	if mmdf {
		name = "mmdf"
	}
	mb, err := local.Lookup(name).Open(p, opt)
	if err != nil {
		t.Fatal(err)
	}
	return mb.(*Box)
}

type fmsg struct {
	uid   mail.UID
	raw   []byte
	flags mail.Flags
}

func readAll(t *testing.T, b *Box) []fmsg {
	t.Helper()
	msgs, err := b.Scan()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]fmsg, 0, len(msgs))
	for _, m := range msgs {
		raw, err := b.Read(m.UID)
		if err != nil {
			t.Fatalf("read %d: %v", m.UID, err)
		}
		h, err := b.Header(m.UID)
		if err != nil {
			t.Fatalf("header %d: %v", m.UID, err)
		}
		if !bytes.HasPrefix(raw, h) {
			t.Fatalf("header %q is not the start of %q", h, raw)
		}
		out = append(out, fmsg{m.UID, raw, m.Flags})
	}
	return out
}

func sameText(t *testing.T, what string, got, want []fmsg) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d messages, want %d", what, len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i].raw, want[i].raw) && !bytes.Equal(got[i].raw, headerEnded(want[i].raw)) {
			t.Fatalf("%s: message %d changed:\n got %q\nwant %q", what, i, got[i].raw, want[i].raw)
		}
	}
}

// headerEnded is a message without a body as Sync may write it when its
// Status headers change: its header gets a line end and a blank line.
// (It is the only change Sync may make to the text.)
func headerEnded(raw []byte) []byte {
	ended := func(b []byte) bool {
		return bytes.HasSuffix(b, []byte("\n\n")) || bytes.HasSuffix(b, []byte("\n\r\n")) ||
			bytes.Equal(b, []byte("\n")) || bytes.Equal(b, []byte("\r\n"))
	}
	if mailfile.HeaderEnd(raw) < len(raw) || ended(raw) {
		return raw
	}
	out := append([]byte(nil), raw...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	if !ended(out) {
		out = append(out, '\n')
	}
	return out
}

// FuzzMboxFile reads random bytes as an mbox or MMDF file. It must not
// panic. A flag change and a removal, written by Sync, must leave the
// text of every other message as it was, and the bytes before the first
// message too.
func FuzzMboxFile(f *testing.F) {
	f.Add([]byte(pineBox), false, uint8(1))
	f.Add([]byte("garbage\nFrom a Mon Dec 14 10:00:00 2026\nS: x\n\nb\nFrom b Mon Dec 14 10:00:00 2026\n\n"), false, uint8(0))
	f.Add([]byte("From a Mon Dec 14 10:00:00 2026\nS: x"), false, uint8(0))
	f.Add([]byte("From a Mon Dec 14 10:00:00 2026\r\nS: x\r\n\r\nb\r\n\r\nFrom b Mon Dec 14 10:00 2026\r\n"), false, uint8(1))
	f.Add([]byte("\x01\x01\x01\x01\nFrom a Mon Dec 14 10:00:00 2026\nS: x\n\nb\n\x01\x01\x01\x01\njunk\n\x01\x01\x01\x01\nS: y\n\n\x01\x01\x01\x01\n"), true, uint8(0))
	f.Add([]byte("\x01\x01\x01\x01\nS: x\n\nno end"), true, uint8(0))
	f.Add([]byte("From a Mon Dec 14 10:00:00 2026\nStatus: RO\nX-Status: DF\nX-Keywords: a,b c\n\nx\n"), false, uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, mmdf bool, pick uint8) {
		if len(data) > 1<<16 {
			return
		}
		dir := t.TempDir()
		p := filepath.Join(dir, "box")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		opt := local.Options{TempDir: filepath.Join(dir, "tmp")}
		b := fuzzOpen(t, p, mmdf, opt)
		before := readAll(t, b)
		var lead []byte
		if len(b.msgs) > 0 {
			lead = data[:b.msgs[0].start]
		}
		// A message added to a damaged file must show, and the others
		// stay (the last may get a line end).
		added := []byte("Subject: added\n\nAdded.\n")
		if err := b.Append(added, nil, time.Unix(1765706400, 0)); err != nil {
			t.Fatal(err)
		}
		after := readAll(t, b)
		if len(after) != len(before)+1 || !bytes.Equal(after[len(after)-1].raw, expectMbox(added, mmdf)) {
			t.Fatalf("append to a damaged file: %d messages, had %d\n%s", len(after), len(before), dump(after))
		}
		for i, m := range before {
			got := after[i].raw
			if !bytes.Equal(got, m.raw) && !bytes.Equal(got, append(append([]byte(nil), m.raw...), '\n')) && !bytes.Equal(got, headerEnded(m.raw)) {
				t.Fatalf("append changed message %d:\n got %q\nwant %q", i, got, m.raw)
			}
		}
		before = after
		// Flags: add to some, take away from others, then write.
		var odd, even []mail.UID
		for i, m := range before {
			if i%2 == 0 {
				even = append(even, m.uid)
			} else {
				odd = append(odd, m.uid)
			}
		}
		if err := b.SetFlags(even, []mail.Flag{mail.FlagSeen, mail.FlagFlagged, "Work"}, true); err != nil {
			t.Fatal(err)
		}
		if len(odd) > 0 {
			if err := b.SetFlags(odd, []mail.Flag{mail.FlagSeen, mail.FlagDeleted, mail.FlagAnswered}, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.Sync(); err != nil {
			t.Fatal(err)
		}
		b.Close()
		b = fuzzOpen(t, p, mmdf, opt)
		after = readAll(t, b)
		sameText(t, "after flags", after, before)
		for i, m := range after {
			if i%2 == 0 && !(m.flags.Has(mail.FlagSeen) && m.flags.Has(mail.FlagFlagged) && m.flags.Has("Work")) {
				t.Fatalf("message %d lost its new flags: %v", i, m.flags)
			}
			if i%2 == 1 && (m.flags.Has(mail.FlagSeen) || m.flags.Has(mail.FlagDeleted) || m.flags.Has(mail.FlagAnswered)) {
				t.Fatalf("message %d kept its flags: %v", i, m.flags)
			}
		}
		now, _ := os.ReadFile(p)
		if !bytes.HasPrefix(now, lead) {
			t.Fatalf("the bytes before the first message changed: %q", now)
		}
		// Remove one.
		k := int(pick) % len(after)
		if err := b.Remove([]mail.UID{after[k].uid}); err != nil {
			t.Fatal(err)
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		b = fuzzOpen(t, p, mmdf, opt)
		left := readAll(t, b)
		want := append(append([]fmsg(nil), after[:k]...), after[k+1:]...)
		sameText(t, "after remove", left, want)
		b.Close()
	})
}

// FuzzMboxAppend appends a random message to a mailbox that holds one
// message. The file must then hold two messages: the old one as it was,
// the new one as expectMbox says, also after a flag change and the
// removal of the old one.
func FuzzMboxAppend(f *testing.F) {
	for _, s := range []string{
		"Subject: hi\n\nbody\n",
		"",
		"\n",
		"Subject: no body",
		"Subject: x\r\n\r\nFrom me Mon Dec 14 10:00:00 2026\r\n>From x\r\n",
		"From me Mon Dec 14 10:00:00 2026\nSubject: starts with a From line\n\nb\n",
		"From: a\n\x01\x01\x01\x01\n\nb\n\x01\x01\x01\x01\n",
		"Subject: x\n\r\r\nbody\n",
		"Return-Path: <a\fb@c>\nSubject: form feed\n\nx\n",
		"Status: RO\nX-Status: D\nX-Keywords: a\n b\nContent-Length: 3\nX-IMAP: 1 2\n\nabc",
		"Subject: nul\x00\n\n\x00\xff\xfe\n\rFrom \r\n",
		"Subject: x\n\nlast\n\n\n",
	} {
		f.Add([]byte(s), false, int64(1765706400))
		f.Add([]byte(s), true, int64(1765706400))
	}
	f.Add([]byte("Subject: year\n\nx\n"), false, int64(253402300800)) // year 10000
	f.Add([]byte("Subject: year\n\nx\n"), false, int64(-62135596801)) // year 0
	f.Fuzz(func(t *testing.T, raw []byte, mmdf bool, unix int64) {
		if len(raw) > 1<<16 {
			return
		}
		dir := t.TempDir()
		p := filepath.Join(dir, "box")
		opt := local.Options{TempDir: filepath.Join(dir, "tmp")}
		if err := (format{name: "x", mmdf: mmdf}).Create(p); err != nil {
			t.Fatal(err)
		}
		b := fuzzOpen(t, p, mmdf, opt)
		first := []byte("Subject: first\n\nFirst.\n")
		if err := b.Append(first, mail.Flags{mail.FlagSeen: true}, time.Unix(1765706400, 0)); err != nil {
			t.Fatal(err)
		}
		date := time.Unix(unix, 0)
		fl := mail.Flags{mail.FlagFlagged: true, "Work": true}
		if err := b.Append(raw, fl, date); err != nil {
			t.Fatal(err)
		}
		want := []fmsg{{raw: expectMbox(first, mmdf)}, {raw: expectMbox(raw, mmdf)}}
		// Normalize (used by the backup) says the same as the model.
		if got := (format{name: "x", mmdf: mmdf}).Normalize(raw); !bytes.Equal(got, want[1].raw) {
			t.Fatalf("Normalize:\n got %q\nwant %q", got, want[1].raw)
		}
		check := func(what string, b *Box, want []fmsg) []fmsg {
			t.Helper()
			got := readAll(t, b)
			sameText(t, what, got, want)
			return got
		}
		got := check("append", b, want)
		if !got[1].flags.Has(mail.FlagFlagged) || !got[1].flags.Has("Work") || got[1].flags.Has(mail.FlagSeen) {
			t.Fatalf("flags of the new message: %v", got[1].flags)
		}
		b.Close()
		b = fuzzOpen(t, p, mmdf, opt)
		got = check("reopen", b, want)
		if err := b.SetFlags([]mail.UID{got[1].uid}, []mail.Flag{mail.FlagSeen, mail.FlagDeleted}, true); err != nil {
			t.Fatal(err)
		}
		if err := b.Remove([]mail.UID{got[0].uid}); err != nil {
			t.Fatal(err)
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		b = fuzzOpen(t, p, mmdf, opt)
		got = check("sync", b, want[1:])
		if !got[0].flags.Has(mail.FlagSeen) || !got[0].flags.Has(mail.FlagDeleted) || !got[0].flags.Has(mail.FlagFlagged) {
			t.Fatalf("flags after sync: %v", got[0].flags)
		}
		b.Close()
		// What Read gave back must append as expectMbox says, too.
		b = fuzzOpen(t, p, mmdf, opt)
		if err := b.Append(got[0].raw, nil, date); err != nil {
			t.Fatal(err)
		}
		again := readAll(t, b)
		if len(again) != 2 || !bytes.Equal(again[1].raw, expectMbox(got[0].raw, mmdf)) {
			t.Fatalf("append of the read text is not the same: %d messages\n%s", len(again), dump(again))
		}
		b.Close()
	})
}

func dump(ms []fmsg) string {
	var s bytes.Buffer
	for i, m := range ms {
		fmt.Fprintf(&s, "%d: %q\n", i, m.raw)
	}
	return s.String()
}
