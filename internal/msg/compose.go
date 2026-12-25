package msg

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	gomail "github.com/emersion/go-message/mail"

	"github.com/tenox7/neopine/internal/mail"
)

// Attachment is a file to send.
type Attachment struct {
	Name string
	Type string // MIME type; sniffed when empty
	Data []byte
}

// LoadAttachment reads a file from disk.
func LoadAttachment(path string) (Attachment, error) {
	// Only a file: a pipe would wait for a writer, a device like
	// /dev/zero never ends.
	fi, err := os.Stat(path)
	if err != nil {
		return Attachment{}, err
	}
	if !fi.Mode().IsRegular() {
		return Attachment{}, fmt.Errorf("%s is not a file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return Attachment{}, err
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil {
		return Attachment{}, err
	} else if !fi.Mode().IsRegular() {
		return Attachment{}, fmt.Errorf("%s is not a file", path)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{Name: filepath.Base(path), Data: data}, nil
}

// MIMEType returns the attachment's type, guessing from the name and data.
func (a Attachment) MIMEType() string {
	if a.Type != "" {
		return a.Type
	}
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(a.Name))); t != "" {
		return t
	}
	return http.DetectContentType(a.Data)
}

// Draft is a message being written.
type Draft struct {
	From        mail.Address
	To          []mail.Address
	Cc          []mail.Address
	Bcc         []mail.Address
	Subject     string
	InReplyTo   string
	References  []string
	Body        string
	Attachments []Attachment
	Headers     map[string]string // extra headers (X-Mailer etc.)
	Date        time.Time
	MessageID   string
	// Calendar: calendar data that goes with the text, as the other
	// half of a multipart/alternative (an answer to an invitation, RFC
	// 6047). CalendarMethod is its method (REPLY). No attachments then.
	Calendar       []byte
	CalendarMethod string
	// QP: the text goes quoted-printable also when it is 7bit, so no
	// line changes on the way (a signed message: trailing spaces).
	QP bool
}

// Recipients returns every envelope recipient (To, Cc and Bcc).
func (d *Draft) Recipients() []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]mail.Address{d.To, d.Cc, d.Bcc} {
		for _, a := range list {
			k := strings.ToLower(a.Email)
			if a.Email != "" && !seen[k] {
				seen[k] = true
				out = append(out, a.Email)
			}
		}
	}
	return out
}

