package pst

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/mail"
	pstfile "github.com/tenox7/neopine/internal/pst"
)

// maxHeader is the most of a stored internet header that is used.
const maxHeader = 1 << 20

// builder writes an item of an Outlook data file as an RFC 5322 message.
// The same item always gives the same bytes: the backup knows a message
// by them.
type builder struct {
	bytes.Buffer
	id  uint32 // of the item, for the boundaries
	seq int
}

// build makes the message of an item.
func build(id uint32, m *pstfile.Message) []byte {
	b := &builder{id: id}
	b.message(m)
	return b.Bytes()
}

func (b *builder) boundary() string {
	b.seq++
	return fmt.Sprintf("=_NeoPine_%08x_%d", b.id, b.seq)
}

// notKept are the fields of a stored header that describe the MIME form
// the message had on the internet. The message gets a new form here.
var notKept = map[string]bool{
	"content-type": true, "content-transfer-encoding": true, "mime-version": true,
	"content-disposition": true, "content-length": true, "content-id": true,
	"content-description": true, "lines": true,
}

// people are the fields of a stored header that name people.
var people = map[string]bool{"from": true, "sender": true, "to": true, "cc": true, "bcc": true, "reply-to": true}

// stored reads the header that the file kept: the lines of each field
// that stays. Fields of the MIME form go. So do fields for people that
// hold addresses of an Exchange system ("/O=COMPANY/CN=NAME") in place
// of internet addresses: the properties give the names better.
func stored(h string) (fields [][]string, have map[string]bool) {
	have = map[string]bool{}
	if len(h) > maxHeader {
		h = h[:maxHeader]
	}
	var cur []string
	key := ""
	end := func() {
		if cur == nil {
			return
		}
		all := strings.ToLower(strings.Join(cur, " "))
		if !notKept[key] && !(people[key] && strings.Contains(all, "/o=")) {
			fields = append(fields, cur)
			have[key] = true
		}
		cur = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(h, "\r\n", "\n"), "\n") {
		line = strings.Map(func(r rune) rune {
			if r == '\t' || r >= 0x20 && r != 0x7f && r != utf8.RuneError {
				return r
			}
			return -1
		}, line)
		if strings.TrimSpace(line) == "" {
			if cur != nil || len(fields) > 0 {
				break // the end of the header
			}
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if cur != nil {
				cur = append(cur, line)
			}
			continue
		}
		end()
		name, _, ok := strings.Cut(line, ":")
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			// "Microsoft Mail Internet Headers Version 2.0" comes first
			// in old files. Other lines that are no field are dropped
			// with the lines that continue them.
			continue
		}
		key, cur = strings.ToLower(name), []string{line}
	}
	end()
	return fields, have
}

// header writes the header of the message: the one the internet gave it
// when the file kept it, and what it lacks from the properties.
func (b *builder) header(m *pstfile.Message) {
	fields, have := stored(m.Headers)
	kept := len(fields) > 0
	for _, f := range fields {
		for _, line := range f {
			b.WriteString(line + "\r\n")
		}
	}
	field := func(key, value string) {
		if value != "" && !have[strings.ToLower(key)] {
			b.WriteString(key + ": " + value + "\r\n")
		}
	}
	date := m.Date
	if date.IsZero() {
		date = m.Received
	}
	if !date.IsZero() {
		field("Date", date.UTC().Format(time.RFC1123Z))
	}
	field("From", addr(m.From))
	if !kept {
		field("Sender", addr(m.Sender))
	}
	for _, k := range []struct {
		kind int
		key  string
	}{{pstfile.To, "To"}, {pstfile.Cc, "Cc"}, {pstfile.Bcc, "Bcc"}} {
		if k.kind == pstfile.Bcc && kept {
			continue // only the sender's own copy names them
		}
		var list []string
		for _, r := range m.Recipients {
			if r.Kind == k.kind {
				if a := addr(r.Address); a != "" {
					list = append(list, a)
				}
			}
		}
		field(k.key, strings.Join(list, ",\r\n "))
	}
	field("Message-ID", oneLine(m.MessageID))
	field("In-Reply-To", oneLine(m.InReplyTo))
	field("References", oneLine(m.References))
	if m.Important == 2 {
		field("Importance", "high")
	}
	field("Subject", word(m.Subject))
	if c := oneLine(m.Class); c != "" && !strings.HasPrefix(strings.ToUpper(c), "IPM.NOTE") {
		// Not mail: an appointment, a contact, a task, ...
		field("X-Outlook-Class", word(c))
	}
	b.WriteString("MIME-Version: 1.0\r\n")
}

// oneLine makes a value safe as one header line.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// word is text for a header: as it is when it is plain ASCII, else as
// MIME encoded words.
func word(s string) string {
	s = oneLine(s)
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return mime.BEncoding.Encode("utf-8", s)
		}
	}
	return s
}

// addr is an address for a header. An item of an Exchange system can
// have a name and no internet address: then the name stands alone, in
// quotes, so a comma in it ("Last, First") does not end it.
func addr(a pstfile.Address) string {
	name, email := oneLine(a.Name), oneLine(a.Email)
	if strings.ContainsAny(email, " <>\",;:()") {
		email = ""
	}
	switch {
	case email != "":
		return mail.Address{Name: name, Email: email}.String()
	case name == "":
		return ""
	}
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			return mime.BEncoding.Encode("utf-8", name)
		}
	}
	return mail.QuoteName(name)
}

