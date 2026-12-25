// Package msg turns raw RFC 5322 messages into something to show (text
// body, attachments, links) and builds outgoing messages (new, reply,
// forward).
package msg

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // registers charset decoders
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/tenox7/neopine/internal/mail"
)

// Part is one MIME part of a message.
type Part struct {
	ID          string // "1", "1.2", ... like IMAP section numbers
	Type        string // lower case "text/plain"
	Params      map[string]string
	Disposition string // inline | attachment | ""
	Filename    string
	ContentID   string // Content-ID without < >: "cid:" links of the HTML name it
	Body        []byte // transfer-decoded; text parts are UTF-8
	Children    []*Part
	Err         error  // decoding problem, shown to the user
	Info        string // what NeoPine found out about the content, for the list of attachments
}

// IsText reports whether the part is text/*.
func (p *Part) IsText() bool { return strings.HasPrefix(p.Type, "text/") }

// IsImage reports whether the part is image/*.
func (p *Part) IsImage() bool { return strings.HasPrefix(p.Type, "image/") }

// IsMultipart reports whether the part is a container.
func (p *Part) IsMultipart() bool { return strings.HasPrefix(p.Type, "multipart/") }

// Name is the file name of the part, safe to show and to use as a file
// name (see cleanName); "" when it has none.
func (p *Part) Name() string {
	if p.Filename != "" {
		return cleanName(p.Filename)
	}
	return cleanName(p.Params["name"])
}

// Parsed is a message ready to display.
type Parsed struct {
	Header     message.Header
	Date       time.Time
	From       []mail.Address
	To         []mail.Address
	Cc         []mail.Address
	ReplyTo    []mail.Address
	Subject    string
	MessageID  string
	InReplyTo  string
	References []string

	Root        *Part
	Body        *Part   // the part shown as the body, may be nil
	Text        string  // the body as text (HTML converted)
	Styled      string  // Text from HTML with style marks, for the screen; "" for plain text
	FromHTML    bool    // Text came from an HTML part
	HTML        string  // the raw HTML body, when there is one
	Attachments []*Part // leaves that are not the body
	Links       []string
	Images      []Image // the pictures of the HTML body, in its order
	Parts       []*Part // every leaf in order
}

// Options control how a message is shown.
type Options struct {
	PreferHTML bool // show the HTML alternative when there is one
}

// Limits against hostile mail. Real mail nests less than 10 deep and has
// less than a few hundred parts. Deeper or further parts show as raw text.
const (
	maxDepth = 20
	maxParts = 10000
)

// Parse parses a raw message. A broken message still returns as much as
// could be read, with the error noted in the text. The error is always
// nil: it is there for callers that check it.
func Parse(raw []byte, opts Options) (*Parsed, error) {
	e := readEntity(raw)
	p := &Parsed{Header: e.header}
	p.readHeader()
	r := &reader{}
	p.Root = r.part(e, "", 0)
	r.useSpare(p.Root, opts)
	p.collect(p.Root)
	p.chooseBody(opts)
	if e.mended != nil {
		p.Note(errNote("broken header", e.mended))
	}
	return p, nil
}

// entity is one message or part as read from the raw bytes.
type entity struct {
	header message.Header  // as sent, for display
	ent    *message.Entity // for reading: Content-Type mended, body decoded
	raw    []byte          // the body as sent
	mended error           // why the header was mended, nil when it was not
	err    error           // a body problem (unknown charset or encoding, bad base64)
}

