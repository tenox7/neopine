package pgp

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"mime/quotedprintable"
	"strings"
)

// PGP/MIME (RFC 3156). A signature covers the bytes of the signed part as
// they are, so these functions read the raw message, not the parsed one.

// Kind is the PGP form of a message.
type Kind int

const (
	None            Kind = iota
	Signed               // multipart/signed
	Encrypted            // multipart/encrypted
	InlineSigned         // a text with -----BEGIN PGP SIGNED MESSAGE-----
	InlineEncrypted      // a text with -----BEGIN PGP MESSAGE-----
)

// Found is the PGP part of a message.
type Found struct {
	Kind   Kind
	Signed []byte // Signed: the signed part, with CRLF line ends
	Sig    []byte // Signed: the signature
	Data   []byte // Encrypted: the armored data
}

// maxDepth: how deep in multipart/mixed the PGP part may be.
const maxDepth = 4

// Find finds a multipart/signed or multipart/encrypted at the top of a
// message, or inside its multipart/mixed (a list adds a footer so).
func Find(raw []byte) Found {
	return find(raw, 0)
}

func find(raw []byte, depth int) Found {
	header, body := splitEntity(raw)
	t, params := contentType(header)
	switch t {
	case "multipart/signed":
		if !strings.EqualFold(params["protocol"], "application/pgp-signature") {
			return Found{}
		}
		ps := parts(body, params["boundary"])
		if len(ps) < 2 {
			return Found{}
		}
		sh, sb := splitEntity(ps[1])
		if st, _ := contentType(sh); st != "application/pgp-signature" {
			return Found{}
		}
		return Found{Kind: Signed, Signed: Canonical(ps[0]), Sig: decodeBody(sh, sb)}
	case "multipart/encrypted":
		if !strings.EqualFold(params["protocol"], "application/pgp-encrypted") {
			return Found{}
		}
		ps := parts(body, params["boundary"])
		if len(ps) < 2 {
			return Found{}
		}
		dh, db := splitEntity(ps[1])
		return Found{Kind: Encrypted, Data: decodeBody(dh, db)}
	case "multipart/mixed":
		if depth >= maxDepth {
			return Found{}
		}
		for _, p := range parts(body, params["boundary"]) {
			if f := find(p, depth+1); f.Kind != None {
				return f
			}
			break // only the first part: the rest is what a list added
		}
	}
	return Found{}
}

// InlineKind tells whether a text is inline PGP.
func InlineKind(text []byte) Kind {
	for _, l := range bytes.Split(text, []byte("\n")) {
		switch string(bytes.TrimRight(l, "\r \t")) {
		case "-----BEGIN PGP SIGNED MESSAGE-----":
			return InlineSigned
		case "-----BEGIN PGP MESSAGE-----":
			return InlineEncrypted
		}
	}
	return None
}

// splitEntity splits a MIME entity at the first empty line.
func splitEntity(raw []byte) (header, body []byte) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\n' {
			continue
		}
		switch {
		case i+1 < len(raw) && raw[i+1] == '\n':
			return raw[:i+1], raw[i+2:]
		case i+2 < len(raw) && raw[i+1] == '\r' && raw[i+2] == '\n':
			return raw[:i+1], raw[i+3:]
		}
	}
	if len(raw) > 0 && (raw[0] == '\n' || bytes.HasPrefix(raw, []byte("\r\n"))) {
		return nil, bytes.TrimPrefix(bytes.TrimPrefix(raw, []byte("\r")), []byte("\n"))
	}
	return raw, nil
}