// related reports an attachment that is a picture of the HTML body.
func related(m *pstfile.Message, a *pstfile.Attachment) bool {
	return m.HTML != "" && a.ContentID != "" && a.Message == nil &&
		(a.Hidden || strings.Contains(m.HTML, "cid:"+a.ContentID))
}

func (b *builder) message(m *pstfile.Message) {
	b.header(m)
	var inline, files []*pstfile.Attachment
	for i := range m.Attachments {
		if a := &m.Attachments[i]; related(m, a) {
			inline = append(inline, a)
		} else {
			files = append(files, a)
		}
	}
	text := m.Text
	if len(m.Problems) > 0 {
		text = "[NeoPine: " + strings.Join(m.Problems, "; ") + "]\n\n" + text
	}
	// The body, with the layers it needs: files around pictures around
	// the two forms of the text.
	body := func() {
		switch {
		case m.HTML != "" && strings.TrimSpace(text) != "":
			bd := b.boundary()
			b.WriteString("Content-Type: multipart/alternative; boundary=\"" + bd + "\"\r\n\r\n")
			b.WriteString("--" + bd + "\r\n")
			b.text("text/plain", text)
			b.WriteString("--" + bd + "\r\n")
			b.text("text/html", m.HTML)
			b.WriteString("--" + bd + "--\r\n")
		case m.HTML != "":
			b.text("text/html", m.HTML)
		default:
			b.text("text/plain", text)
		}
	}
	withPictures := func() {
		if len(inline) == 0 {
			body()
			return
		}
		bd := b.boundary()
		b.WriteString("Content-Type: multipart/related; boundary=\"" + bd + "\"\r\n\r\n")
		b.WriteString("--" + bd + "\r\n")
		body()
		for _, a := range inline {
			b.WriteString("--" + bd + "\r\n")
			b.file(a, "inline")
		}
		b.WriteString("--" + bd + "--\r\n")
	}
	if len(files) == 0 {
		withPictures()
		return
	}
	bd := b.boundary()
	b.WriteString("Content-Type: multipart/mixed; boundary=\"" + bd + "\"\r\n\r\n")
	b.WriteString("--" + bd + "\r\n")
	withPictures()
	for _, a := range files {
		b.WriteString("--" + bd + "\r\n")
		if a.Message != nil {
			b.WriteString("Content-Type: message/rfc822\r\nContent-Disposition: attachment\r\n\r\n")
			b.message(a.Message)
			b.WriteString("\r\n")
			continue
		}
		b.file(a, "attachment")
	}
	b.WriteString("--" + bd + "--\r\n")
}

// text writes a text part: its header lines, an empty line, the text.
func (b *builder) text(typ, s string) {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
	b.WriteString("Content-Type: " + typ + "; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(b)
	w.Write([]byte(s))
	w.Close()
	b.WriteString("\r\n")
}

// file writes an attachment part.
func (b *builder) file(a *pstfile.Attachment, disposition string) {
	name := fileName(a.Name)
	typ := fileType(a.Type, name)
	if name != "" {
		typ = mime.FormatMediaType(typ, map[string]string{"name": name})
		disposition = mime.FormatMediaType(disposition, map[string]string{"filename": name})
	}
	b.WriteString("Content-Type: " + typ + "\r\nContent-Transfer-Encoding: base64\r\n")
	b.WriteString("Content-Disposition: " + disposition + "\r\n")
	if id := oneLine(a.ContentID); id != "" && !strings.ContainsAny(id, "<> ") {
		b.WriteString("Content-ID: <" + id + ">\r\n")
	}
	b.WriteString("\r\n")
	const line = 57 // bytes that make 76 characters
	enc := make([]byte, 78)
	for d := a.Data; len(d) > 0; {
		n := min(line, len(d))
		base64.StdEncoding.Encode(enc, d[:n])
		b.Write(enc[:base64.StdEncoding.EncodedLen(n)])
		b.WriteString("\r\n")
		d = d[n:]
	}
}

// fileName is the name of an attachment for a header: the last part of
// a path, without control characters, not too long.
func fileName(s string) string {
	s = oneLine(s)
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	for len(s) > 200 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}

// fileType is the MIME type of an attachment: the one the file names
// when it is a plain "type/subtype", else by the name.
func fileType(given, name string) string {
	t := strings.ToLower(strings.TrimSpace(given))
	if a, b, ok := strings.Cut(t, "/"); ok && token(a) && token(b) && a != "multipart" && a != "message" {
		return t
	}
	t, _, _ = mime.ParseMediaType(mime.TypeByExtension(strings.ToLower(filepath.Ext(name))))
	if t == "" || strings.HasPrefix(t, "multipart/") || strings.HasPrefix(t, "message/") {
		return "application/octet-stream"
	}
	return t
}

func token(s string) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("!#$&-^_.+", c) >= 0) {
			return false
		}
	}
	return true
}
