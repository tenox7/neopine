package local_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	_ "github.com/tenox7/neopine/internal/backend/local/maildirfolder"
	"github.com/tenox7/neopine/internal/mail"
)

// fuzzFormats are the formats the generic fuzz tests use. mbox and MMDF
// have their own (FuzzMboxAppend, FuzzMboxFile): their text changes more.
var fuzzFormats = []string{"mbx", "tenex", "mtx", "mix", "mx", "mh", "maildir"}

// expectText is what Read gives back for a message Append got.
func expectText(format string, raw []byte) []byte {
	switch format {
	case "mbx", "mtx":
		t := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		t = bytes.ReplaceAll(t, []byte("\n"), []byte("\r\n"))
		if len(t) == 0 && format == "mtx" {
			t = []byte("\r\n")
		}
		return t
	case "tenex":
		t := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		if len(t) == 0 {
			t = []byte("\n")
		}
		return t
	case "mix":
		var out []byte
		for i, c := range raw {
			if c == '\n' && (i == 0 || raw[i-1] != '\r') {
				out = append(out, '\r')
			}
			out = append(out, c)
		}
		return out
	}
	return raw
}

// keptFlags is what a format keeps of fs after the mailbox is opened
// again.
func keptFlags(format string, fs mail.Flags) mail.Flags {
	out := mail.Flags{}
	for f, on := range fs {
		if !on {
			continue
		}
		sys := local.IsSystem(f)
		switch format {
		case "tenex", "mtx":
			if !sys {
				continue
			}
		case "mh":
			if f != mail.FlagSeen && f != mail.FlagFlagged && f != mail.FlagAnswered && f != mail.FlagDeleted && f != mail.FlagForwarded {
				continue
			}
		case "maildir":
			if !sys && f != mail.FlagForwarded {
				continue
			}
		}
		out[f] = true
	}
	return out
}

var fuzzFlags = []mail.Flag{mail.FlagSeen, mail.FlagDeleted, mail.FlagFlagged, mail.FlagAnswered, mail.FlagDraft, mail.FlagForwarded, "Work"}

func flagsOf(bits uint8) mail.Flags {
	fs := mail.Flags{}
	for i, f := range fuzzFlags {
		if bits&(1<<i) != 0 {
			fs[f] = true
		}
	}
	return fs
}

func sameFlags(a, b mail.Flags) bool {
	n := 0
	for f, on := range a {
		if on {
			if !b.Has(f) {
				return false
			}
			n++
		}
	}
	for _, on := range b {
		if on {
			n--
		}
	}
	return n == 0
}

func openBox(t *testing.T, format, p, tmp string) local.Mailbox {
	t.Helper()
	mb, err := local.Lookup(format).Open(p, local.Options{TempDir: tmp})
	if err != nil {
		t.Fatalf("%s: open: %v", format, err)
	}
	return mb
}

type boxMsg struct {
	uid   mail.UID
	raw   []byte
	flags mail.Flags
}

func readBox(t *testing.T, mb local.Mailbox) []boxMsg {
	t.Helper()
	msgs, err := mb.Scan()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	var out []boxMsg
	last := mail.UID(0)
	for _, m := range msgs {
		if m.UID <= last {
			t.Fatalf("UIDs do not grow: %d after %d", m.UID, last)
		}
		last = m.UID
		raw, err := mb.Read(m.UID)
		if err != nil {
			t.Fatalf("read %d: %v", m.UID, err)
		}
		h, err := mb.Header(m.UID)
		if err != nil {
			t.Fatalf("header %d: %v", m.UID, err)
		}
		if !bytes.HasPrefix(raw, h) {
			t.Fatalf("header %q is not the start of %q", h, raw)
		}
		out = append(out, boxMsg{m.UID, raw, m.Flags})
	}
	return out
}

