package msg

import (
	"strings"
	"testing"
	"time"
)

// joinParts puts the parts of each link of a line together again.
func joinParts(parts [][]LinkPart) map[int]string {
	out := map[int]string{}
	for _, line := range parts {
		for _, p := range line {
			out[p.N] += p.Text
		}
	}
	return out
}

func TestWrapLinks(t *testing.T) {
	long := "https://example.org/unsubscribe/" + strings.Repeat("ABCDEFGHIJ", 12)
	tests := []struct {
		name, line string
		width      int
		want       []string // the links, in order
		cut        []bool   // each link: on two lines or more
		lines      int      // 0 = any
	}{
		{"none", "no link here: a.b www x://", 40, nil, nil, 1},
		{"one", "see https://a.example/x now.", 40, []string{"https://a.example/x"}, []bool{false}, 1},
		{"www and mailto", "www.a.example or mailto:x@a.example!", 60, []string{"www.a.example", "mailto:x@a.example"}, []bool{false, false}, 1},
		{"long", "Unsubscribe: " + long, 40, []string{long}, []bool{true}, 0},
		{"long alone", long, 40, []string{long}, []bool{true}, 4},
		{"two, the second long", "a https://a.example/x b " + long + " c", 50, []string{"https://a.example/x", long}, []bool{false, true}, 0},
		{"quoted", "> > " + long + " and https://b.example/y", 40, []string{long, "https://b.example/y"}, []bool{true, false}, 0},
		{"deep quote", "> > > > > > > > " + long, 30, []string{long}, []bool{true}, 0},
		{"bold", "a " + StyleOpen(Bold) + long + StyleClose(Bold) + " b", 40, []string{long}, []bool{true}, 0},
		{"bold inside", "https://a.example/" + StyleOpen(Bold) + strings.Repeat("x", 60) + StyleClose(Bold) + "/end", 30,
			[]string{"https://a.example/" + strings.Repeat("x", 60) + "/end"}, []bool{true}, 0},
		{"narrow", "see " + long, 5, []string{long}, []bool{false}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, parts := WrapLinks(tc.line, tc.width)
			if tc.lines != 0 && len(lines) != tc.lines {
				t.Errorf("%d lines, want %d: %q", len(lines), tc.lines, lines)
			}
			if strings.Join(lines, "\x00") != strings.Join(WrapLine(tc.line, tc.width), "\x00") {
				t.Errorf("the lines are not those of WrapLine")
			}
			if tc.want == nil {
				if parts != nil {
					t.Errorf("parts %v, want none", parts)
				}
				return
			}
			if len(parts) != len(lines) {
				t.Fatalf("parts for %d lines, want %d", len(parts), len(lines))
			}
			got := joinParts(parts)
			if len(got) != len(tc.want) {
				t.Fatalf("%d links, want %d: %v", len(got), len(tc.want), got)
			}
			for i, line := range parts {
				shown := StripStyle(lines[i])
				for _, p := range line {
					if p.Text == "" || !strings.Contains(shown, p.Text) {
						t.Errorf("line %d %q does not show the part %q", i, shown, p.Text)
					}
					if p.N < 0 || p.N >= len(tc.want) {
						t.Fatalf("part with link number %d", p.N)
					}
					if p.URL != linkURL(tc.want[p.N]) {
						t.Errorf("part %q opens %q, want %q", p.Text, p.URL, linkURL(tc.want[p.N]))
					}
					if p.Cut != tc.cut[p.N] {
						t.Errorf("part %q: cut %v, want %v", p.Text, p.Cut, tc.cut[p.N])
					}
				}
			}
			for n, w := range tc.want {
				if got[n] != w {
					t.Errorf("link %d: the parts make %q, want %q", n, got[n], w)
				}
			}
		})
	}
}

// A quote prefix repeated on the next lines is not a part of the link.
func TestWrapLinksQuote(t *testing.T) {
	long := "https://example.org/" + strings.Repeat("abcdefghij", 10)
	lines, parts := WrapLinks("> "+long, 40)
	if len(lines) < 3 {
		t.Fatalf("lines %q", lines)
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, "> ") {
			t.Fatalf("line %d %q has no quote prefix", i, l)
		}
		if len(parts[i]) != 1 || parts[i][0].Text != l[2:] {
			t.Errorf("line %d %q: parts %v", i, l, parts[i])
		}
	}
}

// A long line of links costs time in proportion to its length.
func TestWrapLinksLong(t *testing.T) {
	line := strings.Repeat("https://a.example/"+strings.Repeat("x", 150)+" ", 20000) // 3.4 MB
	start := time.Now()
	lines, parts := WrapLinks(line, 79)
	if len(lines) < 40000 || len(parts) != len(lines) {
		t.Fatalf("%d lines, %d parts", len(lines), len(parts))
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("took %v", d)
	}
	t.Logf("%d lines in %v", len(lines), time.Since(start))
}

func FuzzWrapLinks(f *testing.F) {
	f.Add("see https://a.example/x now", 20)
	f.Add("> > www.a.example/"+strings.Repeat("y", 90)+" mailto:a@b.example", 30)
	f.Add("a \x01https://a.example/\x02"+strings.Repeat("z", 50)+"\x05 b  c", 16)
	f.Add("  >  https://ü.example/ż"+strings.Repeat("ó", 40), 12)
	f.Fuzz(func(t *testing.T, line string, width int) {
		if strings.ContainsAny(line, "\n\r") || width > 500 || len(line) > 4000 {
			return
		}
		lines, parts := WrapLinks(line, width)
		if parts == nil {
			return
		}
		if len(parts) != len(lines) {
			t.Fatalf("parts for %d lines, want %d", len(parts), len(lines))
		}
		whole := map[int]string{}
		for i, lp := range parts {
			shown := StripStyle(lines[i])
			for _, p := range lp {
				if p.Text == "" || !strings.Contains(shown, p.Text) {
					t.Fatalf("line %d %q does not show the part %q", i, shown, p.Text)
				}
				if w, ok := whole[p.N]; ok && w != p.URL {
					t.Fatalf("link %d has two URLs: %q and %q", p.N, w, p.URL)
				}
				whole[p.N] = p.URL
			}
		}
		for n, text := range joinParts(parts) {
			if linkURL(text) != whole[n] {
				t.Fatalf("the parts of link %d make %q, its URL is %q", n, text, whole[n])
			}
		}
	})
}
