// Package mailfile has the code that local stores (maildir, mbox and the
// other Pine formats) share: envelopes from raw messages, and search.
package mailfile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non-UTF-8 headers
	gomail "github.com/emersion/go-message/mail"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Envelope parses the header of a raw message. date is the arrival time,
// used when the message has no Date header.
func Envelope(uid mail.UID, raw []byte, date time.Time, flags mail.Flags, size int64) *mail.Envelope {
	e := &mail.Envelope{UID: uid, Flags: flags, Size: size, Date: date}
	if e.Flags == nil {
		e.Flags = mail.Flags{}
	}
	ent, err := message.Read(bytes.NewReader(raw))
	if ent == nil {
		return e
	}
	_ = err // unknown charsets still give a usable header
	h := gomail.Header{Header: ent.Header}
	if d, err := h.Date(); err == nil && !d.IsZero() {
		e.Date = d
	}
	e.Subject, _ = h.Subject()
	e.From = addrList(h, "From")
	e.To = addrList(h, "To")
	e.Cc = addrList(h, "Cc")
	e.ReplyTo = addrList(h, "Reply-To")
	e.MessageID = strings.TrimSpace(h.Get("Message-Id"))
	if ids := strings.Fields(h.Get("In-Reply-To")); len(ids) > 0 {
		e.InReplyTo = ids[0]
	}
	e.Attachment = hasAttachment(ent)
	return e
}

func addrList(h gomail.Header, key string) []mail.Address {
	list, _ := h.AddressList(key)
	out := make([]mail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, mail.Address{Name: a.Name, Email: a.Address})
	}
	return out
}

func hasAttachment(ent *message.Entity) bool {
	found := false
	_ = ent.Walk(func(_ []int, part *message.Entity, err error) error {
		if err != nil || found {
			return nil
		}
		disp, dp, _ := part.Header.ContentDisposition()
		ct, cp, _ := part.Header.ContentType()
		if strings.EqualFold(disp, "attachment") ||
			(!strings.HasPrefix(ct, "text/") && !strings.HasPrefix(ct, "multipart/") &&
				(dp["filename"] != "" || cp["name"] != "")) {
			found = true
		}
		return nil
	})
	return found
}

// AttachmentHint guesses from a header alone whether a message has
// attachments: multipart/mixed, or a whole message that is not text.
func AttachmentHint(header []byte) bool {
	ent, _ := message.Read(bytes.NewReader(header))
	if ent == nil {
		return false
	}
	ct, _, err := ent.Header.ContentType()
	if err != nil || ct == "" {
		return false
	}
	return ct == "multipart/mixed" || (!strings.HasPrefix(ct, "text/") && !strings.HasPrefix(ct, "multipart/"))
}

// HeaderEnd returns the length of the header block of raw, blank line
// included, or len(raw) when there is no body.
func HeaderEnd(raw []byte) int {
	for i := 0; i < len(raw); {
		j := bytes.IndexByte(raw[i:], '\n')
		if j < 0 {
			return len(raw)
		}
		line := raw[i : i+j]
		i += j + 1
		if len(line) == 0 || (len(line) == 1 && line[0] == '\r') {
			return i
		}
	}
	return len(raw)
}

// Matches tells whether a message matches a search query,
// case-insensitively.
func Matches(m *mail.Message, q mail.Query) bool {
	e := m.Envelope
	has := func(hay, needle string) bool {
		return needle == "" || strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
	}
	body := string(m.Raw[HeaderEnd(m.Raw):])
	switch {
	case q.Unseen && e.Flags.Has(mail.FlagSeen),
		q.Flagged && !e.Flags.Has(mail.FlagFlagged),
		q.Deleted && !e.Flags.Has(mail.FlagDeleted),
		!q.Since.IsZero() && e.Date.Before(q.Since.Truncate(24*time.Hour)),
		!q.Before.IsZero() && !e.Date.Before(q.Before.Truncate(24*time.Hour)):
		return false
	}
	text := e.Subject + "\n" + mail.FormatDisplay(e.From) + "\n" + mail.FormatDisplay(e.To) + "\n" + string(m.Raw)
	// The raw bytes first (fast); then the text as the reader sees it:
	// a base64 or quoted-printable body, an encoded name in any header.
	return (has(text, q.Text) || msg.HasText(m.Raw, q.Text)) && has(mail.FormatDisplay(e.From), q.From) &&
		has(mail.FormatDisplay(e.To)+" "+mail.FormatDisplay(e.Cc), q.To) &&
		has(e.Subject, q.Subject) && has(body, q.Body)
}

// Rename moves the file src to dst, as os.Rename, but never replaces a
// file at dst: a message there would be lost. It links dst, then removes
// src. When dst exists, the error matches fs.ErrExist. Where there are no
// hard links, it checks dst first, then renames.
func Rename(src, dst string) error {
	err := os.Link(src, dst)
	if err == nil {
		if err := os.Remove(src); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, serr := os.Lstat(dst); serr == nil {
		return &fs.PathError{Op: "rename", Path: dst, Err: fs.ErrExist}
	}
	if _, serr := os.Lstat(src); serr != nil {
		return serr // src went away: not a link problem
	}
	return os.Rename(src, dst)
}

// SyncDir syncs a directory, so a new or renamed file in it stays after
// a crash.
func SyncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
