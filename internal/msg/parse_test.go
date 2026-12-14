package msg

import (
	"strings"
	"testing"
)

func alt(plain, html string) []byte {
	return []byte("From: a@example.com\r\nSubject: t\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + plain + "\r\n" +
		"--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n" +
		"--b--\r\n")
}

func TestAlternativeBody(t *testing.T) {
	html := "<p>Dear customer,</p><p>the <strong>server</strong> is down.</p>"
	for _, tc := range []struct {
		name, plain, want string
		preferHTML        bool
	}{
		{"plain text", "Dear customer,\nthe server is down.", "text/plain", false},
		{"HTML in text/plain", html, "text/html", false},
		{"one tag in text", "<tenox@example.com> wrote:\nhi", "text/plain", false},
		{"prefer HTML", "Dear customer.", "text/html", true},
	} {
		p, err := Parse(alt(tc.plain, html), Options{PreferHTML: tc.preferHTML})
		if err != nil {
			t.Fatal(err)
		}
		if p.Body == nil || p.Body.Type != tc.want {
			t.Errorf("%s: body %v, want %s", tc.name, p.Body, tc.want)
			continue
		}
		if len(p.Attachments) != 0 {
			t.Errorf("%s: %d attachments, want 0", tc.name, len(p.Attachments))
		}
		if tc.want == "text/html" && strings.Contains(p.Text, "<p>") {
			t.Errorf("%s: text has tags: %q", tc.name, p.Text)
		}
	}
}
