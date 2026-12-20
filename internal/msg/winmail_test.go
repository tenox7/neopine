package msg

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/tnef/tneftest"
)

func b64(b []byte) string {
	s := base64.StdEncoding.EncodeToString(b)
	var sb strings.Builder
	for len(s) > 76 {
		sb.WriteString(s[:76] + "\r\n")
		s = s[76:]
	}
	return sb.String() + s + "\r\n"
}

// winmailMail is a message with a text body (when body is not "") and a
// winmail.dat part of the type typ.
func winmailMail(body, typ, name string, dat []byte) []byte {
	part := fmt.Sprintf("Content-Type: %s; name=%q\r\nContent-Transfer-Encoding: base64\r\n"+
		"Content-Disposition: attachment; filename=%q\r\n\r\n%s", typ, name, name, b64(dat))
	if body == "" {
		return []byte("From: a@example.org\r\nSubject: only TNEF\r\nMIME-Version: 1.0\r\n" + part)
	}
	return []byte("From: a@example.org\r\nSubject: with TNEF\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\n" + body + "\r\n--b\r\n" + part + "--b--\r\n")
}

func winmailSample() []byte {
	inner := tneftest.New().Subject("Inner subject").Body("inner body").File("inner.bin", []byte{1, 2, 3}).Bytes()
	return tneftest.New().Subject("TNEF subject").
		MessageProps(tneftest.Bytes(0x1013, []byte("<p>rich <b>body</b></p>"))).
		File("REPORT~1.TXT", []byte("first file\n")).
		File("PICTUR~1.PNG", []byte("\x89PNG second"),
			tneftest.Text(0x3707, "picture one.png"), tneftest.Text(0x370E, "image/png"), tneftest.Text(0x3712, "<img1@example>")).
		File(`..\..\up\evil.txt`, []byte("caf\xe9"), tneftest.Text(0x370E, "multipart/mixed")).
		Message("Inner subject", inner).
		Bytes()
}

func names(parts []*Part) string {
	var out []string
	for _, p := range parts {
		out = append(out, p.ID+" "+p.Type+" "+p.Name())
	}
	return strings.Join(out, "\n")
}

// The files of a winmail.dat are attachments of the message.
func TestWinmail(t *testing.T) {
	p, _ := Parse(winmailMail("the plain body", "application/ms-tnef", "winmail.dat", winmailSample()), Options{})
	if p.Body == nil || p.Body.Type != "text/plain" || !strings.Contains(p.Text, "the plain body") {
		t.Fatalf("body %+v, text %q", p.Body, p.Text)
	}
	want := "2.2 text/plain REPORT~1.TXT\n2.3 image/png picture one.png\n2.4 text/plain evil.txt\n" +
		"2.5.1 text/plain Inner subject.txt\n2.5.2 application/octet-stream inner.bin"
	if got := names(p.Attachments); got != want {
		t.Fatalf("attachments:\n%s\nwant:\n%s", got, want)
	}
	a := p.Attachments
	if string(a[0].Body) != "first file\n" || a[0].Disposition != "attachment" {
		t.Errorf("first: %q %q", a[0].Body, a[0].Disposition)
	}
	if string(a[1].Body) != "\x89PNG second" || a[1].ContentID != "img1@example" || p.PartByCID("img1@example") != a[1] {
		t.Errorf("second: %q cid %q", a[1].Body, a[1].ContentID)
	}
	if string(a[2].Body) != "café" {
		t.Errorf("text in another charset: %q", a[2].Body)
	}
	if string(a[3].Body) != "inner body" || string(a[4].Body) != "\x01\x02\x03" {
		t.Errorf("inner message: %q %q", a[3].Body, a[4].Body)
	}
	// The same with other names for the part.
	for _, c := range [][2]string{{"application/vnd.ms-tnef", "x.bin"}, {"application/octet-stream", "WINMAIL.DAT"}, {"application/octet-stream", "mail.tnef"}} {
		p, _ := Parse(winmailMail("body", c[0], c[1], winmailSample()), Options{})
		if len(p.Attachments) != 5 {
			t.Errorf("%v: %d attachments", c, len(p.Attachments))
		}
	}
	// Not TNEF inside, or not called so: the part stays.
	for _, c := range []struct {
		typ, name string
		dat       []byte
	}{{"application/ms-tnef", "winmail.dat", []byte("not TNEF")}, {"application/octet-stream", "data.bin", winmailSample()}} {
		p, _ := Parse(winmailMail("body", c.typ, c.name, c.dat), Options{})
		if len(p.Attachments) != 1 || p.Attachments[0].Name() != c.name || p.Attachments[0].Info != "" {
			t.Errorf("%s %s: %s", c.typ, c.name, names(p.Attachments))
		}
	}
}

