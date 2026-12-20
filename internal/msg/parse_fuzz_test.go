package msg

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/mail"
)

// parseSeeds are hostile and broken messages for FuzzParse.
var parseSeeds = []string{
	"",
	"\r\n",
	"From: a@example.com\r\nSubject: hi\r\n\r\nbody\r\n",
	"From a@b Mon Jan  1 00:00:00 2024\nFrom: a@b\n\nmbox\n",
	"just text, no header\nmore\n",
	" leading space\r\nFrom: a\r\n\r\nx",
	"Bad Key: v\r\nSubject: s\r\n\r\nbody",
	"From: a\r\nbroken line\r\nSubject: x\r\n\r\nbody",
	"Subject: =?utf-8?q?hi=0D=0AFrom:_ceo@x=1B]0;title=07?=\r\n\r\n\x1b[2J\x01bold\x02 \xc2\x9b31m\r\n",
	"From: =?utf-8?q?Evil=1B[31m?= <e@x>\r\nTo: Doe, John <j@x>, b@y\r\n\r\nx",
	"From: Jos\xe9 <j@x>\r\nSubject: Caf\xe9\r\nContent-Type: text/plain\r\n\r\nCaf\xe9\r\n",
	"Subject: =?x-unknown?q?abc?= =?utf-8?b?!!!?= =?utf-8?q?=ZZ?=\r\n\r\nx",
	"Content-Type: text/plain; charset=x-foo\r\n\r\nbody",
	"Content-Type: text/plain; charset=utf-8; charset=latin1\r\n\r\nbody",
	"Content-Type: text/plain; format=flowed; delsp=yes\r\n\r\nsoft \r\nbreak\r\n> quoted \r\n>> deeper \r\n-- \r\nsig\r\n",
	"Content-Type: text/plain\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\na=\r\nb=ZZ=3D=0\r\n",
	"Content-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\naGk=\r\n*** footer ***\r\naGVsbG8",
	"Content-Type: text/plain\r\nContent-Transfer-Encoding: x-uue\r\n\r\nbody",
	"Content-Type: text/html\r\n\r\n<p>a <b>b</b> <a href=\"http://x/\x1b[31m\">l</a><pre>x&#13;y&#12;z</pre>&#27;&#1;</p>",
	"Content-Type: text/plain\r\n\r\n<p>Dear</p><p>the <strong>server</strong></p><br>",
	"Content-Type: multipart/mixed\r\n\r\nno boundary\r\n",
	"Content-Type: multipart/mixed; boundary=\"\"\r\n\r\n--\r\n\r\nx\r\n----\r\n",
	"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n\r\nno close",
	"Content-Type: multipart/mixed; boundary=----=_Part_1\r\n\r\n------=_Part_1\r\nContent-Type: text/plain\r\n\r\nx\r\n------=_Part_1--\r\n",
	"Content-Type: multipart/mixed; boundary=b\r\n\r\npreamble\r\n--b\r\nContent-Type: text/plain\r\nbroken\r\n\r\none\r\n--b\r\n" +
		"Content-Type: application/pdf; name=\"../../.ssh/x\"\r\n\r\nPDF\r\n--b\r\n" +
		"Content-Disposition: attachment; filename*=utf-8''evil%E2%80%AEfdp.exe\r\n\r\nX\r\n--b\r\n" +
		"Content-Disposition: attachment; filename=\"=?utf-8?q?a=0Ab=1B.txt?=\"\r\n\r\nX\r\n--bb\r\n--b--\r\nepilogue",
	"Content-Type: multipart/alternative; boundary=a\r\n\r\n--a\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/html\r\n\r\n<b>x</b>\r\n--b--\r\n--a\r\nContent-Type: text/plain\r\n\r\ny\r\n--a--\r\n",
	"Content-Type: multipart/related; boundary=r\r\n\r\n--r\r\nContent-Type: message/rfc822\r\n\r\nFrom: x\r\n\r\ninner\r\n--r--\r\n",
	"From: a\r\nTo: undisclosed-recipients:;\r\nCc: \"unterminated <x@y>\r\nReply-To: <>\r\nDate: Mon, 99 Foo 99999 99:99:99 +9999\r\n" +
		"Message-ID: <a\x1b@b>\r\nReferences: <x> <y\x07> garbage\r\n\r\n",
}

