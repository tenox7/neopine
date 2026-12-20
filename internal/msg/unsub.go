package msg

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// Unsubscribe is what a message says about how to leave its mailing
// list: the List-Unsubscribe header (RFC 2369) and List-Unsubscribe-Post
// (RFC 8058, "one-click"). The sender writes these headers. Mail
// programs show "this message is from a mailing list" from them.
//
// The mail chooses every value here: an address a mail goes to, a web
// address a request goes to. Nothing is sent before the user says yes.
type Unsubscribe struct {
	// Mail: the first mailto: address of the header; nil = none.
	Mail *UnsubMail
	// Web: the first https address of the header (http when it has no
	// https); "" = none.
	Web string
	// OneClick: the mail offers the one-click request for Web: a POST
	// with the body "List-Unsubscribe=One-Click". Web is https then.
	OneClick bool
	// Signed: the mail server of the user wrote that the DKIM signature
	// of the message is valid (Authentication-Results). RFC 8058: no
	// one-click without it.
	Signed bool
}

// UnsubMail is the mail a mailto: address of List-Unsubscribe asks for.
type UnsubMail struct {
	To      []string // addresses, at most maxUnsubTo
	Subject string   // "" = the link gave none
	Body    string
}

// Limits for the List-Unsubscribe header of a hostile mail.
const (
	maxUnsubHeader  = 16 << 10 // bytes of the header that are read
	maxUnsubURIs    = 16       // links in the header that are looked at
	maxUnsubURL     = 4096     // a longer web address is not used
	maxUnsubHost    = 260      // its host and port: the question shows them
	maxUnsubTo      = 2        // addresses of one mailto:
	maxUnsubAddr    = 254
	maxUnsubSubject = 200  // characters
	maxUnsubBody    = 2000 // characters
)

// oneClickValue is the only value List-Unsubscribe-Post can have.
const oneClickValue = "list-unsubscribe=one-click"

// Unsubscribe reads the mailing list headers of the message. nil: the
// message names no way to unsubscribe that NeoPine knows.
func (p *Parsed) Unsubscribe() *Unsubscribe {
	if p == nil {
		return nil
	}
	u := &Unsubscribe{}
	web := ""
	for _, link := range listLinks(p.Header.Get("List-Unsubscribe")) {
		scheme, _, _ := strings.Cut(link, ":")
		switch strings.ToLower(scheme) {
		case "mailto":
			if u.Mail == nil {
				u.Mail = unsubMailto(link)
			}
		case "https":
			if u.Web == "" && webLink(link) {
				u.Web = link
			}
		case "http":
			if web == "" && webLink(link) {
				web = link
			}
		}
		// Any other scheme (file:, ftp:, ...) is not used.
	}
	if u.Web == "" {
		u.Web = web
	}
	if u.Mail == nil && u.Web == "" {
		return nil
	}
	post := strings.ToLower(strings.TrimSpace(p.Header.Get("List-Unsubscribe-Post")))
	u.OneClick = post == oneClickValue && hasPrefixFold(u.Web, "https://")
	u.Signed = dkimPass(p.Header.Get("Authentication-Results"))
	return u
}

// listLinks gives the links of a List-* header: "<link>, <link>". Text
// in round brackets is a comment. White space inside a link is taken
// out (a long header is folded there).
func listLinks(v string) []string {
	if len(v) > maxUnsubHeader {
		v = v[:maxUnsubHeader]
	}
	var out []string
	depth := 0 // round brackets
	for i := 0; i < len(v) && len(out) < maxUnsubURIs; i++ {
		switch c := v[i]; {
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == '<' && depth == 0:
			j := strings.IndexByte(v[i:], '>')
			if j < 0 {
				return out
			}
			link := strings.Map(func(r rune) rune {
				if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
					return -1
				}
				return r
			}, v[i+1:i+j])
			if link != "" {
				out = append(out, link)
			}
			i += j
		}
	}
	if len(out) == 0 {
		// Some senders write one link with no angle brackets.
		if v = strings.TrimSpace(v); v != "" && !strings.ContainsAny(v, " \t\r\n<>(),") {
			out = append(out, v)
		}
	}
	return out
}

// webLink tells if a link of a mail is a web address NeoPine can show
// and use: a host, no user name, only printable ASCII.
func webLink(link string) bool {
	if len(link) > maxUnsubURL || !plainText(link) {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Hostname() != "" && len(u.Host) <= maxUnsubHost && u.User == nil
}

// plainText tells if s is printable ASCII with no space. An address in
// a header is so. Other letters could look like another host on the
// screen, or turn the text around (bidi).
func plainText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return s != ""
}

// unsubMailto reads a mailto: link (RFC 6068): the addresses, and the
// subject and the body it asks for. Its other fields (cc, bcc, any
// header) are not used: the mail goes only where the user was told.
// nil: the link has no address that can be used.
func unsubMailto(link string) *UnsubMail {
	rest := link[len("mailto:"):]
	to, query, _ := strings.Cut(rest, "?")
	m := &UnsubMail{}
	for _, ad := range strings.Split(to, ",") {
		ad, err := url.PathUnescape(ad)
		if err != nil {
			return nil
		}
		if ad = strings.TrimSpace(ad); ad == "" {
			continue
		}
		if !unsubAddr(ad) || len(m.To) == maxUnsubTo {
			return nil
		}
		m.To = append(m.To, ad)
	}
	if len(m.To) == 0 {
		return nil
	}
	for _, kv := range strings.Split(query, "&") {
		k, v, _ := strings.Cut(kv, "=")
		// "+" is a plus sign in a mailto: link, not a space.
		v, err := url.PathUnescape(v)
		if err != nil {
			continue
		}
		switch strings.ToLower(k) {
		case "subject":
			m.Subject = cutRunes(strings.TrimSpace(cleanLine(strings.NewReplacer("\r", " ", "\n", " ").Replace(v))), maxUnsubSubject)
		case "body":
			v = strings.ReplaceAll(strings.ReplaceAll(v, "\r\n", "\n"), "\r", "\n")
			m.Body = cutRunes(strings.TrimSpace(clean(v, true)), maxUnsubBody)
		}
	}
	return m
}

// unsubAddr tells if s is a plain mail address: name@host in printable
// ASCII, no display name, nothing that could start another header.
func unsubAddr(s string) bool {
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 || len(s) > maxUnsubAddr || !plainText(s) {
		return false
	}
	return !strings.ContainsAny(s, "<>()[],;:\\\"")
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// dkimPass tells if an Authentication-Results header (RFC 8601) says
// that a DKIM signature of the message is valid. The header is the first
// one of the message: the last mail server on the way, the one of the
// user, puts its own at the top.
func dkimPass(v string) bool {
	if len(v) > maxUnsubHeader {
		v = v[:maxUnsubHeader]
	}
	for _, part := range strings.Split(strings.ToLower(v), ";") {
		part = strings.TrimSpace(part)
		rest, ok := strings.CutPrefix(part, "dkim")
		if !ok {
			continue
		}
		rest, ok = strings.CutPrefix(strings.TrimSpace(rest), "=")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if rest == "pass" || strings.HasPrefix(rest, "pass ") || strings.HasPrefix(rest, "pass\t") || strings.HasPrefix(rest, "pass(") {
			return true
		}
	}
	return false
}
