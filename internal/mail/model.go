// Package mail holds the domain model shared by every part of NeoPine:
// addresses, envelopes, flags, folders and messages, plus the interfaces
// that mail backends (stores) and transports (senders) implement.
package mail

import (
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// UID identifies a message inside one folder. For IMAP it is the IMAP UID;
// other backends use any stable, increasing number.
type UID uint32

// Flag is a message flag. The standard IMAP system flags are predefined;
// backends may carry any keyword.
type Flag string

const (
	FlagSeen      Flag = `\Seen`
	FlagAnswered  Flag = `\Answered`
	FlagFlagged   Flag = `\Flagged`
	FlagDeleted   Flag = `\Deleted`
	FlagDraft     Flag = `\Draft`
	FlagForwarded Flag = `$Forwarded`
	// The keywords of a spam report (the IANA registry of IMAP and JMAP
	// keywords, RFC 9051): the user says a message is junk, or is not.
	// A server can learn from them. A message has at most one of the
	// first two.
	FlagJunk     Flag = `$Junk`
	FlagNotJunk  Flag = `$NotJunk`
	FlagPhishing Flag = `$Phishing`
)

// Flags is a set of message flags.
type Flags map[Flag]bool

// Has reports whether f is set.
func (fs Flags) Has(f Flag) bool { return fs != nil && fs[f] }

// List returns the flags as a slice.
func (fs Flags) List() []Flag {
	out := make([]Flag, 0, len(fs))
	for f, on := range fs {
		if on {
			out = append(out, f)
		}
	}
	return out
}

// Clone copies the set.
func (fs Flags) Clone() Flags {
	out := make(Flags, len(fs))
	for k, v := range fs {
		out[k] = v
	}
	return out
}

// NewFlags makes a set from a list.
func NewFlags(list ...Flag) Flags {
	fs := make(Flags, len(list))
	for _, f := range list {
		fs[f] = true
	}
	return fs
}

// Address is one mailbox address.
type Address struct {
	Name  string
	Email string
}

// String formats the address for a header line.
func (a Address) String() string {
	if a.Name == "" {
		if a.Email == "" {
			return ""
		}
		// net/mail quotes a local part that needs it ("a b"@x).
		s := (&mail.Address{Address: a.Email}).String()
		return strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">")
	}
	if strings.ContainsFunc(a.Name, func(r rune) bool { return r < 0x20 || r >= 0x7f }) {
		// net/mail writes Q words with "," "\" and quotes as they are
		// (RFC 2047 5(3) forbids them in a name): a reader then splits
		// the list there. B words have no such characters.
		return mime.BEncoding.Encode("utf-8", a.Name) + " " + (&mail.Address{Address: a.Email}).String()
	}
	return (&mail.Address{Name: a.Name, Address: a.Email}).String()
}

// Display is the short human form: the name, else the address.
func (a Address) Display() string {
	if a.Name != "" {
		return a.Name
	}
	return a.Email
}