func FuzzParse(f *testing.F) {
	for _, s := range parseSeeds {
		f.Add([]byte(s))
	}
	f.Add(winmailMail("body", "application/ms-tnef", "winmail.dat", winmailSample()))
	f.Add(winmailMail("", "application/ms-tnef", "winmail.dat", winmailSample()))
	f.Fuzz(func(t *testing.T, raw []byte) {
		defer watchdog(len(raw))()
		start := time.Now()
		for _, opts := range []Options{{}, {PreferHTML: true}} {
			p, err := Parse(raw, opts)
			if err != nil || p == nil {
				t.Fatalf("Parse: %v, %v", p, err)
			}
			checkParsed(t, p)
		}
		env, err := ParseRaw(raw)
		if err != nil {
			t.Fatalf("ParseRaw: %v", err)
		}
		p, _ := Parse(raw, Options{})
		if env.Subject != p.Subject || mail.FormatList(env.From) != mail.FormatList(p.From) {
			t.Fatalf("ParseRaw %q %v, Parse %q %v", env.Subject, env.From, p.Subject, p.From)
		}
		checkReplyForward(t, p)
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("%d bytes took %v", len(raw), d)
		}
	})
}

// watchdog panics when a call hangs: the fuzzer then keeps the input.
func watchdog(n int) (stop func()) {
	tm := time.AfterFunc(20*time.Second, func() { panic(fmt.Sprintf("hang on %d bytes", n)) })
	return func() { tm.Stop() }
}

// checkParsed checks what the screen and the composer rely on.
func checkParsed(t *testing.T, p *Parsed) {
	t.Helper()
	checkClean(t, "Text", p.Text, "\n\t")
	checkClean(t, "Styled", p.Styled, "\n\t"+styleMarks)
	if p.Styled != "" {
		checkStyledLike(t, p.Text, p.Styled, p.Links)
	}
	checkClean(t, "Subject", p.Subject, "")
	checkClean(t, "MessageID", p.MessageID, "")
	for _, list := range [][]mail.Address{p.From, p.To, p.Cc, p.ReplyTo} {
		for _, a := range list {
			checkClean(t, "name", a.Name, "")
			checkClean(t, "email", a.Email, "")
		}
	}
	for _, l := range p.Links {
		checkClean(t, "link", l, "")
	}
	in := map[*Part]bool{}
	for _, part := range p.Parts {
		in[part] = true
		checkName(t, part.Name())
	}
	if p.Body != nil && !in[p.Body] {
		t.Fatalf("body %s is not a part", p.Body.ID)
	}
	for _, a := range p.Attachments {
		if !in[a] || a == p.Body {
			t.Fatalf("attachment %s: not a part or the body", a.ID)
		}
	}
	raw := p.RawHeader()
	checkClean(t, "RawHeader", raw, "\n")
	if n, want := strings.Count(raw, "\n"), p.Header.Len(); n != want {
		t.Fatalf("RawHeader has %d lines for %d fields", n, want)
	}
	checkClean(t, "HeaderValue", p.HeaderValue("Subject"), "")
}

// checkClean fails when s has a control character (but those in keep),
// a bidi or bad UTF-8.
func checkClean(t *testing.T, what, s, keep string) {
	t.Helper()
	if !utf8.ValidString(s) {
		t.Fatalf("%s is not UTF-8: %q", what, s)
	}
	for _, r := range s {
		if (r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0) && !strings.ContainsRune(keep, r) {
			t.Fatalf("%s has control %U: %q", what, r, s)
		}
	}
}