// readEntity reads the header of a message or part. It mends what
// go-message refuses, so the mail can still be read: a broken header
// (splitHeader), a broken Content-Type (fixParams) and bad base64.
func readEntity(raw []byte) entity {
	var e entity
	hdr, body, mended, herr := splitHeader(raw)
	th, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(hdr)))
	if err != nil {
		// Cannot happen: splitHeader keeps only good lines.
		th, body = textproto.Header{}, raw
	}
	if mended {
		e.mended = herr
	}
	e.header = message.Header{Header: th}
	e.raw = body
	h := message.Header{Header: th.Copy()}
	fixParams(&h, "Content-Type")
	fixParams(&h, "Content-Disposition")
	var r io.Reader = bytes.NewReader(body)
	t, _, _ := h.ContentType()
	if !strings.HasPrefix(t, "multipart/") && strings.EqualFold(h.Get("Content-Transfer-Encoding"), "base64") {
		var dec []byte
		dec, e.err = decodeBase64(body)
		h.Del("Content-Transfer-Encoding")
		r = bytes.NewReader(dec)
	}
	ent, err := message.New(h, r)
	if err != nil && e.err == nil {
		e.err = err
	}
	e.ent = ent
	return e
}

// splitHeader cuts raw into the header and the body. A header that
// textproto.ReadHeader refuses is mended (mended is true, err tells why):
// a line that is not "Key: value" joins the field before it, as a broken
// fold; when the first line is no field, there is no header at all. A
// leading mbox "From " line goes without a note.
func splitHeader(raw []byte) (hdr, body []byte, mended bool, err error) {
	rest := raw
	for bytes.HasPrefix(rest, []byte("From ")) {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			return []byte("\r\n"), nil, false, nil
		}
		rest = rest[i+1:]
	}
	var b bytes.Buffer
	first := true
	for len(rest) > 0 {
		line := rest
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			line = rest[:i+1]
		}
		t := bytes.TrimRight(line, "\r\n")
		switch {
		case len(t) == 0:
			b.WriteString("\r\n")
			return b.Bytes(), rest[len(line):], mended, err
		case first && (t[0] == ' ' || t[0] == '\t' || !validField(t)):
			if err == nil {
				err = fmt.Errorf("no header: %q", t)
			}
			return []byte("\r\n"), rest, true, err
		case t[0] == ' ' || t[0] == '\t' || validField(t):
			b.Write(t)
		default:
			if err == nil {
				err = fmt.Errorf("bad header line %q", t)
			}
			mended = true
			b.WriteByte(' ')
			b.Write(t)
		}
		b.WriteString("\r\n")
		first = false
		rest = rest[len(line):]
	}
	b.WriteString("\r\n")
	return b.Bytes(), nil, mended, err
}

