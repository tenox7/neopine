package msg

import (
	"mime"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/codepage"
	"github.com/tenox7/neopine/internal/tnef"
)

// isWinmail reports a part that is a winmail.dat: the TNEF container of
// Outlook and Exchange. The content decides, the name or the type only
// allows it.
func isWinmail(p *Part) bool {
	if !tnef.Is(p.Body) {
		return false
	}
	switch p.Type {
	case "application/ms-tnef", "application/vnd.ms-tnef":
		return true
	}
	n := strings.ToLower(p.Name())
	return n == "winmail.dat" || strings.HasSuffix(n, ".tnef")
}

// WinmailText gives the text of a winmail.dat part that stays in the
// list of attachments (it has no files): its subject, its kind and its
// body. ok is false for a part that is no winmail.dat.
func WinmailText(p *Part) (text string, ok bool) {
	if p == nil || !isWinmail(p) {
		return "", false
	}
	f, _ := tnef.Decode(p.Body)
	if f == nil {
		return "", false
	}
	var b strings.Builder
	if s := cleanLine(f.Subject); s != "" {
		b.WriteString("Subject: " + s + "\n")
	}
	if s := cleanLine(f.Class); s != "" {
		b.WriteString("Kind: " + s + "\n")
	}
	b.WriteString("\n")
	switch {
	case f.HTML != "":
		body, _ := HTMLToStyledList(f.HTML)
		b.WriteString(body)
	case strings.TrimSpace(f.Text) != "":
		b.WriteString(cleanText(f.Text))
	default:
		b.WriteString("[This winmail.dat has no text and no files: only data for Outlook.]\n")
	}
	return b.String(), true
}

// spareBody is the body text a winmail.dat has. It is a part of the
// message only when the message has no other body (Parse decides).
type spareBody struct {
	in   *Part // the winmail.dat part
	body *Part
}

// winmail puts the files of a winmail.dat part in its place: the part
// becomes a container, and each file in it is a part as any other
// attachment. A winmail.dat with no files stays as it is, with a note.
func (r *reader) winmail(p *Part, id string) {
	f, _ := tnef.Decode(p.Body) // what a broken one still gives is shown
	if f == nil {
		return
	}
	kids, body := r.winmailParts(f, id, 0)
	if body != nil {
		body.Disposition = ""
		r.spare = append(r.spare, spareBody{in: p, body: body})
	}
	if len(kids) == 0 {
		p.Info = "Outlook data, no files inside"
		return
	}
	p.Type, p.Children, p.Body = "multipart/mixed", kids, nil
}

// winmailParts makes the parts of a TNEF stream: its files, and the body
// text (not in kids). Number 1 is kept for the body when there is one.
func (r *reader) winmailParts(f *tnef.File, id string, depth int) (kids []*Part, body *Part) {
	i := 0
	switch {
	case f.HTML != "":
		body = &Part{Type: "text/html", Body: []byte(f.HTML)}
	case strings.TrimSpace(f.Text) != "":
		body = &Part{Type: "text/plain", Body: []byte(f.Text)}
	}
	if body != nil {
		body.ID = childID(id, 0)
		body.Disposition = "attachment"
		i = 1
	}
	for _, a := range f.Attachments {
		if r.parts >= maxParts {
			break
		}
		r.parts++
		cid := childID(id, i)
		i++
		name := cleanName(a.Name)
		if a.Message != nil && depth < maxDepth {
			// A message in the message: a container of its own, with
			// its text as a file.
			sub, text := r.winmailParts(a.Message, cid, depth+1)
			if text != nil {
				text.Filename = cleanName(firstOf(a.Message.Subject, name, "message") + extOf(text.Type))
				sub = append([]*Part{text}, sub...)
			}
			if len(sub) > 0 {
				kids = append(kids, &Part{ID: cid, Type: "multipart/mixed", Filename: name, Children: sub})
				continue
			}
		}
		p := &Part{ID: cid, Type: fileType(a.Type, name), Disposition: "attachment", Filename: name,
			ContentID: strings.Trim(cleanLine(a.ContentID), "<> "), Body: a.Data}
		if p.IsText() && !utf8.Valid(p.Body) {
			p.Body = []byte(codepage.Decode(1252, p.Body))
		}
		kids = append(kids, p)
	}
	return kids, body
}

func firstOf(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func extOf(typ string) string {
	if typ == "text/html" {
		return ".html"
	}
	return ".txt"
}

// fileType is the MIME type of a file: the one the sender gave when it
// is a plain "type/subtype", else by the name.
func fileType(given, name string) string {
	t := strings.ToLower(strings.TrimSpace(given))
	if a, b, ok := strings.Cut(t, "/"); ok && token(a) && token(b) && a != "multipart" {
		return t
	}
	t, _, _ = mime.ParseMediaType(mime.TypeByExtension(strings.ToLower(filepath.Ext(name))))
	if t == "" || strings.HasPrefix(t, "multipart/") {
		return "application/octet-stream"
	}
	return t
}

// token reports a word that can be a half of a MIME type.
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

// useSpare makes the body text of a winmail.dat the body of the message
// when the message has no other: some servers send a message as a
// winmail.dat and nothing else.
func (r *reader) useSpare(root *Part, opts Options) {
	for _, s := range r.spare {
		if findBody(root, opts) != nil {
			return
		}
		s.in.Type, s.in.Body, s.in.Info = "multipart/mixed", nil, ""
		s.in.Children = append([]*Part{s.body}, s.in.Children...)
	}
}
