package msg

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestHasText(t *testing.T) {
	html := base64.StdEncoding.EncodeToString([]byte("<p>Hello from <b>John</b>&nbsp;Smith</p>"))
	msgs := map[string]string{
		"base64 HTML":          "Subject: x\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + html + "\r\n",
		"quoted-printable cut": "Subject: x\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nCall J=\r\nohn Smith today\r\n",
		"line end":             "Subject: x\r\n\r\nRegards,\r\nJohn\r\nSmith\r\n",
		"encoded Cc":           "Subject: x\r\nCc: =?iso-8859-1?q?John_Smith?= <js@example.com>\r\n\r\nbody\r\n",
		"other header":         "Subject: x\r\nX-Sender: =?utf-8?b?Sm9obiBTbWl0aA==?=\r\n\r\nbody\r\n",
		"folded header":        "Subject: a note for John\r\n Smith\r\n\r\nbody\r\n",
		"part name":            "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nsee file\r\n--b\r\nContent-Type: application/pdf; name=\"=?utf-8?q?John_Smith.pdf?=\"\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERg==\r\n--b--\r\n",
		"alternative":          "Content-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b\r\nContent-Type: text/html\r\nContent-Transfer-Encoding: base64\r\n\r\n" + html + "\r\n--b--\r\n",
	}
	for name, raw := range msgs {
		for _, q := range []string{"john smith", "JOHN  SMITH", " John Smith "} {
			if !HasText([]byte(raw), q) {
				t.Errorf("%s: %q not found in %q", name, q, SearchText([]byte(raw)))
			}
		}
		if HasText([]byte(raw), "jane smith") {
			t.Errorf("%s: jane smith found", name)
		}
		if !HasText([]byte(raw), "") {
			t.Errorf("%s: empty phrase not found", name)
		}
	}
}

func TestSearchTextNoImage(t *testing.T) {
	// The bytes of a picture are not text: base64 that decodes to a
	// phrase in an image part is not found.
	b := base64.StdEncoding.EncodeToString([]byte("John Smith"))
	raw := "Content-Type: image/png\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b + "\r\n"
	if HasText([]byte(raw), "john smith") {
		t.Errorf("found in an image: %q", SearchText([]byte(raw)))
	}
}

func FuzzSearchText(f *testing.F) {
	f.Add([]byte("Subject: =?utf-8?b?w6k=?=\r\n\r\nx\r\n"), "x")
	f.Add([]byte("Content-Type: multipart/mixed; boundary=b\n\n--b\nContent-Type: text/html\n\n<b>a</b>\n--b--\n"), "a")
	f.Fuzz(func(t *testing.T, raw []byte, q string) {
		s := SearchText(raw)
		if strings.Contains(s, "  ") {
			t.Fatalf("two spaces in %q", s)
		}
		HasText(raw, q)
	})
}

func TestHTMLNbspAfterTag(t *testing.T) {
	for _, h := range []string{"<p><b>John</b>&nbsp;Smith</p>", "<p>John<i>&nbsp;Smith</i></p>", "<p><b>John&nbsp;</b>Smith</p>"} {
		txt, _ := HTMLToText(h)
		sty, _ := HTMLToStyled(h)
		if got := StripStyle(sty); got != "John Smith" {
			t.Errorf("%s: styled %q", h, got)
		}
		if strings.Contains(strings.ReplaceAll(txt, "*", ""), "JohnSmith") {
			t.Errorf("%s: text %q", h, txt)
		}
	}
}

func TestSearchTextHTML(t *testing.T) {
	h := "<html><head><title>T</title><style>p{color:red}</style></head><body>" +
		"<div>Dear</div><div>John<span> Smith</span></div><script>var x='jane doe'</script>" +
		"<img alt='Logo of ACME'><p>Caf&eacute; &amp; more</p></body></html>"
	var b strings.Builder
	htmlWords(&b, []byte(h))
	got := oneSpace(b.String())
	for _, w := range []string{"Dear John Smith", "Logo of ACME", "Café & more"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q not in %q", w, got)
		}
	}
	for _, w := range []string{"jane", "color", "DearJohn"} {
		if strings.Contains(got, w) {
			t.Errorf("%q in %q", w, got)
		}
	}
}
