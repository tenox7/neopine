package mailfile

import (
	"bytes"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// FuzzMailfile gives Envelope, AttachmentHint, HeaderEnd and Matches
// random bytes: no panic, and HeaderEnd stays in the message.
func FuzzMailfile(f *testing.F) {
	for _, s := range []string{
		"",
		"\n",
		"\r\n",
		"Subject: hi\n\nbody\n",
		"Subject: hi\r\n\r\nbody\r\n",
		"From: =?utf-8?b?w6k=?= <a@b>\nTo: x@y, \"q\" <z@w>\nDate: Mon, 14 Dec 2026 10:00:00 +0000\n\n",
		"Content-Type: multipart/mixed; boundary=b\n\n--b\nContent-Type: text/plain\n\nx\n--b\nContent-Type: application/pdf; name=a.pdf\n\n%PDF\n--b--\n",
		"Content-Type: multipart/mixed; boundary=\"\"\n\n--\n--\n",
		"Content-Type: message/rfc822\n\nContent-Type: message/rfc822\n\nSubject: x\n\n",
		"Subject: =?x-unknown?q?abc?=\nFrom: <<<@@@>>>\n\n",
		"Date: 99 Foo 99999 99:99:99 +9999\nIn-Reply-To: <a> <b>\n\n",
		"\x00\xff\xfe: \x80\n\n\x00",
		"Subject: no end",
		"Subject: x\n continued\n\tmore\n\nb",
	} {
		f.Add([]byte(s), "x", "a", "")
	}
	f.Fuzz(func(t *testing.T, raw []byte, text, from, body string) {
		he := HeaderEnd(raw)
		if he < 0 || he > len(raw) {
			t.Fatalf("HeaderEnd %d of %d bytes", he, len(raw))
		}
		if he < len(raw) {
			// The header ends with a blank line.
			h := raw[:he]
			if !bytes.HasSuffix(h, []byte("\n\n")) && !bytes.HasSuffix(h, []byte("\n\r\n")) &&
				!bytes.Equal(h, []byte("\n")) && !bytes.Equal(h, []byte("\r\n")) {
				t.Fatalf("HeaderEnd %d does not end on a blank line: %q", he, h)
			}
		}
		fl := mail.Flags{mail.FlagSeen: true}
		e := Envelope(7, raw, time.Unix(0, 0), fl, int64(len(raw)))
		if e == nil || e.UID != 7 || e.Flags == nil {
			t.Fatalf("bad envelope %+v", e)
		}
		_ = AttachmentHint(raw[:he])
		_ = AttachmentHint(raw)
		m := &mail.Message{Envelope: e, Raw: raw}
		_ = Matches(m, mail.Query{Text: text, From: from, Body: body, Subject: text, To: from,
			Unseen: len(text)%2 == 0, Since: time.Unix(1, 0), Before: time.Now()})
		if !Matches(m, mail.Query{}) {
			t.Fatal("the empty query must match")
		}
		if !Matches(&mail.Message{Envelope: Envelope(1, raw, time.Time{}, nil, 0), Raw: raw}, mail.Query{}) {
			t.Fatal("the empty query must match (nil flags)")
		}
	})
}
