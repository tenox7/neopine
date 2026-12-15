package addrbook

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// The tests use files in t.TempDir() only, never ~/.addressbook.

var bookSeeds = []string{
	"",
	"ada\tLovelace, Ada\tada@example.com\tfcc\tcomment\n",
	"team\tThe Team\t(a@x, \"Doe, J\" <j@x>,b@y)\t\t\r\n   continued comment\n",
	"#DELETED-old\tOld\to@x\n\t\t\t\t\n\n",
	" leading continuation first\nx\ty\tz\n",
	"nick\tname\t(unclosed@x\n(\t)\t()\t(,)\n",
	"\xff\xfe latin1 Jos\xe9\tJos\xe9\tj@x\n",
	"a\tb\n\tc\td\te\tf\tg\th\n",
	strings.Repeat("x", 70000) + "\tlong\tl@x\n",
}

func FuzzLoad(f *testing.F) {
	for _, s := range bookSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "addressbook")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		b, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		for _, e := range b.Entries {
			_ = e.Address()
			_ = b.Expand(e.Nick + ", " + e.FullName)
			_ = b.Complete(e.Nick)
			_ = b.Lookup(e.Nick)
		}
		_ = b.Expand(string(data))
		_ = b.Complete(string(data))
		// Save, then Load gives the same book back.
		if err := b.Save(); err != nil {
			t.Fatalf("Save: %v", err)
		}
		b2, err := Load(path)
		if err != nil {
			t.Fatalf("Load after Save: %v", err)
		}
		if !reflect.DeepEqual(norm(b.Entries), norm(b2.Entries)) {
			t.Fatalf("Save/Load changed the book:\n%q\n%q", norm(b.Entries), norm(b2.Entries))
		}
	})
}

// norm is what Save keeps of an entry: no tabs or line breaks, no space
// before the nickname, no empty list members.
func norm(es []*Entry) []Entry {
	clean := func(s string) string { return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s) }
	var out []Entry
	for _, e := range es {
		n := Entry{Nick: strings.TrimLeft(clean(e.Nick), " "), FullName: clean(e.FullName), Fcc: clean(e.Fcc), Comment: clean(e.Comment)}
		for _, a := range e.Addrs {
			if a = strings.TrimSpace(clean(a)); a != "" {
				n.Addrs = append(n.Addrs, a)
			}
		}
		out = append(out, n)
	}
	// Load sorts; a trimmed nickname may sort in another place.
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].FullName+out[i].Nick) < strings.ToLower(out[j].FullName+out[j].Nick)
	})
	return out
}

// fuzzEmail makes a valid address from any string.
func fuzzEmail(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("+-_", r) {
			b.WriteRune(r)
		}
	}
	return "u" + b.String() + "@example.com"
}

func FuzzRoundTrip(f *testing.F) {
	f.Add("ada", "Lovelace, Ada", "Ada L", "fcc", "comment")
	f.Add(" bob", "Doe, \"J\" \\ x", "Zażółć, Jan", "", "tab\there\nnewline\rcr")
	f.Add("日本", "=?utf-8?q?x?=", "a(b)c", "(f)", "#DELETED")
	f.Fuzz(func(t *testing.T, nick, full, name2, fcc, comment string) {
		path := filepath.Join(t.TempDir(), "sub", "addressbook")
		b, _ := Load(path)
		one := &Entry{Nick: nick, FullName: full, Addrs: []string{fuzzEmail(nick)}, Fcc: fcc, Comment: comment}
		// A list as the composer writes it: names quoted as needed.
		m2 := mail.Address{Name: strings.Map(dropCtl, name2), Email: fuzzEmail(name2)}
		list := &Entry{Nick: nick + "-list", FullName: full, Addrs: []string{fuzzEmail(full), m2.DisplayString()}}
		b.Add(one)
		b.Add(list)
		if err := b.Save(); err != nil {
			t.Fatal(err)
		}
		b2, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		want := norm(b.Entries)
		if strings.HasPrefix(strings.TrimLeft(one.Nick, " \t\n\r"), "#DELETED") || strings.TrimSpace(strings.Join([]string{nick, full, fcc, comment}, "")) == "" {
			return // Pine's deleted mark; an empty line
		}
		if got := norm(b2.Entries); !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip:\ngot  %q\nwant %q", got, want)
		}
		// The address of an entry reads back as the same addresses.
		for _, e := range b2.Entries {
			got, err := mail.ParseList(e.Address())
			if err != nil {
				t.Fatalf("Address %q: %v", e.Address(), err)
			}
			if len(got) != len(e.Addrs) {
				t.Fatalf("Address %q: %d addresses, want %d", e.Address(), len(got), len(e.Addrs))
			}
		}
		if e := b2.Lookup(one.Nick); e == nil && strings.TrimSpace(one.Nick) == one.Nick && one.Nick != "" && !strings.ContainsAny(one.Nick, "\t\n\r") {
			t.Fatalf("Lookup(%q) = nil", one.Nick)
		}
	})
}

func dropCtl(r rune) rune {
	if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 || r == 0xfffd {
		return -1
	}
	return r
}
