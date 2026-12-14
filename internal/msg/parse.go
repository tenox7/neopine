// Package msg turns raw RFC 5322 messages into something to show (text
// body, attachments, links) and builds outgoing messages (new, reply,
// forward).
package msg

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // registers charset decoders
	gomail "github.com/emersion/go-message/mail"

	"github.com/tenox7/neopine/internal/mail"
)

// Part is one MIME part of a message.
type Part struct {
	ID          string // "1", "1.2", ... like IMAP section numbers
	Type        string // lower case "text/plain"
	Params      map[string]string
	Disposition string // inline | attachment | ""
	Filename    string
	Body        []byte // transfer-decoded; text parts are UTF-8
	Children    []*Part
	Err         error // decoding problem, shown to the user
}

// IsText reports whether the part is text/*.
func (p *Part) IsText() bool { return strings.HasPrefix(p.Type, "text/") }

// IsImage reports whether the part is image/*.
func (p *Part) IsImage() bool { return strings.HasPrefix(p.Type, "image/") }

// IsMultipart reports whether the part is a container.
func (p *Part) IsMultipart() bool { return strings.HasPrefix(p.Type, "multipart/") }

// Name is the filename, or a description of the part.
func (p *Part) Name() string {
	if p.Filename != "" {
		return p.Filename
	}
	if n := p.Params["name"]; n != "" {
		return n
	}
	return ""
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
	Parts       []*Part // every leaf in order
}

// Options control how a message is shown.
type Options struct {
	PreferHTML bool // show the HTML alternative when there is one
}

// Parse parses a raw message. A broken message still returns as much as
// could be read, with the error noted in the text.
func Parse(raw []byte, opts Options) (*Parsed, error) {
	ent, err := message.Read(bytes.NewReader(raw))
	if ent == nil {
		return nil, err
	}
	p := &Parsed{Header: ent.Header}
	p.readHeader()
	p.Root = readPart(ent, "")
	p.collect(p.Root)
	p.chooseBody(opts)
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		p.Note(fmt.Sprintf("[NeoPine: %v]", err))
	}
	return p, nil
}

func (p *Parsed) readHeader() {
	h := gomail.Header{Header: p.Header}
	p.Date, _ = h.Date()
	p.Subject, _ = h.Subject()
	p.From = addrs(h, "From")
	p.To = addrs(h, "To")
	p.Cc = addrs(h, "Cc")
	p.ReplyTo = addrs(h, "Reply-To")
	p.MessageID, _ = h.MessageID()
	if ids, _ := h.MsgIDList("In-Reply-To"); len(ids) > 0 {
		p.InReplyTo = ids[0]
	}
	p.References, _ = h.MsgIDList("References")
}

func addrs(h gomail.Header, key string) []mail.Address {
	list, err := h.AddressList(key)
	if err != nil || len(list) == 0 {
		// Fall back to the raw, decoded text, so broken headers still show.
		if v, _ := h.Text(key); v != "" && len(list) == 0 {
			return []mail.Address{{Name: v}}
		}
	}
	out := make([]mail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, mail.Address{Name: a.Name, Email: a.Address})
	}
	return out
}

// readPart reads an entity into a Part tree, numbering parts like IMAP.
func readPart(e *message.Entity, id string) *Part {
	t, params, _ := e.Header.ContentType()
	if t == "" {
		t = "text/plain"
	}
	p := &Part{ID: id, Type: strings.ToLower(t), Params: params}
	if disp, dp, err := e.Header.ContentDisposition(); err == nil {
		p.Disposition = strings.ToLower(disp)
		p.Filename = decodeWord(dp["filename"])
	}
	if p.Filename == "" && params["name"] != "" {
		p.Filename = decodeWord(params["name"])
	}
	if mr := e.MultipartReader(); mr != nil {
		for i := 1; ; i++ {
			child, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				p.Err = err
				break
			}
			cid := fmt.Sprint(i)
			if id != "" {
				cid = id + "." + cid
			}
			p.Children = append(p.Children, readPart(child, cid))
		}
		return p
	}
	if p.ID == "" {
		p.ID = "1"
	}
	body, err := io.ReadAll(e.Body)
	p.Body = body
	if err != nil {
		p.Err = err
	}
	if p.Type == "message/rfc822" && p.Filename == "" {
		p.Filename = "message.eml"
	}
	return p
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
		p.Text, p.Links = HTMLToText(src)
		p.Styled, _ = HTMLToStyled(src)
		p.FromHTML = true
		if p.HTML == "" {
			p.HTML = src
		}
	default:
		p.Text = normalizeText(string(p.Body.Body), p.Body.Params)
		p.Links = FindLinks(p.Text)
	}
	for _, part := range p.Parts {
		if part == p.Body {
			continue
		}
		// The other half of the alternative is not an attachment.
		if htmlPart == part && p.Body != nil && p.Body.Type == "text/plain" {
			continue
		}
		if p.isAlternativeSibling(part) {
			continue
		}
		p.Attachments = append(p.Attachments, part)
	}
}

// Note puts a line of text before the body.
func (p *Parsed) Note(s string) {
	p.Text = s + "\n\n" + p.Text
	if p.Styled != "" {
		p.Styled = s + "\n\n" + p.Styled
	}
}

// isAlternativeSibling reports whether part sits in the same
// multipart/alternative as the body.
func (p *Parsed) isAlternativeSibling(part *Part) bool {
	if p.Body == nil {
		return false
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
		return false
	}
	var inside func(n *Part) bool
	inside = func(n *Part) bool {
		if n == part {
			return true
		}
		for _, c := range n.Children {
			if inside(c) {
				return true
			}
		}
		return false
	}
	return inside(par)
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
		var found []*Part
		for _, w := range want {
			for _, c := range part.Children {
				if c.Type == w {
					found = append(found, c)
					break
				}
				if c.IsMultipart() {
					if b := findBody(c, opts); b != nil && b.Type == w {
						found = append(found, b)
						break
					}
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
func (p *Parsed) HeaderValue(key string) string {
	v, err := p.Header.Text(key)
	if err != nil {
		return p.Header.Get(key)
	}
	return v
}

// RawHeader returns the header block as text, decoded where possible.
func (p *Parsed) RawHeader() string {
	var b strings.Builder
	fields := p.Header.Fields()
	for fields.Next() {
		v, err := fields.Text()
		if err != nil {
			v = fields.Value()
		}
		fmt.Fprintf(&b, "%s: %s\n", fields.Key(), v)
	}
	return b.String()
}