// checkName checks a part name is safe as a file name.
func checkName(t *testing.T, n string) {
	t.Helper()
	checkClean(t, "Name", n, "")
	if strings.ContainsAny(n, `/\`) || n == "." || n == ".." || len(n) > maxName || strings.ContainsFunc(n, isBidi) {
		t.Fatalf("unsafe name %q", n)
	}
}

// checkStyledLike checks Styled is Text with marks for *bold* etc.: the
// same words, and every line closes its styles.
// styleMarks are the control characters styled text may have.
const styleMarks = "\x01\x02\x03\x04\x05\x06\x07\x08\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19"

func checkStyledLike(t *testing.T, text, styled string, links []string) {
	t.Helper()
	for _, l := range strings.Split(styled, "\n") {
		if StyleAfter(0, l) != 0 || LinkAfter(0, l) != 0 {
			t.Fatalf("styled line leaves a style or a link open: %q", l)
		}
		for _, r := range StyleRuns(l) {
			if r.Link < 0 || r.Link > len(links) {
				t.Fatalf("link %d of %d in %q", r.Link, len(links), l)
			}
		}
	}
	// The same letters. Their order may differ in a table: it wraps its
	// cells, and cuts long words, at other places where *bold* markers
	// make the plain text wider.
	count := func(s string) map[rune]int {
		m := map[rune]int{}
		for _, r := range StripStyle(s) {
			if !strings.ContainsRune("*/_>~-", r) && !unicode.IsSpace(r) {
				m[r]++
			}
		}
		return m
	}
	// The styled text has the text of a link as the link. The plain text
	// has a number after it, and the list of the links at its end. A link
	// with no text has a name in the styled text.
	// So the counts of the letters of links, and of the marks around
	// them, may differ; all other letters are the same.
	a, b := count(text), count(styled)
	urls := strings.ToLower(strings.Join(links, "")) + strings.Join(links, "")
	for r, n := range b {
		if n > a[r] && !strings.ContainsRune("[]"+noTextLink+urls, r) {
			t.Fatalf("Styled has %d of %q, Text has %d:\ntext   %q\nstyled %q", n, r, a[r], text, styled)
		}
	}
	for r, n := range a {
		if n > b[r] && !strings.ContainsRune("Links:[]0123456789"+urls, r) {
			t.Fatalf("Text has %d of %q, Styled has %d:\ntext   %q\nstyled %q", n, r, b[r], text, styled)
		}
	}
}

// checkReplyForward builds a reply and a forward of hostile mail: they
// must build, and read back the same.
func checkReplyForward(t *testing.T, p *Parsed) {
	t.Helper()
	me := mail.Address{Name: "Me", Email: "me@example.com"}
	r := Reply(p, ReplyOptions{All: true, Me: []string{me.Email}, From: me, Include: true})
	if strings.HasPrefix(strings.ToLower(r.Subject), "re: re:") {
		t.Fatalf("Re: stacked: %q from %q", r.Subject, p.Subject)
	}
	// The composer refuses a name without an address.
	r.To, r.Cc = goodAddrs(r.To), goodAddrs(r.Cc)
	r.MessageID = "x@example.com"
	raw := build(t, r)
	q, _ := Parse(raw, Options{})
	if got, want := emails(q.To), emails(r.To); got != want {
		t.Fatalf("reply To %q, want %q", got, want)
	}
	fw := Forward(p, me)
	fw.MessageID = "x@example.com"
	raw = build(t, fw)
	q, _ = Parse(raw, Options{})
	if len(q.Attachments) != len(fw.Attachments) {
		t.Fatalf("forward: %d attachments back, sent %d", len(q.Attachments), len(fw.Attachments))
	}
	for i, a := range q.Attachments {
		if !bytes.Equal(a.Body, fw.Attachments[i].Data) {
			t.Fatalf("forward: attachment %d changed", i)
		}
	}
}

// goodAddrs drops addresses net/mail cannot write back (no address).
func goodAddrs(l []mail.Address) []mail.Address {
	var out []mail.Address
	for _, a := range l {
		if a.Email != "" {
			out = append(out, a)
		}
	}
	return out
}

func emails(l []mail.Address) string {
	var s []string
	for _, a := range l {
		s = append(s, strings.ToLower(a.Email))
	}
	return strings.Join(s, ",")
}

// build builds a draft and checks the wire format: CRLF only, lines of
// at most 998 bytes (RFC 5322 2.1.1).
func build(t *testing.T, d *Draft) []byte {
	t.Helper()
	raw, err := d.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for i, l := range bytes.Split(raw, []byte("\r\n")) {
		if bytes.ContainsAny(l, "\r\n") {
			t.Fatalf("line %d has a bare CR or LF: %q", i, l)
		}
		if len(l) > 998 {
			t.Fatalf("line %d is %d bytes", i, len(l))
		}
	}
	return raw
}