// Build renders the draft as an RFC 5322 message. Bcc is not written.
func (d *Draft) Build() ([]byte, error) {
	var h gomail.Header
	if d.Date.IsZero() {
		d.Date = time.Now()
	}
	h.SetDate(d.Date)
	// mail.FormatList, not SetAddressList: net/mail leaves "\\" raw in
	// encoded names, and readers then fail on the header.
	h.Set("From", mail.FormatList([]mail.Address{d.From}))
	if len(d.To) > 0 {
		h.Set("To", mail.FormatList(d.To))
	}
	if len(d.Cc) > 0 {
		h.Set("Cc", mail.FormatList(d.Cc))
	}
	if strings.Contains(d.Subject, "=?") {
		// SetSubject writes ASCII as is, and the reader would decode it.
		h.Set("Subject", encodeWords(d.Subject))
	} else {
		h.SetSubject(d.Subject)
	}
	if d.MessageID == "" {
		if err := h.GenerateMessageIDWithHostname(domainOf(d.From.Email)); err != nil {
			return nil, err
		}
		d.MessageID, _ = h.MessageID()
	} else {
		h.SetMessageID(d.MessageID)
	}
	if d.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{d.InReplyTo})
	}
	if len(d.References) > 0 {
		h.SetMsgIDList("References", d.References)
	}
	for k, v := range d.Headers {
		h.SetText(k, v)
	}

	// A lone CR must not go out bare (RFC 5322 2.3): it is a line break.
	body := strings.ReplaceAll(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\r", "\n")
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}

	var buf bytes.Buffer
	textHeader := func() gomail.InlineHeader {
		var th gomail.InlineHeader
		th.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
		if is7bit(body) && maxLine(body) <= 998 && !d.QP {
			th.Set("Content-Transfer-Encoding", "7bit")
		} else {
			th.Set("Content-Transfer-Encoding", "quoted-printable")
		}
		return th
	}

	if len(d.Calendar) > 0 {
		if len(d.Attachments) > 0 {
			return nil, fmt.Errorf("a message with calendar data cannot have attachments")
		}
		iw, err := gomail.CreateInlineWriter(&buf, h)
		if err != nil {
			return nil, err
		}
		pw, err := iw.CreatePart(textHeader())
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(pw, body); err != nil {
			return nil, err
		}
		pw.Close()
		var ch gomail.InlineHeader
		ch.SetContentType("text/calendar", map[string]string{"charset": "utf-8", "method": d.CalendarMethod})
		// Line ends as in the text: the transport makes them CRLF.
		cal := strings.ReplaceAll(string(d.Calendar), "\r\n", "\n")
		if is7bit(cal) && maxLine(cal) <= 998 {
			ch.Set("Content-Transfer-Encoding", "7bit")
		} else {
			ch.Set("Content-Transfer-Encoding", "quoted-printable")
		}
		cw, err := iw.CreatePart(ch)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(cw, cal); err != nil {
			return nil, err
		}
		cw.Close()
		if err := iw.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}

	if len(d.Attachments) == 0 {
		h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
		th := textHeader()
		h.Set("Content-Transfer-Encoding", th.Get("Content-Transfer-Encoding"))
		w, err := gomail.CreateSingleInlineWriter(&buf, h)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, body); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}

	mw, err := gomail.CreateWriter(&buf, h)
	if err != nil {
		return nil, err
	}
	iw, err := mw.CreateInline()
	if err != nil {
		return nil, err
	}
	pw, err := iw.CreatePart(textHeader())
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(pw, body); err != nil {
		return nil, err
	}
	pw.Close()
	iw.Close()
	for _, a := range d.Attachments {
		var ah gomail.AttachmentHeader
		t := a.MIMEType()
		if i := strings.IndexByte(t, ';'); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		ah.SetContentType(t, nil)
		ah.SetFilename(a.Name)
		ah.Set("Content-Transfer-Encoding", "base64")
		aw, err := mw.CreateAttachment(ah)
		if err != nil {
			return nil, err
		}
		if _, err := aw.Write(a.Data); err != nil {
			return nil, err
		}
		aw.Close()
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeWords writes s as RFC 2047 B words, for text that would read as
// encoded words itself.
func encodeWords(s string) string {
	var words []string
	for len(s) > 0 {
		n := min(len(s), 45)
		for n < len(s) && n > 1 && !utf8.RuneStart(s[n]) {
			n--
		}
		words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, " ")
}

func domainOf(email string) string {
	if i := strings.LastIndexByte(email, '@'); i >= 0 {
		return email[i+1:]
	}
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "localhost"
}

// is7bit reports text that may go as 7bit: printable ASCII, tab and
// newline (no NUL or other controls, RFC 5322 2.3).
func is7bit(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x7f || c < 0x20 && c != '\t' && c != '\n' {
			return false
		}
	}
	return true
}

func maxLine(s string) int {
	m := 0
	for _, l := range strings.Split(s, "\n") {
		m = max(m, len(l))
	}
	return m
}

// ReplyOptions control how a reply is built.
type ReplyOptions struct {
	All     bool         // reply to all recipients
	Me      []string     // my own addresses, dropped from Cc
	From    mail.Address // the sender to use
	Include bool         // quote the original text
}

