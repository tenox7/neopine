package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hostileMessages are message texts that mailbox formats find hard: their
// own marks inside a message, no line ends, bytes that are no text.
var hostileMessages = []string{
	"x",
	"\n",
	"\r\n",
	"\r",
	"\n\n\n",
	" ",
	"\x00",
	"no header, no line end",
	"Subject: only a header\n",
	"Subject: header and blank\n\n",
	"\nbody after a first blank line\n",
	"From a@b Mon Dec 14 10:00:00 2026\nSubject: a From line first\n\nbody\n",
	"Subject: from lines\n\nFrom here\n>From there\n>>From far\nFrom\nFrom \n",
	"Subject: crlf\r\n\r\nFrom here\r\n>From there\r\nlast\r\n",
	"Subject: mixed\r\n\nline\rcr\r\n\n\r\r\n",
	"Subject: no last line end\n\nbody",
	"Subject: no last line end crlf\r\n\r\nbody",
	"Subject: mmdf\n\n\x01\x01\x01\x01\nmiddle\n\x01\x01\x01\x01\n",
	"\x01\x01\x01\x01\n",
	"\x01",
	"Subject: mbx\n\n*mbx*\n 1-Jan-2026 00:00:00 +0000,5;000000000000-00000000\nabc\n",
	"Subject: mix\n\n:msg:00000001:20261214100000+0000:00000005:\nabc\n",
	"Subject: status\nStatus: RO\nX-Status: D\nX-UID: 5\nX-IMAPbase: 1 2\nX-Keywords: a\n\nbody\nStatus: O\n",
	"Status: RO\n\nonly a status header\n",
	"Content-Length: 5\n\n123456789\nFrom x\n",
	"Subject: nul\n\nnul\x00byte\x00\n",
	"Subject: 8bit\n\n\xe9\xff\xfe\x80\n",
	"Subject: long\n\n" + strings.Repeat("x", 70000) + "\n",
	"Subject: many lines\n\n" + strings.Repeat("line\n", 5000),
	"Subject: dot\n\n.\n..\n.dot\n",
	"Subject: ends in cr\n\nbody\r",
	"Subject: spaces at the end \n\nbody \n \n",
	"Subject: =?utf-8?q?Za=C5=BC=C3=B3=C5=82=C4=87?=\n\nzażółć\n",
	">From quoted first line\n\nbody\n",
	"From \n\n",
	"\n\nFrom a@b Mon Dec 14 10:00:00 2026\n",
	strings.Repeat("\n", 100),
	strings.Repeat("From x\n", 50),
	"S00000001\n",
	"1\n",
}

// roundTrip puts the messages through a backup in the format and reads
// them back: each one is in the backup, the check finds no fault, and a
// backup that lost its state knows every copy again by its content.
func roundTrip(t testing.TB, format string, raws ...string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bk")
	s := newFake("a")
	want := 0
	for _, raw := range raws {
		s.add("INBOX", raw)
		if raw != "" {
			want++
		}
	}
	o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
	res := mustRun(t, o)
	if res.New != want {
		t.Fatalf("%s: %d new, want %d", format, res.New, want)
	}
	checkHolds(t, dir, format, s)
	if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != want {
		t.Fatalf("%s: %d copies in the mailbox, want %d", format, len(got), want)
	}
	c, err := Verify(context.Background(), Options{Dir: dir})
	if err != nil || !c.OK() || c.Copies != want || c.Extra != 0 {
		t.Fatalf("%s: verify: %+v %v", format, c, err)
	}
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("%s: second run: %d new", format, res.New)
	}
	// Without the state every copy is known by what the mailbox holds.
	for name := range tree(t, dir) {
		if strings.HasSuffix(name, stateSuffix) {
			os.Remove(filepath.Join(dir, name))
		}
	}
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("%s: run without state: %d new (the format does not give back what it got)", format, res.New)
	}
	if res := mustRun(t, Options{Dir: dir, Format: format, Sources: []Source{s.source()}, Full: true}); res.New != 0 {
		t.Fatalf("%s: full run: %d new", format, res.New)
	}
}

// TestRoundTrip: every hard message alone, then all of them in one folder.
func TestRoundTrip(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		for i, raw := range hostileMessages {
			if t.Failed() {
				return
			}
			t.Run("", func(t *testing.T) {
				defer func() {
					if t.Failed() {
						t.Logf("message %d: %q", i, short(raw))
					}
				}()
				roundTrip(t, format, raw)
			})
		}
	})
}

func TestRoundTripTogether(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		// Messages with the same ID in this format count once each: the
		// backup holds as many copies as the server has.
		roundTrip(t, format, hostileMessages...)
	})
}

func short(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

// FuzzRoundTrip: any bytes as a message, in every format.
func FuzzRoundTrip(f *testing.F) {
	for i, m := range hostileMessages {
		f.Add(byte(i), []byte(m), []byte(nil))
	}
	f.Add(byte(3), []byte("Subject: a\n\nbody\n"), []byte("Subject: b\n\nFrom x\n"))
	f.Fuzz(func(t *testing.T, which byte, a, b []byte) {
		if len(a)+len(b) > 1<<20 {
			return
		}
		formats := Formats()
		format := formats[int(which)%len(formats)]
		raws := []string{string(a)}
		if len(b) > 0 {
			raws = append(raws, string(b))
		}
		roundTrip(t, format, raws...)
	})
}
