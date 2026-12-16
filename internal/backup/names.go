package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Names of accounts and folders come from the config and from the server:
// any bytes. The names of the files in a backup must work on every file
// system (Linux, macOS, Windows, FAT, exFAT, a network share) and must
// never leave the backup folder. So a name is encoded: a character that
// is not safe becomes %XX, as in a URL.

const (
	// maxComponent is the longest encoded name of one directory level.
	maxComponent = 100
	// maxRelPath is the longest path of a folder inside its account.
	maxRelPath = 200
	// hashLen is the length of the hash that keeps a cut name unique.
	hashLen = 12
)

// badRune stands for bytes of a name that are not UTF-8, where a name is
// written as text (JSON).
const badRune = "\uFFFD"

// unsafeRunes cannot be in a file name on Windows; % is the escape itself.
const unsafeRunes = `<>:"/\|?*%`

func escapeByte(b *strings.Builder, c byte) { fmt.Fprintf(b, "%%%02X", c) }

func escapeRune(b *strings.Builder, r rune) {
	var buf [utf8.UTFMax]byte
	n := utf8.EncodeRune(buf[:], r)
	for _, c := range buf[:n] {
		escapeByte(b, c)
	}
}

// reserved tells whether Windows takes the name as a device (CON, NUL,
// COM1...), with any extension.
func reserved(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
		return true
	}
	if len(base) >= 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		switch base[3:] {
		case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

// encodeComponent makes one directory level from a name. The result is
// valid UTF-8 in NFC, has only characters every file system takes, is not
// empty, not "." or "..", does not start with a dot, does not end with a
// dot or a space, is no Windows device name, and is at most maxComponent
// bytes. Two names that differ give two results, but for the cut of a
// long name, where a hash of the name keeps them apart.
func encodeComponent(name string) string {
	// No name at all is "_", so the name "_" itself is written with an
	// escape: every name has its own result.
	switch name {
	case "":
		return "_"
	case "_":
		return "%5F"
	}
	// NFC first: macOS takes two spellings of one letter as one name.
	name = nfc(name)
	// Each step of the result, so a long name is cut between two.
	var parts []string
	add := func(s string) { parts = append(parts, s) }
	rest := name
	for len(rest) > 0 {
		r, size := utf8.DecodeRuneInString(rest)
		var b strings.Builder
		switch {
		case r == utf8.RuneError && size <= 1:
			escapeByte(&b, rest[0])
		case r < 0x20 || r == 0x7f || strings.ContainsRune(unsafeRunes, r):
			escapeRune(&b, r)
		case r > 0x7f && (!unicode.IsPrint(r) || r == utf8.RuneError):
			escapeRune(&b, r)
		default:
			b.WriteRune(r)
		}
		add(b.String())
		rest = rest[size:]
	}
	// The ends: no dot at the start (a hidden file, "." and ".."), no dot
	// or space at the end (Windows drops them), no space at the start.
	esc := func(s string) string {
		var b strings.Builder
		escapeByte(&b, s[0])
		return b.String()
	}
	if first := parts[0]; first == "." || first == " " {
		parts[0] = esc(first)
	}
	if last := parts[len(parts)-1]; last == "." || last == " " {
		parts[len(parts)-1] = esc(last)
	}
	if reserved(strings.Join(parts, "")) {
		parts[0] = esc(parts[0])
	}
	// A mark that joins the character before it (a ring, an accent) must
	// not follow an escape: there that character is a hex digit, and
	// "%2A" with a ring would read as "%2" and an A with a ring.
	for i := 1; i < len(parts); i++ {
		if parts[i-1][0] == '%' && parts[i][0] != '%' && !norm.NFC.PropertiesString(parts[i]).BoundaryBefore() {
			var b strings.Builder
			r, _ := utf8.DecodeRuneInString(parts[i])
			escapeRune(&b, r)
			parts[i] = b.String()
		}
	}
	out := strings.Join(parts, "")
	if !norm.NFC.IsNormalString(out) {
		// Not seen in tests: then every character that is not ASCII
		// is written as an escape.
		for i, p := range parts {
			if p[0] != '%' && p[0] >= 0x80 {
				var b strings.Builder
				r, _ := utf8.DecodeRuneInString(p)
				escapeRune(&b, r)
				parts[i] = b.String()
			}
		}
		out = strings.Join(parts, "")
	}
	if len(out) <= maxComponent {
		return out
	}
	// Too long: the start of the name and a hash of all of it.
	var b strings.Builder
	for _, p := range parts {
		if b.Len()+len(p) > maxComponent-hashLen-1 {
			break
		}
		b.WriteString(p)
	}
	return b.String() + "~" + nameHash(name, hashLen)
}

// nfc puts the text of s in NFC. Bytes that are no UTF-8 stay as they
// are, and the text between them is done part by part.
func nfc(s string) string {
	if utf8.ValidString(s) {
		return norm.NFC.String(s)
	}
	var b strings.Builder
	for len(s) > 0 {
		n := 0
		for n < len(s) {
			r, size := utf8.DecodeRuneInString(s[n:])
			if r == utf8.RuneError && size <= 1 {
				break
			}
			n += size
		}
		b.WriteString(norm.NFC.String(s[:n]))
		if n < len(s) {
			b.WriteByte(s[n])
			n++
		}
		s = s[n:]
	}
	return b.String()
}

func nameHash(s string, n int) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:n]
}