// headerValue returns a header field, unfolded; "" when there is none.
func headerValue(header []byte, name string) string {
	var cur []string
	found := false
	for _, l := range strings.Split(string(header), "\n") {
		l = strings.TrimRight(l, "\r")
		if l != "" && (l[0] == ' ' || l[0] == '\t') {
			if found {
				cur = append(cur, strings.TrimSpace(l))
			}
			continue
		}
		if found {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok && strings.EqualFold(strings.TrimSpace(k), name) {
			found, cur = true, []string{strings.TrimSpace(v)}
		}
	}
	return strings.Join(cur, " ")
}

func contentType(header []byte) (string, map[string]string) {
	v := headerValue(header, "Content-Type")
	if v == "" {
		return "text/plain", map[string]string{}
	}
	t, params, err := mime.ParseMediaType(v)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(v, ";")[0])), map[string]string{}
	}
	return t, params
}

// parts splits the body of a multipart at its boundary. The line end
// before a boundary line is part of the boundary (RFC 2046 5.1.1).
func parts(body []byte, boundary string) [][]byte {
	if boundary == "" || len(boundary) > 200 {
		return nil
	}
	delim := []byte("--" + boundary)
	var out [][]byte
	start := -1 // where the current part starts
	pos := 0
	for pos <= len(body) {
		end := bytes.IndexByte(body[pos:], '\n')
		lineEnd := len(body)
		if end >= 0 {
			lineEnd = pos + end + 1
		}
		line := bytes.TrimRight(body[pos:lineEnd], "\r\n")
		if bytes.HasPrefix(line, delim) {
			rest := bytes.TrimRight(line[len(delim):], " \t")
			if len(rest) == 0 || bytes.Equal(rest, []byte("--")) {
				if start >= 0 {
					p := body[start:pos]
					p = bytes.TrimSuffix(p, []byte("\n"))
					p = bytes.TrimSuffix(p, []byte("\r"))
					out = append(out, p)
					if len(out) > 1000 {
						return out
					}
				}
				if len(rest) == 2 {
					return out
				}
				start = lineEnd
			}
		}
		if end < 0 {
			break
		}
		pos = lineEnd
	}
	return out
}

// decodeBody undoes a base64 or quoted-printable transfer encoding.
func decodeBody(header, body []byte) []byte {
	switch strings.ToLower(headerValue(header, "Content-Transfer-Encoding")) {
	case "base64":
		return decodeBase64(body)
	case "quoted-printable":
		return decodeQP(body)
	}
	return body
}

// Canonical gives text CRLF line ends (RFC 3156 5: the signed data).
func Canonical(b []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(b) + len(b)/40)
	for i, c := range b {
		if c == '\n' && (i == 0 || b[i-1] != '\r') {
			out.WriteByte('\r')
		}
		out.WriteByte(c)
	}
	return out.Bytes()
}

func boundary() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "neopine-" + hex.EncodeToString(b)
}

// SignedBody makes a multipart/signed of a part and its signature. It
// returns the Content-Type of the message and its body.
func SignedBody(part, sig []byte, micalg string) (string, []byte) {
	bd := boundary()
	var b bytes.Buffer
	b.WriteString("This is an OpenPGP/MIME signed message (RFC 4880 and 3156)\r\n")
	b.WriteString("--" + bd + "\r\n")
	b.Write(part)
	b.WriteString("\r\n--" + bd + "\r\n")
	b.WriteString("Content-Type: application/pgp-signature; name=\"signature.asc\"\r\n")
	b.WriteString("Content-Description: OpenPGP digital signature\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"signature.asc\"\r\n\r\n")
	b.Write(Canonical(sig))
	b.WriteString("\r\n--" + bd + "--\r\n")
	ct := mime.FormatMediaType("multipart/signed", map[string]string{"micalg": micalg, "protocol": "application/pgp-signature", "boundary": bd})
	return ct, b.Bytes()
}