// DisplayString formats the address for people, without MIME encoding.
func (a Address) DisplayString() string {
	switch {
	case a.Name == "":
		return a.Email
	case a.Email == "":
		return a.Name
	case strings.ContainsAny(a.Name, `,;:"<>()[]@\`) || strings.Contains(a.Name, "=?"):
		// Quoted, so ParseList reads it back as typed ("=?" would be
		// decoded outside quotes).
		return QuoteName(a.Name) + " <" + a.Email + ">"
	}
	return a.Name + " <" + a.Email + ">"
}

// QuoteName makes a name an RFC 5322 quoted string: backslash and quote
// are escaped.
func QuoteName(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

// FormatDisplay joins addresses for showing and editing.
func FormatDisplay(list []Address) string {
	parts := make([]string, len(list))
	for i, a := range list {
		parts[i] = a.DisplayString()
	}
	return strings.Join(parts, ", ")
}

// FormatList joins addresses for a header line.
func FormatList(list []Address) string {
	parts := make([]string, len(list))
	for i, a := range list {
		parts[i] = a.String()
	}
	return strings.Join(parts, ", ")
}

// ParseList parses a comma separated address list. Bare words that are not
// addresses are returned as names with an empty Email, so the caller can
// expand them as address book nicknames.
func ParseList(s string) ([]Address, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if list, err := mail.ParseAddressList(s); err == nil {
		out := make([]Address, len(list))
		for i, a := range list {
			out[i] = Address{Name: a.Name, Email: a.Address}
		}
		return out, nil
	}
	// Fall back: split on commas, parse each piece on its own.
	var out []Address
	for _, part := range SplitList(s) {
		a, err := mail.ParseAddress(part)
		if err != nil {
			if !strings.Contains(part, "@") {
				out = append(out, Address{Name: part})
				continue
			}
			return nil, fmt.Errorf("bad address %q: %w", part, err)
		}
		out = append(out, Address{Name: a.Name, Email: a.Address})
	}
	return out, nil
}

// SplitList splits an address list on commas that are outside quotes,
// comments and angle brackets. A backslash escapes the next character in
// quotes and comments.
func SplitList(s string) []string {
	var out []string
	var b strings.Builder
	quote, esc := false, false
	angle, paren := 0, 0
	for _, r := range s {
		switch {
		case esc:
			esc = false
		case r == '\\' && (quote || paren > 0):
			esc = true
		case r == '"' && paren == 0:
			quote = !quote
		case quote:
		case r == '(':
			paren++
		case r == ')' && paren > 0:
			paren--
		case paren > 0:
		case r == '<':
			angle++
		case r == '>' && angle > 0:
			angle--
		case r == ',' && angle == 0:
			if t := strings.TrimSpace(b.String()); t != "" {
				out = append(out, t)
			}
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	if t := strings.TrimSpace(b.String()); t != "" {
		out = append(out, t)
	}
	return out
}

// Envelope is the summary of a message shown in the index.
type Envelope struct {
	UID        UID
	Date       time.Time
	Subject    string
	From       []Address
	To         []Address
	Cc         []Address
	ReplyTo    []Address
	MessageID  string
	InReplyTo  string
	Flags      Flags
	Size       int64
	Attachment bool // has at least one attachment
}

// FromDisplay returns the first sender for the index.
func (e *Envelope) FromDisplay() string {
	if e == nil || len(e.From) == 0 {
		return ""
	}
	return e.From[0].Display()
}

// Message is a full message: its envelope and its raw RFC 5322 bytes.
type Message struct {
	Envelope *Envelope
	Raw      []byte
}

// Folder is one mailbox in a store.
type Folder struct {
	Name     string // full name, used to address the folder
	Delim    string // hierarchy delimiter, "" when flat
	NoSelect bool   // a container only, no messages
	Role     Role   // special use, if known
	RoleSure bool   // the server said the role (SPECIAL-USE); else a guess from the name
	Messages int    // -1 when unknown
	Unseen   int    // -1 when unknown
	UIDNext  uint32 // the UID the next new message gets; 0 when unknown
}

// Leaf is the last part of the folder name.
func (f Folder) Leaf() string {
	if f.Delim == "" {
		return f.Name
	}
	if i := strings.LastIndex(f.Name, f.Delim); i >= 0 {
		return f.Name[i+len(f.Delim):]
	}
	return f.Name
}

// Depth is the nesting level of the folder.
func (f Folder) Depth() int {
	if f.Delim == "" {
		return 0
	}
	return strings.Count(f.Name, f.Delim)
}

// Role is a special-use folder role.
type Role string

const (
	RoleNone    Role = ""
	RoleInbox   Role = "inbox"
	RoleSent    Role = "sent"
	RoleDrafts  Role = "drafts"
	RoleTrash   Role = "trash"
	RoleJunk    Role = "junk"
	RoleArchive Role = "archive"
	RoleAll     Role = "all"
	RoleFlagged Role = "flagged"
)

// FolderState is what a store returns when a folder is opened: every UID in
// arrival order, so the index can page envelopes in lazily.
type FolderState struct {
	Name        string
	UIDs        []UID
	Flags       map[UID]Flags // may be partial or nil
	UIDValidity uint32
	ReadOnly    bool
}

// Count is the number of messages.
func (s *FolderState) Count() int {
	if s == nil {
		return 0
	}
	return len(s.UIDs)
}

// roleNames are folder names that clients and servers commonly use for
// each role, also in other languages (the names Thunderbird, Outlook,
// Apple Mail and the big providers make). Lower case.
var roleNames = map[Role][]string{
	RoleSent: {"sent", "sent items", "sent mail", "sent messages", "sent-mail", "sent-items", "outbox sent",
		"gesendet", "gesendete objekte", "gesendete elemente", "envoyés", "éléments envoyés", "enviados", "elementos enviados",
		"inviata", "posta inviata", "verzonden", "verzonden items", "wysłane", "elementy wysłane", "skickat", "skickade objekt",
		"отправленные", "送信済み", "已发送"},
	RoleDrafts: {"drafts", "draft", "entwürfe", "brouillons", "borradores", "bozze", "concepten", "kopie robocze", "utkast",
		"черновики", "下書き", "草稿"},
	RoleTrash: {"trash", "deleted items", "deleted messages", "deleted", "bin", "papierkorb", "gelöschte objekte",
		"gelöschte elemente", "corbeille", "éléments supprimés", "papelera", "elementos eliminados", "cestino",
		"posta eliminata", "prullenbak", "verwijderde items", "kosz", "elementy usunięte", "papperskorgen",
		"borttagna objekt", "корзина", "удаленные", "ゴミ箱", "已删除"},
	RoleJunk: {"junk", "spam", "junk e-mail", "junk email", "junk mail", "bulk mail", "bulk", "spamverdacht",
		"courrier indésirable", "indésirables", "correo no deseado", "posta indesiderata", "ongewenste e-mail",
		"wiadomości-śmieci", "skräppost", "спам", "迷惑メール", "垃圾邮件"},
	RoleArchive: {"archive", "archives", "archiv", "archivio", "archivo", "archief", "archiwum", "arkiv", "архив", "アーカイブ", "存档"},
}

// GuessRole guesses a folder's role from the last part of its name.
func GuessRole(leaf string) Role {
	l := strings.ToLower(strings.TrimSpace(leaf))
	for r, names := range roleNames {
		for _, n := range names {
			if l == n {
				return r
			}
		}
	}
	return RoleNone
}