// escapeSuffix hides the dot of an ending that the backup uses itself
// (".eml", ".mbox"), so a folder is never taken for a message file or for
// the mailbox of another folder.
func escapeSuffix(comp, suffix string) string {
	if suffix == "" || len(comp) < len(suffix) {
		return comp
	}
	i := len(comp) - len(suffix)
	if !strings.EqualFold(comp[i:], suffix) {
		return comp
	}
	return comp[:i] + "%2E" + comp[i+1:]
}

// folderPath is the place of a mail folder inside its account: one
// directory level for each level of the folder, joined with "/". suffix
// is the ending of a mailbox in this format (".mbox"), "" when the
// mailbox is the directory itself (eml). n > 1 gives the n-th other name
// for a folder whose first name is taken.
func folderPath(name, delim, suffix string, n int) string {
	levels := []string{name}
	if delim != "" {
		levels = strings.Split(name, delim)
	}
	hide := suffix
	if hide == "" {
		hide = emlSuffix
	}
	comps := make([]string, len(levels))
	for i, l := range levels {
		comps[i] = escapeSuffix(encodeComponent(l), hide)
	}
	p := strings.Join(comps, "/")
	if len(p) > maxRelPath-len(suffix)-8 {
		// Too deep or too long: one level with a hash of the name.
		first := comps[0]
		if len(first) > 40 {
			first = escapeSuffix(encodeComponent(firstBytes(levels[0], 20)), hide)
		}
		p = first + "~" + nameHash(name, 2*hashLen)
	}
	if n > 1 {
		p += fmt.Sprintf("~%d", n)
	}
	return p + suffix
}

// firstBytes cuts s to at most n bytes, at a rune border.
func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

var folder = cases.Fold()

// foldKey is equal for two paths that a file system which ignores case
// and Unicode spelling takes as one (macOS, Windows).
func foldKey(p string) string {
	return folder.String(norm.NFC.String(p))
}

// validComponent tells whether c is safe as one directory level: what
// encodeComponent can give. Paths read from a state file are checked with
// it before they are used.
func validComponent(c string) bool {
	if c == "" || len(c) > 255 || !utf8.ValidString(c) || c == "." || c == ".." {
		return false
	}
	if c[0] == '.' || c[0] == ' ' || c[len(c)-1] == '.' || c[len(c)-1] == ' ' {
		return false
	}
	for i, r := range c {
		switch {
		case r < 0x20 || r == 0x7f:
			return false
		case r == '%':
			if i+2 >= len(c) || !isHex(c[i+1]) || !isHex(c[i+2]) {
				return false
			}
		case strings.ContainsRune(unsafeRunes, r):
			return false
		case r > 0x7f && !unicode.IsPrint(r):
			return false
		}
	}
	return !reserved(c)
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'F'
}

// validRel tells whether p is a safe path inside the backup: levels that
// are all valid, joined with "/".
func validRel(p string) bool {
	if p == "" || len(p) > 4*maxRelPath {
		return false
	}
	for _, c := range strings.Split(p, "/") {
		if !validComponent(c) {
			return false
		}
	}
	return true
}

const emlSuffix = ".eml"

// emlName is the file name of a message in the eml format: the date, the
// subject and the start of the message's hash, so the files sort by date
// and a person can find a message. n > 1 is for one more copy of the same
// name.
func emlName(date time.Time, subject, id string, n int) string {
	stamp := "00000000-000000"
	if y := date.UTC().Year(); y >= 1970 && y <= 2999 {
		stamp = date.UTC().Format("20060102-150405")
	}
	var b strings.Builder
	dash := true // no dash at the start
	for _, r := range norm.NFC.String(strings.ToValidUTF8(subject, "")) {
		if b.Len() >= 48 {
			break
		}
		if (unicode.IsLetter(r) || unicode.IsDigit(r)) && r != utf8.RuneError {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" {
		slug = "no-subject"
	}
	if len(id) > 8 {
		id = id[:8]
	}
	name := stamp + "_" + slug + "_" + id
	if n > 1 {
		name += fmt.Sprintf("-%d", n)
	}
	return name + emlSuffix
}

// validEmlName tells whether name can be a message file of the backup.
func validEmlName(name string) bool {
	return validComponent(name) && len(name) > len(emlSuffix) && strings.HasSuffix(name, emlSuffix)
}
