package backup

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// hostileNames are names a server or a config can give: path tricks,
// names Windows cannot take, bytes that are no text, names that are one
// name on macOS.
var hostileNames = []string{
	"", ".", "..", "...", "../..", "../../etc/passwd", "/etc/passwd", "/", "//", "a/../b", "./a", "a/./b", "a//b", "/a", "a/",
	`\`, `..\..\x`, `C:\Windows`, "C:", "a:b", "~", "~root", "~/x", "$HOME", "`id`", "$(id)", "a;b", "a|b", "a&b", "-rf", "--help",
	"CON", "con", "Con.txt", "PRN", "AUX", "NUL", "nul.eml", "COM1", "com9.x", "LPT1", "LPT0", "COM\u00b9", "CONIN$", "CLOCK$", "COM10", "CONSOLE",
	" ", "  ", " a", "a ", "a.", "a..", ".a", "..a", ". .", "a. ", ".eml", "x.eml", "x.EML", "x.mbox", "x.MBox", ".neopine-backup", ".neopine-x.tmp",
	"\x00", "a\x00b", "\x01\x02", "\x7f", "\x1b[31m", "a\nb", "a\rb", "a\tb", "\u0085", "\u00a0", "\u200b", "\u202e", "\ufeff", "\ufffd", "\ufffe", "\U000e0001",
	"\xff", "\xfe\xff", "a\xc3", "\xc3\x28", "\xed\xa0\x80", "\xf4\x90\x80\x80",
	"e\u0301", "\u00e9", "\u212b", "\u00c5", "A\u030a", "\ufb01", "fi", "Stra\u00dfe", "STRASSE", "I", "\u0131", "\u0130", "i",
	"%", "%41", "%2E%2E", "%00", "a%", "%zz", "100%", "tilde~", "a~2", "a~10",
	"INBOX", "inbox", "Inbox", "[Gmail]/All Mail", "[Gmail]/Sent Mail", "INBOX.Sent", "Lists/go", "Zażółć", "漢字", "😀", "👩‍👩‍👧",
	strings.Repeat("a", 99), strings.Repeat("a", 100), strings.Repeat("a", 101), strings.Repeat("a", 255), strings.Repeat("a", 256), strings.Repeat("a", 5000),
	strings.Repeat("\u00e9", 300), strings.Repeat("😀", 100), strings.Repeat("%", 200), strings.Repeat(".", 200), strings.Repeat("a/", 500), strings.Repeat("/", 300),
	strings.Repeat("\xff", 300), strings.Repeat("e\u0301", 200),
}

// checkComponent fails when c is not a name every file system takes.
func checkComponent(t testing.TB, from, c string) {
	t.Helper()
	switch {
	case c == "" || c == "." || c == "..":
		t.Fatalf("%q -> %q: empty or a dot name", from, c)
	case len(c) > maxComponent:
		t.Fatalf("%q -> %q: %d bytes", from, c, len(c))
	case !utf8.ValidString(c):
		t.Fatalf("%q -> %q: not UTF-8", from, c)
	case !norm.NFC.IsNormalString(c):
		t.Fatalf("%q -> %q: not NFC", from, c)
	case strings.HasPrefix(c, ".") || strings.HasPrefix(c, " ") || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " "):
		t.Fatalf("%q -> %q: a dot or a space at an end", from, c)
	case strings.ContainsAny(c, "<>:\"/\\|?*"):
		t.Fatalf("%q -> %q: a character Windows does not take", from, c)
	case reserved(c):
		t.Fatalf("%q -> %q: a Windows device name", from, c)
	case !validComponent(c):
		t.Fatalf("%q -> %q: validComponent says no", from, c)
	}
	for i, r := range c {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			t.Fatalf("%q -> %q: control character at %d", from, c, i)
		}
		if r == '%' && (i+2 >= len(c) || !isHex(c[i+1]) || !isHex(c[i+2])) {
			t.Fatalf("%q -> %q: a %% that is no escape", from, c)
		}
	}
}

func TestEncodeComponent(t *testing.T) {
	for in, want := range map[string]string{
		"INBOX": "INBOX", "Sent Mail": "Sent Mail", "Zażółć": "Zażółć", "漢字": "漢字",
		"": "_", "_": "%5F", "__": "__", ".": "%2E", "..": "%2E%2E", ".hidden": "%2Ehidden", "a.": "a%2E", " a ": "%20a%20",
		"a/b": "a%2Fb", `a\b`: "a%5Cb", "a:b": "a%3Ab", "100%": "100%25", "a\x00b": "a%00b", "\xff": "%FF",
		"CON": "%43ON", "nul.txt": "%6Eul.txt", "COM1": "%43OM1", "CONSOLE": "CONSOLE",
		"e\u0301": "\u00e9", "\u202e": "%E2%80%AE",
	} {
		if got := encodeComponent(in); got != want {
			t.Errorf("encodeComponent(%q) = %q, want %q", in, got, want)
		}
	}
	seen := map[string]string{}
	for _, name := range hostileNames {
		c := encodeComponent(name)
		checkComponent(t, name, c)
		if c != encodeComponent(name) {
			t.Fatalf("%q: not the same twice", name)
		}
		// Two names give two results, but for two spellings of one text.
		if other, ok := seen[c]; ok && norm.NFC.String(other) != norm.NFC.String(name) {
			t.Fatalf("%q and %q both give %q", other, name, c)
		}
		seen[c] = name
	}
}

// checkPath fails when p is not a safe path inside an account.
func checkPath(t testing.TB, from, p, suffix string) {
	t.Helper()
	if len(p) > maxRelPath {
		t.Fatalf("%q -> %q: %d bytes", from, p, len(p))
	}
	if !validRel(p) {
		t.Fatalf("%q -> %q: validRel says no", from, p)
	}
	comps := strings.Split(p, "/")
	for i, c := range comps {
		if i == len(comps)-1 {
			if !strings.HasSuffix(c, suffix) {
				t.Fatalf("%q -> %q: no %q at the end", from, p, suffix)
			}
			c = strings.TrimSuffix(c, suffix)
			if c == "" {
				t.Fatalf("%q -> %q: only the suffix", from, p)
			}
		}
		if len(c) > maxComponent+12 {
			t.Fatalf("%q -> %q: level of %d bytes", from, p, len(c))
		}
		// A directory level never looks like a mailbox or a message file.
		hide := suffix
		if hide == "" {
			hide = emlSuffix
		}
		for _, s := range []string{hide} {
			if i < len(comps)-1 && len(c) >= len(s) && strings.EqualFold(c[len(c)-len(s):], s) {
				t.Fatalf("%q -> %q: the directory %q ends in %q", from, p, c, s)
			}
		}
	}
	if suffix == "" && strings.HasSuffix(strings.ToLower(p), emlSuffix) {
		t.Fatalf("%q -> %q: a folder that looks like a message file", from, p)
	}
}

func TestFolderPath(t *testing.T) {
	for _, c := range []struct{ name, delim, suffix, want string }{
		{"INBOX", "/", "", "INBOX"},
		{"INBOX", "/", ".mbox", "INBOX.mbox"},
		{"Lists/go", "/", ".mbox", "Lists/go.mbox"},
		{"Lists/go", "", ".mbox", "Lists%2Fgo.mbox"},
		{"INBOX.Sent.2026", ".", "", "INBOX/Sent/2026"},
		{"../../etc/passwd", "/", "", "%2E%2E/%2E%2E/etc/passwd"},
		{"/abs", "/", "", "_/abs"},
		{"a//b/", "/", ".mh", "a/_/b/_.mh"},
		{"x.eml", "/", "", "x%2Eeml"},
		{"x.EML/y", "/", "", "x%2EEML/y"},
		{"x.mbox/y.mbox", "/", ".mbox", "x%2Embox/y%2Embox.mbox"},
		{"x.mbox", "/", ".eml", "x.mbox.eml"},
		{"[Gmail]/All Mail", "/", "", "[Gmail]/All Mail"},
	} {
		if got := folderPath(c.name, c.delim, c.suffix, 1); got != c.want {
			t.Errorf("folderPath(%q, %q, %q) = %q, want %q", c.name, c.delim, c.suffix, got, c.want)
		}
	}
	if got := folderPath("INBOX", "/", ".mbox", 3); got != "INBOX~3.mbox" {
		t.Errorf("third name: %q", got)
	}
	for _, name := range hostileNames {
		for _, delim := range []string{"/", ".", "", "\\", "%", "ab"} {
			for _, suffix := range []string{"", ".mbox", ".maildir", ".mh"} {
				for _, n := range []int{1, 2, 999} {
					p := folderPath(name, delim, suffix, n)
					checkPath(t, name, p, suffix)
					if p != folderPath(name, delim, suffix, n) {
						t.Fatalf("%q: not the same twice", name)
					}
				}
			}
		}
	}
	// A long or deep name is cut, and stays apart from its neighbors.
	a := folderPath(strings.Repeat("d/", 150)+"one", "/", "", 1)
	b := folderPath(strings.Repeat("d/", 150)+"two", "/", "", 1)
	if a == b || len(a) > maxRelPath || strings.Contains(a, "/") {
		t.Errorf("long paths: %q %q", a, b)
	}
}

// TestFoldKey: names a file system takes as one have one key.
func TestFoldKey(t *testing.T) {
	for _, pair := range [][2]string{
		{"INBOX", "inbox"}, {"e\u0301", "\u00e9"}, {"\u212b", "\u00e5"}, {"Zażółć", "ZAŻÓŁĆ"}, {"Stra\u00dfe", "STRASSE"},
	} {
		if foldKey(pair[0]) != foldKey(pair[1]) {
			t.Errorf("%q and %q have two keys", pair[0], pair[1])
		}
	}
	if foldKey("a") == foldKey("b") || foldKey("a/b") == foldKey("a%2Fb") {
		t.Error("two names with one key")
	}
}

func TestValidRel(t *testing.T) {
	for _, p := range []string{"", "/", "/a", "a/", "a//b", ".", "..", "a/../b", "a/./b", ".a", "a/.b", "a\\b", "a:b", "a\x00", "CON", "a/nul.txt",
		"a ", " a", "a.", "a%", "a%4", "a%zz", "a%2f", "\xff", strings.Repeat("a", 256), strings.Repeat("a/", 500) + "a", "a\n", "a\u0085"} {
		if validRel(p) {
			t.Errorf("validRel(%q) = true", p)
		}
	}
	for _, p := range []string{"a", "a/b", "INBOX.mbox", "%2E%2E/x", "_/_", "Zażółć/漢字", "a b", "a%2Fb", "x~2.mh"} {
		if !validRel(p) {
			t.Errorf("validRel(%q) = false", p)
		}
	}
}

func TestEmlName(t *testing.T) {
	d := time.Date(2026, 12, 15, 9, 5, 7, 0, time.FixedZone("x", 3600))
	id := "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		date    time.Time
		subject string
		n       int
		want    string
	}{
		{d, "Hello, World!", 1, "20261215-080507_Hello-World_01234567.eml"},
		{d, "Hello", 2, "20261215-080507_Hello_01234567-2.eml"},
		{d, "", 1, "20261215-080507_no-subject_01234567.eml"},
		{d, "///...   ", 1, "20261215-080507_no-subject_01234567.eml"},
		{d, "Re: Zażółć gęślą jaźń (漢字)", 1, "20261215-080507_Re-Zażółć-gęślą-jaźń-漢字_01234567.eml"},
		{d, "../../etc/passwd", 1, "20261215-080507_etc-passwd_01234567.eml"},
		{d, "CON", 1, "20261215-080507_CON_01234567.eml"},
		{d, "a\x00b\nc\x1b[31m", 1, "20261215-080507_a-b-c-31m_01234567.eml"},
		{d, "\xff\xfebad", 1, "20261215-080507_bad_01234567.eml"},
		{time.Time{}, "x", 1, "00000000-000000_x_01234567.eml"},
		{time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC), "x", 1, "00000000-000000_x_01234567.eml"},
		{time.Date(12026, 1, 1, 0, 0, 0, 0, time.UTC), "x", 1, "00000000-000000_x_01234567.eml"},
		{d, strings.Repeat("long ", 100), 1, "20261215-080507_long-long-long-long-long-long-long-long-long-lon_01234567.eml"},
	} {
		got := emlName(c.date, c.subject, id, c.n)
		if got != c.want {
			t.Errorf("emlName(%q, %d) = %q, want %q", c.subject, c.n, got, c.want)
		}
	}
	for _, s := range hostileNames {
		for _, n := range []int{1, 2, 10000} {
			name := emlName(d, s, id, n)
			if !validEmlName(name) || len(name) > 120 || isTemp(name) {
				t.Fatalf("emlName(%q) = %q: not a good file name", s, name)
			}
			checkComponent(t, s, name)
		}
	}
	if validEmlName("x") || validEmlName(".eml") || validEmlName("a/b.eml") || validEmlName("../x.eml") || validEmlName(".x.eml") || validEmlName("x.eml ") {
		t.Error("validEmlName takes a bad name")
	}
}

func FuzzEncodeComponent(f *testing.F) {
	for _, n := range hostileNames {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, name string) {
		c := encodeComponent(name)
		checkComponent(t, name, c)
	})
}

// FuzzFolderPath: any folder name, any delimiter, gives a safe path. Two
// folders with two names get two paths, or the caller sees that the keys
// are the same and takes the next name.
func FuzzFolderPath(f *testing.F) {
	for i, n := range hostileNames {
		f.Add(n, "/", byte(i))
		f.Add(n, ".", byte(i))
	}
	f.Add("a.b/c", "", byte(0))
	suffixes := []string{"", ".mbox", ".mmdf", ".mbx", ".mtx", ".tenex", ".mh", ".mx", ".mix", ".maildir"}
	f.Fuzz(func(t *testing.T, name, delim string, which byte) {
		if len(name) > 1<<16 || len(delim) > 8 {
			return
		}
		suffix := suffixes[int(which)%len(suffixes)]
		n := int(which)/len(suffixes) + 1
		p := folderPath(name, delim, suffix, n)
		checkPath(t, name, p, suffix)
		if q := folderPath(name, delim, suffix, n+1); foldKey(q) == foldKey(p) {
			t.Fatalf("%q: names %d and %d are the same: %q", name, n, n+1, p)
		}
		_ = foldKey(p)
	})
}

func FuzzEmlName(f *testing.F) {
	for _, n := range hostileNames {
		f.Add(n, int64(1765706400), 1)
	}
	f.Add("x", int64(-1<<62), -5)
	f.Add("x", int64(1<<62), 1<<30)
	f.Fuzz(func(t *testing.T, subject string, unix int64, n int) {
		if len(subject) > 1<<16 {
			return
		}
		name := emlName(time.Unix(unix, 0), subject, "0123456789abcdef0123456789abcdef", n)
		if !validEmlName(name) || isTemp(name) || len(name) > 120 {
			t.Fatalf("emlName(%q, %d, %d) = %q", subject, unix, n, name)
		}
		checkComponent(t, subject, name)
	})
}

// FuzzValidRel: a path that passes is safe to use inside the backup.
func FuzzValidRel(f *testing.F) {
	for _, n := range hostileNames {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if !validRel(p) {
			return
		}
		if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, "\x00") || !utf8.ValidString(p) {
			t.Fatalf("validRel(%q)", p)
		}
		for _, c := range strings.Split(p, "/") {
			if c == "" || c == "." || c == ".." || c[0] == '.' || reserved(c) {
				t.Fatalf("validRel(%q): level %q", p, c)
			}
		}
	})
}
