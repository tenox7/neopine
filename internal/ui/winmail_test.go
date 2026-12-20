package ui

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/tnef/tneftest"
)

// winmailRaw is a message with a text body and a winmail.dat.
func winmailRaw(subject string, dat []byte) []byte {
	return []byte("From: Outlook User <out@example.org>\r\nSubject: " + subject + "\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nSee the files.\r\n--b\r\n" +
		"Content-Type: application/ms-tnef; name=\"winmail.dat\"\r\nContent-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: attachment; filename=\"winmail.dat\"\r\n\r\n" + base64.StdEncoding.EncodeToString(dat) + "\r\n--b--\r\n")
}

// The files of a winmail.dat show in the message and in the list of
// attachments; one with no files shows its text.
func TestWinmailViewer(t *testing.T) {
	ta := newTestApp(t, "")
	ctx := context.Background()
	files := tneftest.New().Subject("s").
		File("REPORT~1.DOC", []byte("the report"), tneftest.Text(0x3707, "report 2024.doc")).
		File("notes.txt", []byte("the notes\n")).Bytes()
	none := tneftest.New().Subject("Team meeting").MessageProps(tneftest.Bytes(0x1013, []byte("<p>Room one</p>"))).Bytes()
	for subject, dat := range map[string][]byte{"with files": files, "no files": none} {
		if err := ta.ac.Store.Append(ctx, "INBOX", winmailRaw(subject, dat), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	ta.open("INBOX")

	ta.subjectAt("with files")
	ta.key("enter")
	text := strings.Join(ta.screen(), "\n")
	for _, want := range []string{"See the files.", `"report 2024.doc"`, `"notes.txt"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the message has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "winmail.dat") {
		t.Errorf("winmail.dat shows beside its files:\n%s", text)
	}
	v := ta.a.top().(*ViewerScreen)
	if got := len(v.c.parsed.Attachments); got != 2 || string(v.c.parsed.Attachments[0].Body) != "the report" {
		t.Fatalf("%d attachments", got)
	}
	ta.key(">")
	list := strings.Join(ta.screen(), "\n")
	if _, ok := ta.a.top().(*AttachScreen); !ok || !strings.Contains(list, "report 2024.doc") || !strings.Contains(list, "notes.txt") {
		t.Fatalf("attachment list (%T):\n%s", ta.a.top(), list)
	}
	ta.key("<")
	ta.key("<")

	ta.subjectAt("no files")
	ta.key("enter")
	text = strings.Join(ta.screen(), "\n")
	if !strings.Contains(text, `"winmail.dat" (Outlook data, no files inside)`) {
		t.Errorf("no note for a winmail.dat with no files:\n%s", text)
	}
	ta.key(">")
	a, ok := ta.a.top().(*AttachScreen)
	if !ok {
		t.Fatalf("top screen is %T", ta.a.top())
	}
	for i, p := range a.parts {
		if p.Name() == "winmail.dat" {
			a.sel = i
		}
	}
	ta.key("enter")
	text = strings.Join(ta.screen(), "\n")
	if _, ok := ta.a.top().(*TextScreen); !ok || !strings.Contains(text, "Subject: Team meeting") || !strings.Contains(text, "Room one") {
		t.Errorf("the text of the winmail.dat (%T):\n%s", ta.a.top(), text)
	}
	if got := ta.opens(); len(got) != 0 {
		t.Errorf("another program was asked to open %v", got)
	}
}