// FuzzFormatAppend appends a random message with random flags to a
// mailbox of each format that holds one message. Read must give back the
// text as expectText says, the flags as keptFlags says, also after the
// mailbox is opened again, a flag change and the removal of the other
// message.
func FuzzFormatAppend(f *testing.F) {
	// Each seed in one format, to keep go test fast; the fuzzer tries
	// the others.
	for i, s := range []string{
		"Subject: hi\n\nbody\n",
		"",
		"\n",
		"Subject: no body",
		"Subject: crlf\r\n\r\nline\r\nlone\rcr\r\r\n",
		"\x00\xff\xfe\n\n\x00",
		"1-Jan-2026 00:00:00 +0000,5;000000000000\n",
		"*mbx*\r\n0000000000000000\r\n",
		":msg:00000001:20261214100000+0000:00000005:\r\n",
		"From me Mon Dec 14 10:00:00 2026\n\nx",
		"",
		"Subject: crlf\r\n\r\nline\r\n",
		"Subject: hi\n\nbody\n",
		"Subject: hi\n\nbody\n",
	} {
		f.Add(uint8(i), []byte(s), int64(1765706400), uint8(0x55+i))
	}
	f.Add(uint8(2), []byte("Subject: year\n\nx\n"), int64(253402300800), uint8(0xff)) // year 10000
	f.Add(uint8(6), []byte("Subject: year\n\nx\n"), int64(-62135596801), uint8(0xff)) // year 0
	f.Fuzz(func(t *testing.T, which uint8, raw []byte, unix int64, bits uint8) {
		if len(raw) > 1<<16 {
			return
		}
		format := fuzzFormats[int(which)%len(fuzzFormats)]
		dir := t.TempDir()
		p, tmp := filepath.Join(dir, "box"), filepath.Join(dir, "tmp")
		if err := local.Lookup(format).Create(p); err != nil {
			t.Fatal(err)
		}
		mb := openBox(t, format, p, tmp)
		first := []byte("Subject: first\n\nFirst.\n")
		if err := mb.Append(first, mail.Flags{mail.FlagSeen: true}, time.Unix(1765706400, 0)); err != nil {
			t.Fatal(err)
		}
		fl := flagsOf(bits)
		err := mb.Append(raw, fl, time.Unix(unix, 0))
		if format == "mix" && len(raw) == 0 {
			if err == nil {
				t.Fatal("mix took an empty message")
			}
			mb.Close()
			return
		}
		if err != nil {
			t.Fatalf("%s: append: %v", format, err)
		}
		want := [][]byte{expectText(format, first), expectText(format, raw)}
		// Normalize (used by the backup) says the same as the model.
		if got := local.Normalize(local.Lookup(format), raw); !bytes.Equal(got, want[1]) {
			t.Fatalf("%s: Normalize:\n got %q\nwant %q", format, got, want[1])
		}
		check := func(what string, mb local.Mailbox, want [][]byte) []boxMsg {
			t.Helper()
			got := readBox(t, mb)
			if len(got) != len(want) {
				t.Fatalf("%s %s: %d messages, want %d", format, what, len(got), len(want))
			}
			if format == "maildir" && len(got) == 2 && !bytes.Equal(got[0].raw, want[0]) {
				// maildir keeps no order: the file times (the dates) give it.
				got[0], got[1] = got[1], got[0]
			}
			for i := range got {
				if !bytes.Equal(got[i].raw, want[i]) {
					t.Fatalf("%s %s: message %d:\n got %q\nwant %q", format, what, i, got[i].raw, want[i])
				}
			}
			return got
		}
		check("append", mb, want)
		mb.Close()
		mb = openBox(t, format, p, tmp)
		got := check("reopen", mb, want)
		if k := keptFlags(format, fl); !sameFlags(got[1].flags, k) {
			t.Fatalf("%s: flags %v, want %v", format, got[1].flags, k)
		}
		if err := mb.SetFlags([]mail.UID{got[1].uid}, []mail.Flag{mail.FlagSeen, mail.FlagDeleted}, true); err != nil {
			t.Fatal(err)
		}
		if err := mb.SetFlags([]mail.UID{got[1].uid}, []mail.Flag{mail.FlagFlagged}, false); err != nil {
			t.Fatal(err)
		}
		if err := mb.Remove([]mail.UID{got[0].uid}); err != nil {
			t.Fatal(err)
		}
		if err := mb.Close(); err != nil {
			t.Fatal(err)
		}
		mb = openBox(t, format, p, tmp)
		got = check("change", mb, want[1:])
		k := keptFlags(format, fl)
		k[mail.FlagSeen], k[mail.FlagDeleted] = true, true
		delete(k, mail.FlagFlagged)
		if !sameFlags(got[0].flags, k) {
			t.Fatalf("%s: flags after change %v, want %v", format, got[0].flags, k)
		}
		mb.Close()
	})
}

// fileFormats are the formats of one file with a record per message.
var fileFormats = []string{"mbx", "tenex", "mtx"}

// mbxHeader is an empty MBX header.
func mbxHeader() []byte {
	h := make([]byte, 2048)
	s := "*mbx*\r\n" + "6939e2a000000000\r\n" + strings.Repeat("\r\n", 30)
	copy(h, s)
	return h
}

