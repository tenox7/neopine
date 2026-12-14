package local

import (
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// c-client (Pine's mail library) system flag bits, as MBX, Tenex, MTX, MX
// and MIX store them.
const (
	FSeen     = 0x1
	FDeleted  = 0x2
	FFlagged  = 0x4
	FAnswered = 0x8
	FOld      = 0x10
	FDraft    = 0x20
	FExpunged = 0x8000 // MBX: the message is gone, its bytes not yet reclaimed
)

// SysFlags turns flags into c-client system flag bits.
func SysFlags(fs mail.Flags) uint {
	var b uint
	if fs.Has(mail.FlagSeen) {
		b |= FSeen
	}
	if fs.Has(mail.FlagDeleted) {
		b |= FDeleted
	}
	if fs.Has(mail.FlagFlagged) {
		b |= FFlagged
	}
	if fs.Has(mail.FlagAnswered) {
		b |= FAnswered
	}
	if fs.Has(mail.FlagDraft) {
		b |= FDraft
	}
	return b
}

// FromSysFlags turns c-client system flag bits into flags.
func FromSysFlags(b uint) mail.Flags {
	fs := mail.Flags{}
	if b&FSeen != 0 {
		fs[mail.FlagSeen] = true
	}
	if b&FDeleted != 0 {
		fs[mail.FlagDeleted] = true
	}
	if b&FFlagged != 0 {
		fs[mail.FlagFlagged] = true
	}
	if b&FAnswered != 0 {
		fs[mail.FlagAnswered] = true
	}
	if b&FDraft != 0 {
		fs[mail.FlagDraft] = true
	}
	return fs
}

// IsSystem tells whether a flag is one of the IMAP system flags (the
// others are keywords).
func IsSystem(f mail.Flag) bool {
	switch f {
	case mail.FlagSeen, mail.FlagDeleted, mail.FlagFlagged, mail.FlagAnswered, mail.FlagDraft:
		return true
	}
	return false
}

// UserFlags turns the keywords of fs into c-client user flag bits: bit i
// is keywords[i]. A keyword not in the list is added to it when there is
// room (c-client has 30); else it is lost.
func UserFlags(fs mail.Flags, keywords *[]string) uint32 {
	var b uint32
	for f, on := range fs {
		if !on || IsSystem(f) || f == `\Recent` {
			continue
		}
		i := indexOf(*keywords, string(f))
		if i < 0 && len(*keywords) < 30 {
			*keywords = append(*keywords, string(f))
			i = len(*keywords) - 1
		}
		if i >= 0 {
			b |= 1 << uint(i)
		}
	}
	return b
}

// AddUserFlags adds to fs the keywords whose bits are set in b.
func AddUserFlags(fs mail.Flags, b uint32, keywords []string) {
	for i, k := range keywords {
		if i < 32 && b&(1<<uint(i)) != 0 && k != "" {
			fs[mail.Flag(k)] = true
		}
	}
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if strings.EqualFold(v, s) {
			return i
		}
	}
	return -1
}

// c-client internal date, as in MBX, Tenex and MTX: " 2-Dec-1992 05:53:22 -0700".
const cclientDate = "_2-Jan-2006 15:04:05 -0700"

// FormatDate writes a c-client internal date.
func FormatDate(t time.Time) string { return t.Format(cclientDate) }

// ParseDate reads a c-client internal date.
func ParseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	t, err := time.Parse(cclientDate, s)
	if err != nil {
		t, err = time.Parse("2-Jan-2006 15:04:05 -0700", s)
	}
	return t, err
}