// Reply builds a reply draft for a parsed message.
func Reply(p *Parsed, o ReplyOptions) *Draft {
	d := &Draft{From: o.From}
	to := p.ReplyTo
	if len(to) == 0 {
		to = p.From
	}
	me := map[string]bool{}
	for _, m := range o.Me {
		me[strings.ToLower(m)] = true
	}
	// Replying to my own message: answer the original recipients.
	if len(to) > 0 && me[strings.ToLower(to[0].Email)] && len(p.To) > 0 {
		to = p.To
	}
	d.To = append(d.To, to...)
	if o.All {
		seen := map[string]bool{}
		for _, a := range d.To {
			seen[strings.ToLower(a.Email)] = true
		}
		for _, list := range [][]mail.Address{p.To, p.Cc} {
			for _, a := range list {
				k := strings.ToLower(a.Email)
				if a.Email == "" || seen[k] || me[k] {
					continue
				}
				seen[k] = true
				d.Cc = append(d.Cc, a)
			}
		}
	}
	d.Subject = Prefix("Re: ", p.Subject)
	d.InReplyTo = p.MessageID
	for _, id := range append(append([]string{}, p.References...), p.MessageID) {
		if id != "" { // an empty one would write "<>"
			d.References = append(d.References, id)
		}
	}
	if o.Include {
		who := "you"
		if len(p.From) > 0 {
			who = p.From[0].Display()
		}
		date := p.Date.Format("Mon, 2 Jan 2006")
		d.Body = fmt.Sprintf("\n\nOn %s, %s wrote:\n\n%s\n", date, who, Quote(stripSignature(p.Text)))
	}
	return d
}

// Forward builds a forward draft. The original attachments go along.
func Forward(p *Parsed, from mail.Address) *Draft {
	d := &Draft{From: from}
	d.Subject = Prefix("Fwd: ", p.Subject)
	var b strings.Builder
	b.WriteString("\n\n---------- Forwarded message ----------\n")
	fmt.Fprintf(&b, "Date: %s\n", p.Date.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "From: %s\n", mail.FormatDisplay(p.From))
	fmt.Fprintf(&b, "Subject: %s\n", p.Subject)
	if len(p.To) > 0 {
		fmt.Fprintf(&b, "To: %s\n", mail.FormatDisplay(p.To))
	}
	if len(p.Cc) > 0 {
		fmt.Fprintf(&b, "Cc: %s\n", mail.FormatDisplay(p.Cc))
	}
	b.WriteString("\n")
	b.WriteString(p.Text)
	b.WriteString("\n")
	d.Body = b.String()
	for _, a := range p.Attachments {
		d.Attachments = append(d.Attachments, Attachment{Name: nameOr(a), Type: a.Type, Data: a.Body})
	}
	return d
}

func nameOr(p *Part) string {
	if n := p.Name(); n != "" {
		return n
	}
	ext, _ := mime.ExtensionsByType(p.Type)
	if len(ext) > 0 {
		return "part" + p.ID + ext[0]
	}
	return "part" + p.ID
}

// Prefix adds "Re: " or "Fwd: " unless the subject already has it.
func Prefix(prefix, subject string) string {
	s := strings.TrimSpace(subject)
	low := strings.ToLower(s)
	p := strings.ToLower(strings.TrimSpace(prefix))
	if strings.HasPrefix(low, p) || (p == "fwd:" && strings.HasPrefix(low, "fw:")) {
		return s
	}
	return prefix + s
}

// Quote prefixes each line with "> ".
func Quote(text string) string {
	text = strings.TrimRight(text, "\n")
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, ">") {
			lines[i] = ">" + l
		} else if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

func stripSignature(text string) string {
	if i := strings.Index(text, "\n-- \n"); i >= 0 {
		return text[:i]
	}
	return text
}

// ParseRaw is a helper for backends: it reads the envelope fields of a raw
// message, for stores that have no server-side envelope (demo, maildir).
func ParseRaw(raw []byte) (*mail.Envelope, error) {
	e := readEntity(raw)
	p := &Parsed{Header: e.header}
	p.readHeader()
	env := &mail.Envelope{
		Date: p.Date, Subject: p.Subject, From: p.From, To: p.To, Cc: p.Cc,
		ReplyTo: p.ReplyTo, MessageID: p.MessageID, InReplyTo: p.InReplyTo,
		Size: int64(len(raw)),
	}
	t, _, _ := e.ent.Header.ContentType()
	if strings.HasPrefix(t, "multipart/mixed") {
		env.Attachment = true
	}
	return env, nil
}