// A message that is a winmail.dat and nothing else: its text is the body.
func TestWinmailBody(t *testing.T) {
	p, _ := Parse(winmailMail("", "application/ms-tnef", "winmail.dat", winmailSample()), Options{})
	if p.Body == nil || p.Body.Type != "text/html" || !strings.Contains(p.Text, "rich *body*") || !p.FromHTML {
		t.Fatalf("body %+v, text %q", p.Body, p.Text)
	}
	if len(p.Attachments) != 5 || p.Attachments[0].Name() != "REPORT~1.TXT" {
		t.Fatalf("attachments:\n%s", names(p.Attachments))
	}
	// Text only, no files.
	dat := tneftest.New().Body("just text\r\nline 2").Bytes()
	p, _ = Parse(winmailMail("", "application/ms-tnef", "winmail.dat", dat), Options{})
	if p.Body == nil || p.Text != "just text\nline 2" || len(p.Attachments) != 0 {
		t.Fatalf("text %q, attachments:\n%s", p.Text, names(p.Attachments))
	}
	// RTF only.
	dat = tneftest.New().MessageProps(tneftest.Bytes(0x1009, tneftest.StoredRTF(`{\rtf1\ansi one\par two}`))).Bytes()
	p, _ = Parse(winmailMail("", "application/ms-tnef", "winmail.dat", dat), Options{})
	if p.Text != "one\ntwo\n" {
		t.Fatalf("RTF text %q", p.Text)
	}
}

// A winmail.dat with no files (the rich text of the body, a meeting):
// the part stays, with a note.
func TestWinmailNoFiles(t *testing.T) {
	dat := tneftest.New().Subject("s").MessageProps(tneftest.Bytes(0x1013, []byte("<p>rich</p>"))).Bytes()
	p, _ := Parse(winmailMail("the plain body", "application/ms-tnef", "winmail.dat", dat), Options{})
	if len(p.Attachments) != 1 || p.Attachments[0].Name() != "winmail.dat" || p.Attachments[0].Info == "" {
		t.Fatalf("attachments:\n%s", names(p.Attachments))
	}
	if !strings.Contains(p.Text, "the plain body") || strings.Contains(p.Text, "rich") {
		t.Fatalf("text %q", p.Text)
	}
}

// Many files in many winmail.dat parts: the count of parts has its limit.
func TestWinmailLimit(t *testing.T) {
	b := tneftest.New()
	for i := 0; i < 4000; i++ {
		b.File(fmt.Sprintf("f%d", i), []byte{1})
	}
	part := "--b\r\nContent-Type: application/ms-tnef\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64(b.Bytes())
	raw := "Content-Type: multipart/mixed; boundary=b\r\n\r\n" + strings.Repeat(part, 4) + "--b--\r\n"
	p, _ := Parse([]byte(raw), Options{})
	if n := len(p.Parts); n > maxParts+8 || n < maxParts-8 {
		t.Fatalf("%d parts", n)
	}
}

func TestWinmailText(t *testing.T) {
	dat := tneftest.New().Subject("Team meeting\x1b[31m").Attr(1, 0x00078008, []byte("IPM.Microsoft Schedule.MtgReq\x00")).
		MessageProps(tneftest.Bytes(0x1013, []byte("<p>Room <b>one</b></p>"))).Bytes()
	p, _ := Parse(winmailMail("the plain body", "application/ms-tnef", "winmail.dat", dat), Options{})
	if len(p.Attachments) != 1 {
		t.Fatalf("attachments:\n%s", names(p.Attachments))
	}
	text, ok := WinmailText(p.Attachments[0])
	if !ok || !strings.Contains(text, "Subject: Team meeting") || strings.Contains(text, "\x1b") ||
		!strings.Contains(text, "Kind: IPM.Microsoft Schedule.MtgReq") || !strings.Contains(StripStyle(text), "Room one") {
		t.Errorf("ok %v, text %q", ok, text)
	}
	if text, ok := WinmailText(&Part{Type: "application/ms-tnef", Body: tneftest.New().Bytes()}); !ok || !strings.Contains(text, "no text and no files") {
		t.Errorf("empty: ok %v, text %q", ok, text)
	}
	if _, ok := WinmailText(&Part{Type: "application/pdf", Body: []byte("%PDF")}); ok {
		t.Error("a PDF taken as a winmail.dat")
	}
	if _, ok := WinmailText(nil); ok {
		t.Error("nil")
	}
}