// FuzzFormatFile reads random bytes as an MBX, Tenex or MTX file (MBX
// with a good header in front when head is set). It must not panic, and
// a flag change and a removal must leave the text of the other messages
// as it was.
func FuzzFormatFile(f *testing.F) {
	tenex := "10-Dec-2026 12:00:01 +0100,18;000000000001\nSubject: a\n\nbody\n" +
		"10-Dec-2026 13:00:01 +0100,6;000000000000\nhello\n"
	mtx := strings.ReplaceAll(tenex, "\n", "\r\n")
	mtx = strings.Replace(mtx, ",18;", ",21;", 1)
	mtx = strings.Replace(mtx, ",6;", ",7;", 1)
	mbx := " 1-Jan-2026 00:00:00 +0000,7;00000000000a-00000001\r\nhello\r\n" +
		"10-Dec-2026 12:00:01 +0100,3;000000018000-00000002\r\nabc" +
		"10-Dec-2026 12:00:01 +0100,3;000000000000-00000000\r\nxyz"
	f.Add(uint8(0), true, []byte(mbx), uint8(0))
	f.Add(uint8(0), true, []byte(mbx+"10-Dec-2026 12:00:01 +0100,99999;000000000000-00000000\r\nshort"), uint8(1))
	f.Add(uint8(0), true, []byte(mbx+"10-Dec-2026 12:00:01 +0100,99999999999999999999;000000000000-00000000\r\n"), uint8(1))
	f.Add(uint8(0), false, append(mbxHeader(), mbx...), uint8(2))
	f.Add(uint8(1), false, []byte(tenex), uint8(0))
	f.Add(uint8(1), false, []byte(tenex+"10-Dec-2026 13:00:01 +0100,999;000000000000\npartial"), uint8(1))
	f.Add(uint8(1), false, []byte(tenex+"10-Dec-2026 13:00:01 +0100,9223372036854775807;000000000000\n"), uint8(1))
	f.Add(uint8(2), false, []byte(mtx), uint8(1))
	f.Fuzz(func(t *testing.T, which uint8, head bool, data []byte, pick uint8) {
		if len(data) > 1<<16 {
			return
		}
		format := fileFormats[int(which)%len(fileFormats)]
		if format == "mbx" && head {
			data = append(mbxHeader(), data...)
		}
		dir := t.TempDir()
		p, tmp := filepath.Join(dir, "box"), filepath.Join(dir, "tmp")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		mb, err := local.Lookup(format).Open(p, local.Options{TempDir: tmp})
		if err != nil {
			return
		}
		msgs, err := mb.Scan()
		if err != nil {
			mb.Close()
			return // a bad file is refused: fine
		}
		before := readBox(t, mb)
		if len(before) != len(msgs) {
			t.Fatal("scan changed")
		}
		// A message added to a damaged file must show, or Append fails.
		added := []byte("Subject: added\n\nAdded.\n")
		if err := mb.Append(added, nil, time.Unix(1765706400, 0)); err == nil {
			after := readBox(t, mb)
			if len(after) != len(before)+1 || !bytes.Equal(after[len(after)-1].raw, expectText(format, added)) {
				t.Fatalf("%s: append to a damaged file: %d messages, had %d", format, len(after), len(before))
			}
			before = after
		}
		if len(before) == 0 {
			mb.Close()
			return
		}
		var even []mail.UID
		for i, m := range before {
			if i%2 == 0 {
				even = append(even, m.uid)
			}
		}
		if err := mb.SetFlags(even, []mail.Flag{mail.FlagSeen, mail.FlagFlagged}, true); err != nil {
			t.Fatal(err)
		}
		k := int(pick) % len(before)
		if err := mb.Remove([]mail.UID{before[k].uid}); err != nil {
			t.Fatal(err)
		}
		if err := mb.Close(); err != nil {
			t.Fatal(err)
		}
		mb = openBox(t, format, p, tmp)
		left := readBox(t, mb)
		want := append(append([]boxMsg(nil), before[:k]...), before[k+1:]...)
		if len(left) != len(want) {
			t.Fatalf("%s: %d messages after removing one of %d", format, len(left), len(before))
		}
		for i := range left {
			if !bytes.Equal(left[i].raw, want[i].raw) {
				t.Fatalf("%s: message %d changed:\n got %q\nwant %q", format, i, left[i].raw, want[i].raw)
			}
		}
		mb.Close()
	})
}

