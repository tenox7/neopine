package mail

import (
	"strings"
	"testing"
)

// fuzzEmail makes a valid address from any string: the fuzzer looks for
// bugs in names, not in address syntax.
func fuzzEmail(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("+-_", r) {
			b.WriteRune(r)
		}
	}
	return "u" + b.String() + "@example.com"
}

// fuzzName drops control characters: msg.Parse cleans names, and the
// composer cannot type them.
func fuzzName(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 || r == 0xfffd {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

func FuzzAddressList(f *testing.F) {
	for _, s := range []string{
		"", "a@b", "Ada <ada@example.com>, bob", `"Doe, John" <j@x>, b@y`, `"a\"b" <x@y>, c@d`,
		`x\ <a@b>`, "Zażółć 日本 <z@x>", "=?utf-8?q?enc?= <e@x>", "(comment, here) a@b", "<>", ",,,", `"`,
		"undisclosed-recipients:;", "a@b, \"unterminated, c@d", "John Q. Public <jqp@x>",
	} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, list, name string) {
		_, _ = ParseList(list)
		_ = SplitList(list)
		l, err := ParseList(list)
		if err == nil {
			_ = FormatList(l)
			_ = FormatDisplay(l)
		}
		name = fuzzName(name)
		a := Address{Name: name, Email: fuzzEmail(list)}
		want := Address{Name: strings.Join(strings.Fields(name), " "), Email: a.Email}
		// The composer shows FormatDisplay and reads it back with ParseList.
		for what, s := range map[string]string{"FormatDisplay": FormatDisplay([]Address{a, a}), "FormatList": FormatList([]Address{a, a})} {
			got, err := ParseList(s)
			if err != nil {
				t.Fatalf("%s %q: %v", what, s, err)
			}
			if len(got) != 2 {
				t.Fatalf("%s %q: %d addresses %q", what, s, len(got), got)
			}
			for _, g := range got {
				g.Name = strings.Join(strings.Fields(g.Name), " ")
				if g != want {
					t.Fatalf("%s %q: %q, want %q", what, s, g, want)
				}
			}
		}
		parts := SplitList(FormatDisplay([]Address{a, a}))
		if len(parts) != 2 {
			t.Fatalf("SplitList(%q) = %q", FormatDisplay([]Address{a, a}), parts)
		}
		_ = a.Display()
		_ = a.DisplayString()
		_ = GuessRole(name)
		fo := Folder{Name: list, Delim: name}
		_ = fo.Leaf()
		_ = fo.Depth()
	})
}
