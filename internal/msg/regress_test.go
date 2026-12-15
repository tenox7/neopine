package msg

import (
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// Bugs found by fuzzing, one test each.

func mixed(parts ...string) []byte {
	s := hdr + "Content-Type: multipart/mixed; boundary=b\r\n\r\n"
	for _, p := range parts {
		s += "--b\r\n" + p + "\r\n"
	}
	return []byte(s + "--b--\r\n")
}

const pdf = "Content-Type: application/pdf; name=a.pdf\r\n\r\nPDF"

// A bad part stopped the reading: it and every part after it were gone.
func TestBadPartKeepsParts(t *testing.T) {
	for name, part := range map[string]string{
		"unknown charset": "Content-Type: text/plain; charset=x-foo\r\n\r\nbody one",
		"unknown CTE":     "Content-Type: text/plain\r\nContent-Transfer-Encoding: x-uue\r\n\r\nbody one",
		"bad header":      "Content-Type: text/plain\r\nbroken line\r\n\r\nbody one",
		"dup params":      "Content-Type: text/plain; charset=utf-8; charset=utf-8\r\n\r\nbody one",
	} {
		p, _ := Parse(mixed(part, pdf), Options{})
		if !strings.Contains(p.Text, "body one") || len(p.Attachments) != 1 || p.Attachments[0].Name() != "a.pdf" {
			t.Errorf("%s: text %q, %d attachments", name, p.Text, len(p.Attachments))
		}
	}
}

// A broken header made Parse return nil: the mail did not show at all.
func TestBrokenHeader(t *testing.T) {
	for raw, want := range map[string]string{
		"From: a@example.com\r\nbroken line\r\nSubject: x\r\n\r\nbody\r\n": "body",
		"From a@b Mon Jan  1 00:00:00 2024\r\nFrom: a@b\r\n\r\nbody\r\n":   "body",
		"Bad Key: v\r\nSubject: x\r\n\r\nbody":                             "body",
		"just text, no header\r\nmore\r\n":                                 "just text, no header\nmore",
		" leading\r\nFrom: a\r\n\r\nbody":                                  "leading",
	} {
		p, err := Parse([]byte(raw), Options{})
		if err != nil || p == nil || !strings.Contains(p.Text, want) {
			t.Errorf("%q: %v, text %q", raw, err, p.Text)
		}
	}
	p, _ := Parse([]byte("From a@b Mon Jan  1 00:00:00 2024\nSubject: s\n\nbody\n"), Options{})
	if p.Subject != "s" || p.Text != "body\n" {
		t.Errorf("mbox From line: subject %q, text %q", p.Subject, p.Text)
	}
}

// A multipart without parts showed nothing.
func TestMultipartWithoutParts(t *testing.T) {
	for _, raw := range []string{
		"From: a\r\nContent-Type: multipart/mixed\r\n\r\nthe body\r\n",
		"From: a\r\nContent-Type: multipart/mixed; boundary=zz\r\n\r\nthe body\r\n",
		"From: a\r\nContent-Type: multipart/mixed; boundary=----=_P\r\n\r\n------=_P\r\n\r\nthe body\r\n------=_P--\r\n",
	} {
		if p, _ := Parse([]byte(raw), Options{}); !strings.Contains(p.Text, "the body") {
			t.Errorf("%q: text %q", raw, p.Text)
		}
	}
}

// Terminal escapes, fake style marks and newlines came through from
// headers and the body; raw Latin-1 showed as bad UTF-8.
func TestParseCleans(t *testing.T) {
	raw := "From: =?utf-8?q?Eve=1B]0;x=07?= <e@x>\r\n" +
		"Subject: =?utf-8?q?hi=0D=0AFrom:_ceo@x=1B[31m?=\r\n" +
		"To: Jos\xe9 <j@x>\r\n\r\nbody \x1b[2J\x01bold\x02 \xc2\x9b31m caf\xe9\r\n"
	p, _ := Parse([]byte(raw), Options{})
	if p.Subject != "hi  From: ceo@x[31m" {
		t.Errorf("Subject %q", p.Subject)
	}
	if p.Text != "body [2Jbold 31m café\n" {
		t.Errorf("Text %q", p.Text)
	}
	if len(p.To) != 1 || p.To[0] != (mail.Address{Name: "José", Email: "j@x"}) {
		t.Errorf("To %q", p.To)
	}
	if strings.Count(p.RawHeader(), "\n") != 3 {
		t.Errorf("an encoded newline fakes a header line:\n%s", p.RawHeader())
	}
}

// "Doe, John <j@x>" and other broken From lines had no address to answer.
func TestLooseFrom(t *testing.T) {
	for from, want := range map[string]mail.Address{
		"Doe, John <j@x>":             {Name: "Doe, John", Email: "j@x"},
		"Support [ACME] <s@acme.com>": {Name: "Support [ACME]", Email: "s@acme.com"},
		"<0@\">":                      {Name: "<0@\">"},
	} {
		p, _ := Parse([]byte("From: "+from+"\r\n\r\nx"), Options{})
		if len(p.From) != 1 || p.From[0] != want {
			t.Errorf("From %q: %q, want %q", from, p.From, want)
		}
	}
}

// Part names went to the screen and to file names as sent.
func TestPartName(t *testing.T) {
	for in, want := range map[string]string{
		"../../.ssh/authorized_keys":      "authorized_keys",
		`C:\Windows\x.dll`:                "x.dll",
		"evil\u202efdp.exe":               "evilfdp.exe",
		"a\nb\x1b.txt":                    "a b.txt",
		"..":                              "",
		"/":                               "",
		strings.Repeat("ü", 300) + ".pdf": strings.Repeat("ü", 125) + ".pdf",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
		if got := (&Part{Params: map[string]string{"name": in}}).Name(); got != want {
			t.Errorf("Name() with name=%q: %q, want %q", in, got, want)
		}
	}
}

// Base64 lost the last bytes without padding, and all after a bad line.
func TestLooseBase64(t *testing.T) {
	for in, want := range map[string]string{
		"aGVsbG8gd29ybGQ":                    "hello world",
		"aGVs\r\nbG8=\r\n":                   "hello",
		"aGk=\r\naGk=\r\n":                   "hihi",
		"aGVsbG8K\r\n*** footer ***\r\naGk=": "hello\nhi",
	} {
		if got, _ := decodeBase64([]byte(in)); string(got) != want {
			t.Errorf("decodeBase64(%q) = %q, want %q", in, got, want)
		}
	}
}

// Build sent a lone CR and NUL bare, and a "=?" subject came back decoded;
// a non-ASCII name with a backslash broke the To header.
func TestBuildWire(t *testing.T) {
	d := &Draft{
		From:      mail.Address{Name: "Müller \\ x", Email: "m@x"},
		To:        []mail.Address{{Name: "Zażółć, \"Jan\"", Email: "z@x"}},
		Subject:   "=?utf-8?q?not_encoded?=",
		Body:      "a\rb\x00c\r\n",
		MessageID: "id@x",
	}
	raw := build(t, d)
	p, _ := Parse(raw, Options{})
	if p.Subject != d.Subject || p.Text != "a\nbc\n" {
		t.Errorf("Subject %q, Text %q", p.Subject, p.Text)
	}
	if len(p.From) != 1 || p.From[0] != d.From || len(p.To) != 1 || p.To[0] != d.To[0] {
		t.Errorf("From %q, To %q", p.From, p.To)
	}
}

// A Content-Type that mime.ParseMediaType refuses lost its type and
// boundary: the body did not show.
func TestLooseContentType(t *testing.T) {
	for _, ct := range []string{
		"multipart/mixed; boundary=b; bad key=1",
		"multipart/mixed; boundary=b; boundary=c",
		"multipart/mixed; boundary=\"b\"; name",
	} {
		raw := "From: a\r\nContent-Type: " + ct + "\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nthe body\r\n--b\r\n" + pdf + "\r\n--b--\r\n"
		p, _ := Parse([]byte(raw), Options{})
		if p.Text != "the body" || len(p.Attachments) != 1 {
			t.Errorf("%q: text %q, %d attachments", ct, p.Text, len(p.Attachments))
		}
	}
}

// Plain text with a <br /> next to each line break (a billing system):
// the tags go. Plain text about HTML keeps them.
func TestPlainTextBreakTags(t *testing.T) {
	src := "We would like to inform you\n <br />Notice Period: 30 days\nTo avoid service interruption\n <br /> paying before the date\nIf you do not pay on time\n <br />expiry the service\n <br />service is stopped\n<br />\nThank you<br/>The team\n"
	want := "We would like to inform you\nNotice Period: 30 days\nTo avoid service interruption\npaying before the date\nIf you do not pay on time\nexpiry the service\nservice is stopped\n\nThank you\nThe team\n"
	if got := dropBreakTags(src); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	code := "To break a line in HTML, write <br> or <br/>.\nIn XHTML <br /> must close.\nThat is all.\n"
	if got := dropBreakTags(code); got != code {
		t.Errorf("changed text about HTML:\n%q", got)
	}
	raw := "From: a@b\r\nTo: c@d\r\nSubject: bill\r\nContent-Type: text/plain\r\n\r\nLine one\r\n <br />Line two\r\n <br />Line three\r\n <br />Line four\r\n"
	p, _ := Parse([]byte(raw), Options{})
	if strings.Contains(p.Text, "<br") || !strings.Contains(p.Text, "Line one\nLine two\nLine three") {
		t.Errorf("parsed text %q", p.Text)
	}
}
