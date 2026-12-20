package msg

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func unsubOf(t *testing.T, headers string) *Unsubscribe {
	t.Helper()
	raw := "From: List <list@example.org>\r\nTo: you@example.net\r\nSubject: news\r\n" + headers + "\r\nText.\r\n"
	p, _ := Parse([]byte(raw), Options{})
	return p.Unsubscribe()
}

// TestUnsubscribe: the mailing list headers of a message.
func TestUnsubscribe(t *testing.T) {
	const pass = "Authentication-Results: mx.example.net; spf=pass smtp.mailfrom=example.org; dkim=pass header.d=example.org; dmarc=pass\r\n"
	tests := []struct {
		name    string
		headers string
		want    *Unsubscribe
	}{
		{"no header", "", nil},
		{"mailto",
			"List-Unsubscribe: <mailto:leave@example.org?subject=unsubscribe>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"leave@example.org"}, Subject: "unsubscribe"}}},
		{"mailto with a body, no subject",
			"List-Unsubscribe: <mailto:listserv@example.org?body=signoff%20news-l>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"listserv@example.org"}, Body: "signoff news-l"}}},
		{"a plus sign stays a plus sign",
			"List-Unsubscribe: <mailto:leave+abc123@example.org?subject=un+sub>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"leave+abc123@example.org"}, Subject: "un+sub"}}},
		{"both, the mail is not signed",
			"List-Unsubscribe: <mailto:leave@example.org>, <https://example.org/u?id=abc>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"leave@example.org"}}, Web: "https://example.org/u?id=abc", OneClick: true}},
		{"one-click, signed",
			pass + "List-Unsubscribe: <https://example.org/u?id=abc>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Web: "https://example.org/u?id=abc", OneClick: true, Signed: true}},
		{"https with no List-Unsubscribe-Post",
			pass + "List-Unsubscribe: <https://example.org/u?id=abc>\r\n",
			&Unsubscribe{Web: "https://example.org/u?id=abc", Signed: true}},
		{"List-Unsubscribe-Post with another value",
			"List-Unsubscribe: <https://example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=Yes&x=1\r\n",
			&Unsubscribe{Web: "https://example.org/u"}},
		{"one-click needs https",
			"List-Unsubscribe: <http://example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Web: "http://example.org/u"}},
		{"https wins over an http link before it",
			"List-Unsubscribe: <http://example.org/a>, <https://example.org/b>\r\n",
			&Unsubscribe{Web: "https://example.org/b"}},
		{"a folded header, comments, the first of each kind",
			"List-Unsubscribe: (Use this) <mailto:a@example.org>,\r\n  (or <this>) <https://example.org/long/\r\n path?x=1>, <mailto:b@example.org>, <https://other.example/>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"a@example.org"}}, Web: "https://example.org/long/path?x=1"}},
		{"one link with no angle brackets",
			"List-Unsubscribe: https://example.org/u/abc\r\n",
			&Unsubscribe{Web: "https://example.org/u/abc"}},
		{"other schemes are not used",
			"List-Unsubscribe: <file:///etc/passwd>, <ftp://example.org/x>, <javascript:alert(1)>, <tel:+15550100>\r\n", nil},
		{"a web address with a user name is not used",
			"List-Unsubscribe: <https://example.org@evil.example/u>\r\n", nil},
		{"a web address with letters that are not ASCII is not used",
			"List-Unsubscribe: <https://exаmple.org/u>\r\n", nil},
		{"a web address with no host is not used",
			"List-Unsubscribe: <https:///u>\r\n", nil},
		{"mailto: fields other than subject and body are not used",
			"List-Unsubscribe: <mailto:leave@example.org?cc=boss@example.net&bcc=x@example.net&to=y@example.net&subject=bye&In-Reply-To=%3Cx%3E>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"leave@example.org"}, Subject: "bye"}}},
		{"a subject cannot start a new header line",
			"List-Unsubscribe: <mailto:leave@example.org?subject=bye%0D%0ABcc:%20x@example.net>\r\n",
			&Unsubscribe{Mail: &UnsubMail{To: []string{"leave@example.org"}, Subject: "bye  Bcc: x@example.net"}}},
		{"an address with a new line is not used",
			"List-Unsubscribe: <mailto:leave@example.org%0D%0ABcc:x@example.net>\r\n", nil},
		{"an address with a display name is not used",
			"List-Unsubscribe: <mailto:%22x%22%20%3Cleave@example.org%3E>\r\n", nil},
		{"more than two addresses are not used",
			"List-Unsubscribe: <mailto:a@example.org,b@example.org,c@example.org>\r\n", nil},
		{"a bad mailto: does not hide the web address",
			"List-Unsubscribe: <mailto:nobody>, <https://example.org/u>\r\n",
			&Unsubscribe{Web: "https://example.org/u"}},
		{"dkim=fail",
			"Authentication-Results: mx.example.net; dkim=fail header.d=example.org\r\nList-Unsubscribe: <https://example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Web: "https://example.org/u", OneClick: true}},
		{"only the first Authentication-Results counts",
			"Authentication-Results: mx.example.net; dkim=none\r\nAuthentication-Results: other.example; dkim=pass\r\nList-Unsubscribe: <https://example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Web: "https://example.org/u", OneClick: true}},
		{"dkim=pass with a comment, as Exchange writes it",
			"Authentication-Results: spf=pass (sender IP is 192.0.2.1) smtp.mailfrom=example.org; dkim=pass (signature was verified) header.d=example.org;dmarc=pass action=none\r\nList-Unsubscribe: <https://example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			&Unsubscribe{Web: "https://example.org/u", OneClick: true, Signed: true}},
		{"dkim=passed is not pass",
			"Authentication-Results: mx.example.net; dkim=passed; x-dkim=pass\r\nList-Unsubscribe: <https://example.org/u>\r\n",
			&Unsubscribe{Web: "https://example.org/u"}},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			if got := unsubOf(t, c.headers); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %s\nwant %s", showUnsub(got), showUnsub(c.want))
			}
		})
	}
}

func showUnsub(u *Unsubscribe) string {
	if u == nil {
		return "nil"
	}
	m := "no mail"
	if u.Mail != nil {
		m = strings.Join(u.Mail.To, ",") + " subject " + strings.TrimSpace(u.Mail.Subject) + " body " + u.Mail.Body
	}
	return m + " | web " + u.Web + " | one-click " + map[bool]string{true: "yes", false: "no"}[u.OneClick] + " | signed " + map[bool]string{true: "yes", false: "no"}[u.Signed]
}

// TestUnsubscribeLimits: a very long header does not make long values.
func TestUnsubscribeLimits(t *testing.T) {
	long := strings.Repeat("a", 5000)
	if u := unsubOf(t, "List-Unsubscribe: <https://example.org/"+long+">\r\n"); u != nil {
		t.Errorf("a web address of %d bytes was used", len(u.Web))
	}
	u := unsubOf(t, "List-Unsubscribe: <mailto:leave@example.org?subject="+strings.Repeat("s", 900)+"&body="+strings.Repeat("b%0A", 900)+">\r\n")
	if u == nil || u.Mail == nil {
		t.Fatal("no mailto")
	}
	if n := utf8.RuneCountInString(u.Mail.Subject); n != maxUnsubSubject {
		t.Errorf("the subject has %d characters", n)
	}
	if n := utf8.RuneCountInString(u.Mail.Body); n > maxUnsubBody {
		t.Errorf("the body has %d characters", n)
	}
	var many strings.Builder
	for i := 0; i < 500; i++ {
		many.WriteString("<ftp://example.org/x>, ")
	}
	if u := unsubOf(t, "List-Unsubscribe: "+many.String()+"<https://example.org/u>\r\n"); u != nil {
		t.Errorf("a link after %d others was used: %+v", 500, u)
	}
}

// FuzzUnsubscribe: any header gives values that are safe to show and to
// send: plain ASCII addresses, a subject of one line, no control
// characters.
func FuzzUnsubscribe(f *testing.F) {
	f.Add("<mailto:leave@example.org?subject=unsubscribe>, <https://example.org/u?id=abc>", "List-Unsubscribe=One-Click", "mx; dkim=pass")
	f.Add("(c) <mailto:a@b.example,c@d.example?body=x%0Ay&subject=%E2%80%AE>", "", "dkim = pass (ok)")
	f.Add("https://example.org/u", "list-unsubscribe=one-click", "")
	f.Add("<mailto:%0D%0A@x>,<https://a@b/>,<HTTPS://EXAMPLE.ORG/%00>", "x", ";;dkim=;dkim")
	f.Fuzz(func(t *testing.T, list, post, auth string) {
		hdr := func(name, v string) string {
			v = strings.NewReplacer("\r", " ", "\n", " ").Replace(v)
			if strings.TrimSpace(v) == "" {
				return ""
			}
			return name + ": " + v + "\r\n"
		}
		raw := "From: a@example.org\r\n" + hdr("Authentication-Results", auth) + hdr("List-Unsubscribe", list) + hdr("List-Unsubscribe-Post", post) + "\r\nText\r\n"
		p, _ := Parse([]byte(raw), Options{})
		u := p.Unsubscribe()
		if u == nil {
			return
		}
		if u.Mail == nil && u.Web == "" {
			t.Fatal("no way to unsubscribe, and not nil")
		}
		if u.Web != "" {
			if !plainText(u.Web) || len(u.Web) > maxUnsubURL {
				t.Fatalf("web address %q", u.Web)
			}
			if !hasPrefixFold(u.Web, "https://") && !hasPrefixFold(u.Web, "http://") {
				t.Fatalf("web address %q is not http or https", u.Web)
			}
		}
		if u.OneClick && !hasPrefixFold(u.Web, "https://") {
			t.Fatalf("one-click for %q", u.Web)
		}
		if m := u.Mail; m != nil {
			if len(m.To) == 0 || len(m.To) > maxUnsubTo {
				t.Fatalf("%d addresses", len(m.To))
			}
			for _, ad := range m.To {
				if !plainText(ad) || !strings.Contains(ad, "@") || strings.ContainsAny(ad, "<>,;:\"") {
					t.Fatalf("address %q", ad)
				}
			}
			if strings.ContainsFunc(m.Subject, func(r rune) bool { return badRune(r, false) }) || utf8.RuneCountInString(m.Subject) > maxUnsubSubject {
				t.Fatalf("subject %q", m.Subject)
			}
			if strings.ContainsFunc(m.Body, func(r rune) bool { return badRune(r, true) }) || utf8.RuneCountInString(m.Body) > maxUnsubBody {
				t.Fatalf("body %q", m.Body)
			}
			if !utf8.ValidString(m.Subject) || !utf8.ValidString(m.Body) {
				t.Fatal("not UTF-8")
			}
		}
	})
}
