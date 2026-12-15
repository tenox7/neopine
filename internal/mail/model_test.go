package mail

import (
	"reflect"
	"testing"
)

// DisplayString left a backslash raw: "x\" came back as "x", and a name
// ending in a backslash broke the list. SplitList split inside quotes
// after \" and inside comments.
func TestDisplayStringRoundTrip(t *testing.T) {
	for _, name := range []string{`x\ <a@b>`, `a\`, `"a\"b" <x@y>, c@d`, "=?utf-8?q?x?=", "Doe, John"} {
		a := Address{Name: name, Email: "u@example.com"}
		got, err := ParseList(FormatDisplay([]Address{a, a}))
		if err != nil || len(got) != 2 || got[0] != a || got[1] != a {
			t.Errorf("%q: %q, %v", name, got, err)
		}
	}
	for in, want := range map[string][]string{
		`"a\"b, c" <x@y>, d@e`:   {`"a\"b, c" <x@y>`, "d@e"},
		"x@y (Doe, John), d@e":   {"x@y (Doe, John)", "d@e"},
		`"a\\" <x@y>, "b" <z@w>`: {`"a\\" <x@y>`, `"b" <z@w>`},
	} {
		if got := SplitList(in); !reflect.DeepEqual(got, want) {
			t.Errorf("SplitList(%q) = %q, want %q", in, got, want)
		}
	}
}

// net/mail writes "\" raw in a Q word: the header did not parse back.
func TestStringNonASCIIBackslash(t *testing.T) {
	a := Address{Name: "Müller \\ x", Email: "m@x"}
	got, err := ParseList(FormatList([]Address{a}))
	if err != nil || len(got) != 1 || got[0] != a {
		t.Errorf("%q: %q, %v", FormatList([]Address{a}), got, err)
	}
	if s := (Address{Email: "a b@x"}).String(); s != `"a b"@x` {
		t.Errorf("String() = %q, want the local part quoted", s)
	}
}
