package msg

import (
	"bytes"
	"strings"
	"testing"

	gomail "github.com/emersion/go-message/mail"

	"github.com/tenox7/neopine/internal/mail"
)

// fuzzEmail makes a valid address from any string: the fuzzer finds bugs
// in names, subjects and bodies, not in address syntax.
func fuzzEmail(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("+-_", r) {
			b.WriteRune(r)
		}
	}
	return "u" + b.String() + "@example.com"
}

func FuzzCompose(f *testing.F) {
	f.Add("Ada Lovelace", "ada", "Hello", "Hi there.\n", "a.txt", []byte("data"))
	f.Add("Doe, John \"JD\" <x@y> \\ @", "j", "=?utf-8?q?not_encoded?=", "From me\n.\n..\nend  \n", "../x/y.pdf", []byte{0, 1, 2, 0xff})
	f.Add("Zażółć 日本 👩‍👩‍👧", "z", "Re: Re: Fwd: ünïcödé "+strings.Repeat("long ", 40), strings.Repeat("x", 2000)+"\r\nCRLF\rlone CR\n", "żółw €.txt", []byte("\r\n\r\n"))
	f.Add("", "", "", "", "", []byte(nil))
	f.Add("\x1b[31mred\x07", "e", "a\r\nX-Evil: 1\x00", "\x01b\x02 \x1b[2J\xff\xfe", "‮txt.exe", []byte("<html><p>x</p></html>"))
	f.Add("a  b", "s", "  two  spaces  ", "trailing \t\n\n", "=?utf-8?q?enc?=", []byte("x"))
	f.Add("Zażółć, \"Jan\" \\ (x)", "z", "x", "y", "", []byte(nil))
	f.Add("Müller \\ x", "m", "x", "y", "", []byte(nil))
	f.Fuzz(func(t *testing.T, name, local, subject, body, attName string, attData []byte) {
		defer watchdog(len(body) + len(subject))()
		d := &Draft{
			From:      mail.Address{Name: name, Email: fuzzEmail(local)},
			To:        []mail.Address{{Name: name, Email: fuzzEmail(local + "to")}, {Email: fuzzEmail("x" + local)}},
			Cc:        []mail.Address{{Name: subject, Email: fuzzEmail("cc")}},
			Subject:   subject,
			Body:      body,
			MessageID: "id@example.com",
		}
		if attName != "" || len(attData) > 0 {
			d.Attachments = []Attachment{{Name: attName, Data: attData}}
		}
		raw := build(t, d)
		p, _ := Parse(raw, Options{})
		if got, want := oneLine(p.Subject), oneLine(cleanLine(subject)); got != want {
			t.Fatalf("Subject %q, want %q", got, want)
		}
		for k, n := range map[string]int{"From": 1, "To": len(d.To), "Cc": len(d.Cc)} {
			// Other mail programs read strictly: no help from looseAddrs.
			h := gomail.Header{Header: p.Header}
			if l, err := h.AddressList(k); err != nil || len(l) != n {
				t.Fatalf("%s %q: %d addresses, %v", k, p.Header.Get(k), len(l), err)
			}
		}
		sameAddrs(t, "From", p.From, []mail.Address{d.From})
		sameAddrs(t, "To", p.To, d.To)
		sameAddrs(t, "Cc", p.Cc, d.Cc)
		want := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
		if !strings.HasSuffix(want, "\n") {
			want += "\n"
		}
		if !looksHTML([]byte(want)) {
			if want = cleanText(want); p.Text != want {
				t.Fatalf("Text %q, want %q", p.Text, want)
			}
		}
		if len(p.Attachments) != len(d.Attachments) {
			t.Fatalf("%d attachments, want %d", len(p.Attachments), len(d.Attachments))
		}
		for i, a := range p.Attachments {
			if !bytes.Equal(a.Body, d.Attachments[i].Data) {
				t.Fatalf("attachment %d data changed", i)
			}
			if n, want := a.Name(), cleanName(d.Attachments[i].Name); n != want && !strings.Contains(want, "=?") {
				t.Fatalf("attachment name %q, want %q", n, want)
			}
		}
		env, _ := ParseRaw(raw)
		if env.Subject != p.Subject || !env.Attachment == (len(d.Attachments) > 0) {
			t.Fatalf("ParseRaw: %q %v", env.Subject, env.Attachment)
		}
		for _, pre := range []string{"Re: ", "Fwd: "} {
			once := Prefix(pre, subject)
			if twice := Prefix(pre, once); strings.TrimSpace(twice) != strings.TrimSpace(once) {
				t.Fatalf("Prefix(%q) stacks: %q then %q", pre, once, twice)
			}
		}
		_ = Quote(body)
		_ = stripSignature(body)
	})
}

// oneLine squeezes white space, as header folding does.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func sameAddrs(t *testing.T, what string, got, want []mail.Address) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %q, want %q", what, got, want)
	}
	for i := range got {
		if got[i].Email != want[i].Email || oneLine(got[i].Name) != oneLine(cleanLine(want[i].Name)) {
			t.Fatalf("%s %d: %q <%s>, want %q <%s>", what, i, got[i].Name, got[i].Email, want[i].Name, want[i].Email)
		}
	}
}