// FuzzFormatDir reads random index and message files as a MIX, MX or MH
// mailbox: no panic, and the mailbox must take a new message or refuse it.
func FuzzFormatDir(f *testing.F) {
	mixMeta := "S6939e2a0\r\nV6939e2a0\r\nL00000002\r\nN6939e2a0\r\nKWork $Forwarded\r\n"
	mixIdx := "S6939e2a0\r\n:00000001:20261210120001+0100:00000005:6939e2a0:00000000:0000002e:00000005:\r\n" +
		":00000002:20261210120001+0100:00000003:6939e2a0:00000033:0000002e:00000003:\r\n"
	mixStat := "S6939e2a0\r\n:00000001:00000001:0001:6939e2a0:\r\n:00000002:00000000:0000:6939e2a0:\r\n"
	mixData := ":msg:00000001:20261210120001+0100:00000005:\r\nhello" +
		":msg:00000002:20261210120001+0100:00000003:\r\nabc"
	f.Add(uint8(0), []byte(mixMeta), []byte(mixIdx), []byte(mixStat), []byte(mixData))
	f.Add(uint8(0), []byte(mixMeta), []byte(strings.Replace(mixIdx, "0000002e:00000005", "0000002e:ffffffff", 1)), []byte(mixStat), []byte(mixData))
	f.Add(uint8(0), []byte(mixMeta), []byte(strings.Replace(mixIdx, ":00000005:6939e2a0", ":fffffff0:6939e2a0", 1)), []byte(mixStat), []byte(mixData))
	f.Add(uint8(0), []byte(mixMeta), []byte(""), []byte(""), []byte(""))
	f.Add(uint8(1), []byte("V6939e2a0L00000003KWork\nK$Forwarded\nM00000001;00000001.0001M00000003;00000000.0000"), []byte("Subject: a\n\nb\n"), []byte("x"), []byte("Subject: c\n\n"))
	f.Add(uint8(1), []byte("Vffffffff Lffffffff"), []byte(""), []byte(""), []byte(""))
	f.Add(uint8(2), []byte("unseen: 1-3\nflagged: 2\ncur: 1\n"), []byte("Subject: a\n\nb\n"), []byte("x"), []byte("Subject: c\n\n"))
	f.Add(uint8(2), []byte("unseen: 1-16777216 16777217-33554432\n"), []byte("x"), []byte(""), []byte(""))
	f.Add(uint8(2), []byte("unseen: 9223372036854775806-9223372036854775807\n"), []byte("x"), []byte(""), []byte(""))
	f.Fuzz(func(t *testing.T, which uint8, a, b, c, d []byte) {
		if len(a)+len(b)+len(c)+len(d) > 1<<16 {
			return
		}
		formats := []string{"mix", "mx", "mh"}
		format := formats[int(which)%len(formats)]
		dir := filepath.Join(t.TempDir(), "box")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		write := func(name string, data []byte) {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		switch format {
		case "mix":
			write(".mixmeta", a)
			write(".mixindex", b)
			write(".mixstatus", c)
			write(".mix6939e2a0", d)
		case "mx":
			write(".mxindex", a)
			write("1", b)
			write("2", c)
			write("3", d)
		case "mh":
			write(".mh_sequences", a)
			write("1", b)
			write("2", c)
			write("4294967297", d)
		}
		mb, err := local.Lookup(format).Open(dir, local.Options{TempDir: filepath.Join(t.TempDir(), "tmp")})
		if err != nil {
			return
		}
		defer mb.Close()
		msgs, err := mb.Scan()
		if err != nil {
			return
		}
		for _, m := range msgs {
			if raw, err := mb.Read(m.UID); err == nil && int64(len(raw)) != m.Size && format != "mh" && format != "mx" {
				t.Fatalf("%s: read %d bytes, size says %d", format, len(raw), m.Size)
			}
			_, _ = mb.Header(m.UID)
		}
		added := []byte("Subject: added\n\nAdded.\n")
		if err := mb.Append(added, mail.Flags{mail.FlagSeen: true}, time.Unix(1765706400, 0)); err != nil {
			return
		}
		after, err := mb.Scan()
		if err != nil {
			t.Fatalf("%s: scan after append: %v", format, err)
		}
		found := 0
		for _, m := range after {
			if raw, err := mb.Read(m.UID); err == nil && bytes.Equal(raw, expectText(format, added)) {
				found++
			}
		}
		if found == 0 {
			t.Fatalf("%s: the added message is not there (%d messages)", format, len(after))
		}
	})
}