// EncryptedBody makes a multipart/encrypted of armored data.
func EncryptedBody(armored []byte) (string, []byte) {
	bd := boundary()
	var b bytes.Buffer
	b.WriteString("This is an OpenPGP/MIME encrypted message (RFC 4880 and 3156)\r\n")
	b.WriteString("--" + bd + "\r\n")
	b.WriteString("Content-Type: application/pgp-encrypted\r\nContent-Description: PGP/MIME version identification\r\n\r\nVersion: 1\r\n\r\n")
	b.WriteString("--" + bd + "\r\n")
	b.WriteString("Content-Type: application/octet-stream; name=\"encrypted.asc\"\r\n")
	b.WriteString("Content-Description: OpenPGP encrypted message\r\n")
	b.WriteString("Content-Disposition: inline; filename=\"encrypted.asc\"\r\n\r\n")
	b.Write(Canonical(armored))
	b.WriteString("\r\n--" + bd + "--\r\n")
	ct := mime.FormatMediaType("multipart/encrypted", map[string]string{"protocol": "application/pgp-encrypted", "boundary": bd})
	return ct, b.Bytes()
}

// Decrypted makes a message of the header of the encrypted message and
// what decryption gave: a MIME part, or plain text.
func Decrypted(outer, plain []byte) []byte {
	header, _ := splitEntity(outer)
	var b bytes.Buffer
	skip := false
	for _, l := range bytes.SplitAfter(header, []byte("\n")) {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			if !skip {
				b.Write(l)
			}
			continue
		}
		name, _, _ := bytes.Cut(l, []byte(":"))
		n := strings.ToLower(strings.TrimSpace(string(name)))
		skip = strings.HasPrefix(n, "content-") || n == "mime-version"
		if !skip && len(bytes.TrimSpace(l)) > 0 {
			b.Write(l)
		}
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	if isEntity(plain) {
		b.Write(plain)
		return b.Bytes()
	}
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n")
	b.Write(plain)
	return b.Bytes()
}

// isEntity tells whether decrypted data is a MIME part: it starts with
// header lines and one of them is Content-Type.
func isEntity(b []byte) bool {
	header, _ := splitEntity(b)
	if len(header) == 0 || len(header) == len(b) {
		return false
	}
	for _, l := range strings.Split(string(header), "\n") {
		l = strings.TrimRight(l, "\r")
		if l == "" || l[0] == ' ' || l[0] == '\t' {
			continue
		}
		k, _, ok := strings.Cut(l, ":")
		if !ok || strings.ContainsAny(k, " \t") {
			return false
		}
	}
	return headerValue(header, "Content-Type") != ""
}

func decodeBase64(b []byte) []byte {
	clean := bytes.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, b)
	out := make([]byte, base64.StdEncoding.DecodedLen(len(clean)))
	n, err := base64.StdEncoding.Decode(out, clean)
	if err != nil {
		return b
	}
	return out[:n]
}

func decodeQP(b []byte) []byte {
	out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(b)))
	if err != nil {
		return b
	}
	return out
}

// SplitMessage splits a message into its mail header (no Content-*
// fields, no MIME-Version) and its body part (the Content-* fields and
// the body): the part that is signed or encrypted.
func SplitMessage(raw []byte) (head, part []byte) {
	header, body := splitEntity(raw)
	var h, p bytes.Buffer
	to := &h
	for _, l := range bytes.SplitAfter(header, []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			name, _, _ := bytes.Cut(l, []byte(":"))
			n := strings.ToLower(strings.TrimSpace(string(name)))
			switch {
			case n == "mime-version":
				to = nil
			case strings.HasPrefix(n, "content-"):
				to = &p
			default:
				to = &h
			}
		}
		if to != nil {
			to.Write(l)
		}
	}
	if p.Len() == 0 {
		p.WriteString("Content-Type: text/plain; charset=us-ascii\r\n")
	}
	p.WriteString("\r\n")
	p.Write(body)
	return h.Bytes(), p.Bytes()
}

// JoinMessage puts a mail header and a new body together.
func JoinMessage(head []byte, contentType string, body []byte) []byte {
	var b bytes.Buffer
	b.Write(head)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: " + contentType + "\r\n\r\n")
	b.Write(body)
	return b.Bytes()
}