// validField reports a "Key: value" line that textproto.ReadHeader takes.
func validField(t []byte) bool {
	i := bytes.IndexByte(t, ':')
	if i < 0 {
		return false
	}
	for _, c := range bytes.Trim(t[:i], " \t") {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

// errNote formats a problem for Parsed.Note: one short, clean line.
func errNote(what string, err error) string {
	s := what
	if err != nil {
		s += ": " + err.Error()
	}
	return "[NeoPine: " + Truncate(cleanLine(s), 200, "...") + "]"
}

// reader reads the part tree of one message.
type reader struct {
	parts int         // parts read so far, for maxParts
	spare []spareBody // the body texts of winmail.dat parts (winmail.go)
}

// part reads an entity into a Part tree, numbering parts like IMAP.
func (r *reader) part(e entity, id string, depth int) *Part {
	r.parts++
	t, params, _ := e.ent.Header.ContentType()
	if t == "" {
		t = "text/plain"
	}
	p := &Part{ID: id, Type: strings.ToLower(t), Params: params, Err: e.err}
	if p.Err == nil && e.mended != nil && id != "" { // Parse notes the root's
		p.Err = fmt.Errorf("broken header: %w", e.mended)
	}
	if disp, dp, err := e.ent.Header.ContentDisposition(); err == nil {
		p.Disposition = strings.ToLower(disp)
		p.Filename = cleanName(decodeWord(dp["filename"]))
	}
	if p.Filename == "" && params["name"] != "" {
		p.Filename = cleanName(decodeWord(params["name"]))
	}
	p.ContentID = strings.Trim(cleanLine(e.ent.Header.Get("Content-Id")), "<> ")
	if p.IsMultipart() {
		chunks := splitParts(e.raw, params["boundary"])
		if depth >= maxDepth {
			chunks = nil
		}
		for i, c := range chunks {
			if r.parts >= maxParts {
				// The rest stays as raw text in one part.
				rest := e.raw[len(e.raw)-len(c.rest):]
				p.Children = append(p.Children, &Part{ID: childID(id, i), Type: "text/plain",
					Body: rest, Err: fmt.Errorf("more than %d parts: the rest as raw text", maxParts)})
				break
			}
			p.Children = append(p.Children, r.part(readEntity(c.part), childID(id, i), depth+1))
		}
		if len(p.Children) > 0 {
			return p
		}
		// No parts (no boundary, or too deep): show the raw text, so
		// nothing is hidden.
		p.Type = "text/plain"
		if depth >= maxDepth {
			p.Err = fmt.Errorf("parts nested more than %d deep: shown as raw text", maxDepth)
		} else {
			p.Err = errors.New("multipart without parts: shown as raw text")
		}
		p.Body = e.raw
		if p.ID == "" {
			p.ID = "1"
		}
		return p
	}
	if p.ID == "" {
		p.ID = "1"
	}
	body, err := io.ReadAll(e.ent.Body)
	p.Body = body
	if err != nil && p.Err == nil {
		p.Err = err
	}
	if p.Type == "message/rfc822" && p.Filename == "" {
		p.Filename = "message.eml"
	}
	if isWinmail(p) {
		r.winmail(p, id)
	}
	return p
}

func childID(id string, i int) string {
	if id == "" {
		return strconv.Itoa(i + 1)
	}
	return id + "." + strconv.Itoa(i+1)
}

// chunk is one part of a multipart body; rest is the body from the part on.
type chunk struct {
	part, rest []byte
}

// splitParts cuts a multipart body at its boundary lines (RFC 2046
// 5.1.1). A missing close line is no error: the last part runs to the
// end. It reads each byte once, so deep nesting costs depth x size.
func splitParts(body []byte, boundary string) []chunk {
	if boundary == "" {
		return nil
	}
	dash := []byte("--" + boundary)
	var out []chunk
	start := -1 // start of the current part
	for off := 0; off < len(body); {
		i := bytes.Index(body[off:], dash)
		if i < 0 {
			break
		}
		i += off
		off = i + len(dash)
		if i > 0 && body[i-1] != '\n' {
			continue
		}
		end := len(body)
		if j := bytes.IndexByte(body[off:], '\n'); j >= 0 {
			end = off + j + 1
		}
		tail := body[off:end]
		final := bytes.HasPrefix(tail, []byte("--"))
		if final {
			tail = tail[2:]
		}
		if len(bytes.Trim(tail, " \t\r\n")) != 0 {
			continue // "--boundaryX": a longer boundary, or text
		}
		if start >= 0 {
			out = append(out, chunk{trimEOL(body[start:i]), body[start:]})
		}
		if final {
			return out
		}
		start, off = end, end
	}
	if start >= 0 && start < len(body) {
		out = append(out, chunk{body[start:], body[start:]})
	}
	return out
}

// trimEOL drops the line break before a boundary: it belongs to the
// boundary.
func trimEOL(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	return bytes.TrimSuffix(b, []byte("\r"))
}

// fixParams rewrites a Content-Type or Content-Disposition that
// mime.ParseMediaType refuses (duplicate or bad parameters, "boundary=
// ----=_x" unquoted), so go-message sees the type and its parameters.
func fixParams(h *message.Header, key string) {
	v := h.Get(key)
	if v == "" {
		return
	}
	if _, _, err := mime.ParseMediaType(v); err == nil {
		return
	}
	t, params := looseParams(v)
	if t == "" {
		h.Del(key)
		return
	}
	if f := mime.FormatMediaType(t, params); f != "" {
		h.Set(key, f)
		return
	}
	if f := mime.FormatMediaType(t, nil); f != "" {
		h.Set(key, f)
		return
	}
	h.Del(key)
}

// looseParams splits "type; a=b; c=\"d\"" without rules: the first value of
// a parameter wins, bad ones go.
func looseParams(v string) (string, map[string]string) {
	var parts []string
	var b strings.Builder
	quote, esc := false, false
	for _, r := range v {
		switch {
		case esc:
			esc = false
		case quote && r == '\\':
			esc = true
		case r == '"':
			quote = !quote
		case r == ';' && !quote:
			parts = append(parts, b.String())
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	parts = append(parts, b.String())
	t := strings.ToLower(strings.TrimSpace(parts[0]))
	if strings.Count(t, "/") > 1 || strings.ContainsAny(t, " \t\"") {
		t = ""
	}
	params := map[string]string{}
	for _, p := range parts[1:] {
		k, val, ok := strings.Cut(p, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		if !ok || !isToken(k) {
			continue // FormatMediaType would refuse all of them
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(val[1 : len(val)-1])
		}
		if _, dup := params[k]; !dup {
			params[k] = val
		}
	}
	return t, params
}

// isToken reports an RFC 2045 token: a parameter name.
func isToken(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r >= 0x7f || strings.ContainsRune(`()<>@,;:\"/[]?=`, r)
	})
}

// decodeBase64 decodes base64 without giving up: a line with characters
// outside the alphabet is skipped (a list footer after the data), and each
// run between "=" pads is decoded on its own (old encoders pad every line).
func decodeBase64(b []byte) ([]byte, error) {
	out := make([]byte, 0, len(b)*3/4)
	seg := make([]byte, 0, 1024)
	flush := func() {
		if len(seg)%4 == 1 {
			seg = seg[:len(seg)-1] // 6 bits: not a byte
		}
		n := base64.RawStdEncoding.DecodedLen(len(seg))
		out = append(out, make([]byte, n)...)
		m, _ := base64.RawStdEncoding.Decode(out[len(out)-n:], seg)
		out = out[:len(out)-n+m]
		seg = seg[:0]
	}
	bad := 0
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line = b[:i]
			b = b[i+1:]
		} else {
			b = nil
		}
		line = bytes.TrimSpace(line)
		if bytes.ContainsFunc(line, func(r rune) bool { return !isB64(r) && r != '=' }) {
			flush()
			bad++
			continue
		}
		for _, c := range line {
			if c == '=' {
				flush()
			} else {
				seg = append(seg, c)
			}
		}
	}
	flush()
	if bad > 0 {
		return out, fmt.Errorf("base64: %d bad lines skipped", bad)
	}
	return out, nil
}

func isB64(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/'
}

func (p *Parsed) readHeader() {
	h := gomail.Header{Header: p.Header}
	p.Date, _ = h.Date()
	p.Subject, _ = h.Subject()
	p.Subject = cleanLine(p.Subject)
	p.From = addrs(h, "From")
	p.To = addrs(h, "To")
	p.Cc = addrs(h, "Cc")
	p.ReplyTo = addrs(h, "Reply-To")
	p.MessageID, _ = h.MessageID()
	p.MessageID = cleanLine(p.MessageID)
	if ids, _ := h.MsgIDList("In-Reply-To"); len(ids) > 0 {
		p.InReplyTo = cleanLine(ids[0])
	}
	p.References, _ = h.MsgIDList("References")
	for i, r := range p.References {
		p.References[i] = cleanLine(r)
	}
}

// addrs reads an address header. Names and addresses are cleaned (no
// terminal escapes, Latin-1 read as such).
func addrs(h gomail.Header, key string) []mail.Address {
	list, err := h.AddressList(key)
	if err == nil && len(list) > 0 {
		out := make([]mail.Address, 0, len(list))
		for _, a := range list {
			ad := mail.Address{Name: cleanLine(a.Name), Email: cleanLine(a.Address)}
			if ad.Email != "" && !writable(ad.Email) {
				// net/mail reads some it cannot write back: keep the
				// text to show, not an address to answer.
				ad = mail.Address{Name: strings.TrimSpace(ad.Name + " <" + ad.Email + ">")}
			}
			out = append(out, ad)
		}
		return out
	}
	// A broken header: read the raw text loosely (raw 8-bit names,
	// "Doe, John <j@x>"), else show the decoded text as a name.
	if l := looseAddrs(cleanLine(h.Get(key))); len(l) > 0 {
		return l
	}
	v, _ := h.Text(key)
	if v = strings.TrimSpace(cleanLine(v)); v != "" {
		return []mail.Address{{Name: v}}
	}
	return nil
}

// writable reports whether an address can be answered: at most 254
// bytes (RFC 5321 4.5.3.1; longer does not fit a header line either),
// and it reads back the same after mail.FormatList.
func writable(email string) bool {
	if len(email) > 254 {
		return false
	}
	l, err := mail.ParseList(mail.Address{Email: email}.String())
	return err == nil && len(l) == 1 && l[0].Email == email
}

var angleAddr = regexp.MustCompile(`^(.*)<([^<>@\s]+@[^<>@\s]+)>\s*$`)

// looseAddrs reads an address list that net/mail refuses. Each piece is
// "name <a@b>" (any name) or "a@b"; a piece without an address is the
// first half of the next name ("Doe, John <j@x>"). It returns nil when a
// piece is none of these.
func looseAddrs(s string) []mail.Address {
	var out []mail.Address
	var pending []string
	for _, part := range mail.SplitList(s) {
		var a mail.Address
		if l, err := mail.ParseList(part); err == nil && len(l) == 1 && writable(l[0].Email) {
			a = l[0]
		} else if m := angleAddr.FindStringSubmatch(part); m != nil && writable(m[2]) {
			a = mail.Address{Name: strings.Trim(strings.TrimSpace(decodeWord(m[1])), `"`), Email: m[2]}
		} else if !strings.ContainsAny(part, "@<>") {
			pending = append(pending, part)
			continue
		} else {
			return nil
		}
		if len(pending) > 0 {
			a.Name = strings.TrimSpace(strings.Join(append(pending, a.Name), ", "))
			pending = nil
		}
		a.Name = cleanLine(a.Name)
		out = append(out, a)
	}
	if len(pending) > 0 {
		return nil
	}
	return out
}

func decodeWord(s string) string {
	if s == "" {
		return s
	}
	dec := mime.WordDecoder{CharsetReader: message.CharsetReader}
	if out, err := dec.DecodeHeader(s); err == nil {
		return out
	}
	return s
}

func (p *Parsed) collect(part *Part) {
	if part == nil {
		return
	}
	if part.IsMultipart() {
		for _, c := range part.Children {
			p.collect(c)
		}
		return
	}
	p.Parts = append(p.Parts, part)
}

// chooseBody picks the body part: the first inline text part, with
// multipart/alternative resolved by preference.
func (p *Parsed) chooseBody(opts Options) {
	p.Body = findBody(p.Root, opts)
	var htmlPart *Part
	if p.Body != nil && p.Body.Type == "text/html" {
		htmlPart = p.Body
	} else if alt := findType(p.Root, "text/html"); alt != nil && alt.Disposition != "attachment" {
		htmlPart = alt
	}
	if htmlPart != nil {
		p.HTML = string(htmlPart.Body)
	}
	switch {
	case p.Body == nil:
		p.Text = ""
	case p.Body.Type == "text/html", p.Body.Type == "text/plain" && looksHTML(p.Body.Body):
		// A text/plain body that is HTML is shown as HTML too.
		src := string(p.Body.Body)
		p.Text, p.Styled, p.Links, p.Images = renderBoth(src)
		p.FromHTML = true
		if p.HTML == "" {
			p.HTML = src
		}
	default:
		p.Text = dropBreakTags(cleanText(normalizeText(string(p.Body.Body), p.Body.Params)))
		p.Links = FindLinks(p.Text)
		p.Images = textImages(p.Text)
	}
	if p.Body != nil && p.Body.Err != nil {
		p.Note(errNote("part "+p.Body.ID, p.Body.Err))
	}
	alt := p.altParts()
	for _, part := range p.Parts {
		if part == p.Body {
			continue
		}
		// The other half of the alternative is not an attachment.
		if htmlPart == part && p.Body != nil && p.Body.Type == "text/plain" {
			continue
		}
		// An invitation in the alternative stays in the list: it is
		// answered from there, and can be saved.
		if alt[part] && !IsCalendar(part) {
			continue
		}
		p.Attachments = append(p.Attachments, part)
	}
}

// PlainBody is the body as text for editing (a postponed draft): a
// text/plain body that looks like HTML stays as written, not rendered.
func (p *Parsed) PlainBody() string {
	if p.Body != nil && p.Body.Type == "text/plain" && p.FromHTML {
		return cleanText(normalizeText(string(p.Body.Body), p.Body.Params))
	}
	return p.Text
}

// Note puts a line of text before the body.
func (p *Parsed) Note(s string) {
	p.Text = s + "\n\n" + p.Text
	if p.Styled != "" {
		p.Styled = s + "\n\n" + p.Styled
	}
	// The pictures of the body are that many lines further down.
	n := strings.Count(s, "\n") + 2
	for i := range p.Images {
		if im := &p.Images[i]; im.TextLine < math.MaxInt-n {
			im.TextLine += n
		}
		if im := &p.Images[i]; p.Styled != "" && im.Line < math.MaxInt-n {
			im.Line += n
		}
	}
}

// altParts returns the parts in the same multipart/alternative as the
// body. One walk of the tree: 10,000 parts must not cost 10,000 walks.
func (p *Parsed) altParts() map[*Part]bool {
	if p.Body == nil {
		return nil
	}
	var parent func(n *Part) *Part
	parent = func(n *Part) *Part {
		for _, c := range n.Children {
			if c == p.Body {
				return n
			}
			if r := parent(c); r != nil {
				return r
			}
		}
		return nil
	}
	par := parent(p.Root)
	if par == nil || par.Type != "multipart/alternative" {
		return nil
	}
	set := map[*Part]bool{}
	var add func(n *Part)
	add = func(n *Part) {
		set[n] = true
		for _, c := range n.Children {
			add(c)
		}
	}
	add(par)
	return set
}

func findBody(part *Part, opts Options) *Part {
	if part == nil {
		return nil
	}
	switch {
	case part.Type == "multipart/alternative":
		want := []string{"text/plain", "text/html"}
		if opts.PreferHTML {
			want = []string{"text/html", "text/plain"}
		}
		// Look into each child once: nested alternatives would cost
		// 3^depth.
		cand := make([]*Part, len(part.Children))
		for i, c := range part.Children {
			cand[i] = c
			if c.IsMultipart() {
				cand[i] = findBody(c, opts)
			}
		}
		var found []*Part
		for _, w := range want {
			for _, c := range cand {
				if c != nil && c.Type == w {
					found = append(found, c)
					break
				}
			}
		}
		// Some senders put the HTML in the text/plain half too: then the
		// text/html half reads better.
		if len(found) == 2 && found[0].Type == "text/plain" && looksHTML(found[0].Body) {
			return found[1]
		}
		if len(found) > 0 {
			return found[0]
		}
		if len(part.Children) > 0 {
			if part.Children[0].IsMultipart() {
				return cand[0]
			}
			return findBody(part.Children[0], opts)
		}
	case part.IsMultipart():
		for _, c := range part.Children {
			if b := findBody(c, opts); b != nil {
				return b
			}
		}
	case part.Disposition == "attachment":
		return nil
	case part.Type == "text/plain", part.Type == "text/html", part.Type == "text/enriched":
		return part
	}
	return nil
}

var htmlTag = regexp.MustCompile(`(?i)</?(p|br|div|span|strong|b|i|em|a|table|tr|td|ul|ol|li|h[1-6]|html|body|head|font|img)(\s[^>]*)?/?>`)

// looksHTML reports whether text sent as text/plain is HTML markup.
func looksHTML(b []byte) bool {
	s := bytes.TrimSpace(b)
	if len(s) == 0 || s[0] != '<' {
		return false
	}
	return len(htmlTag.FindAllIndex(s, 3)) == 3
}

func findType(part *Part, t string) *Part {
	if part == nil {
		return nil
	}
	if part.Type == t {
		return part
	}
	for _, c := range part.Children {
		if r := findType(c, t); r != nil {
			return r
		}
	}
	return nil
}

var (
	brTag   = regexp.MustCompile(`(?i)<br\s*/?>`)
	brStart = regexp.MustCompile(`(?i)^\s*<br\s*/?>\s?`)
	brEnd   = regexp.MustCompile(`(?i)\s*<br\s*/?>\s*$`)
)

// dropBreakTags removes the <br> tags of plain text that has one next to
// each line break (some billing systems write both). Only when 3 lines or
// more, and a quarter of the lines, start or end with one: plain text
// about HTML (code) keeps its tags. A tag inside a line breaks it.
func dropBreakTags(s string) string {
	if !strings.Contains(strings.ToLower(s), "<br") {
		return s
	}
	lines := strings.Split(s, "\n")
	edge, full := 0, 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		full++
		if brStart.MatchString(l) || brEnd.MatchString(l) {
			edge++
		}
	}
	if edge < 3 || edge*4 < full {
		return s
	}
	for i, l := range lines {
		l = brEnd.ReplaceAllString(brStart.ReplaceAllString(l, ""), "")
		lines[i] = brTag.ReplaceAllString(l, "\n")
	}
	return strings.Join(lines, "\n")
}

// normalizeText fixes line endings and undoes format=flowed.
func normalizeText(s string, params map[string]string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.EqualFold(params["format"], "flowed") {
		s = unflow(s, strings.EqualFold(params["delsp"], "yes"))
	}
	return s
}

// unflow joins RFC 3676 soft line breaks.
func unflow(s string, delsp bool) string {
	lines := strings.Split(s, "\n")
	var out []string
	var cur strings.Builder
	curQuote := -1
	flush := func() {
		if curQuote >= 0 {
			out = append(out, cur.String())
			cur.Reset()
			curQuote = -1
		}
	}
	for _, l := range lines {
		q := 0
		for q < len(l) && l[q] == '>' {
			q++
		}
		body := l[q:]
		if strings.HasPrefix(body, " ") {
			body = body[1:] // space stuffing
		}
		if l == "-- " {
			flush()
			out = append(out, l)
			continue
		}
		if curQuote >= 0 && q != curQuote {
			flush()
		}
		if curQuote < 0 {
			curQuote = q
			if q > 0 {
				cur.WriteString(strings.Repeat(">", q) + " ")
			}
		}
		if strings.HasSuffix(body, " ") {
			if delsp {
				body = body[:len(body)-1]
			}
			cur.WriteString(body)
			continue
		}
		cur.WriteString(body)
		flush()
	}
	flush()
	return strings.Join(out, "\n")
}

// HeaderValue returns a decoded header value, for the full header view.
// It is one clean line: an encoded newline must not fake a header line.
func (p *Parsed) HeaderValue(key string) string {
	v, err := p.Header.Text(key)
	if err != nil {
		v = p.Header.Get(key)
	}
	return cleanLine(v)
}

// RawHeader returns the header block as text, decoded where possible.
// Each field is one clean line.
func (p *Parsed) RawHeader() string {
	var b strings.Builder
	fields := p.Header.Fields()
	for fields.Next() {
		v, err := fields.Text()
		if err != nil {
			v = fields.Value()
		}
		fmt.Fprintf(&b, "%s: %s\n", cleanLine(fields.Key()), cleanLine(v))
	}
	return b.String()
}
