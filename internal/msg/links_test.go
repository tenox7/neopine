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

// shortened runs ShortLinks and returns the text the screen shows and the
// URLs of the links it made.
func shortened(line string, keep int) (shown string, out string, urls []string) {
	out = ShortLinks(line, keep, func(u string) int {
		urls = append(urls, u)
		return len(urls)
	})
	return StripStyle(out), out, urls
}

func TestShortLinks(t *testing.T) {
	long := "https://git.example/someone/project/pull/31/changes/" + strings.Repeat("0123456789abcdef", 20)
	tests := []struct {
		name, line string
		keep       int
		want       string   // the text on the screen
		urls       []string // the links made
	}{
		{"none", "no link here: a.b www x://", 20, "no link here: a.b www x://", nil},
		{"short stays", "see https://a.example/in/the/body now.", 20, "see https://a.example/in/the/body now.", nil},
		{"site only", "see https://a.example now", 2, "see https://a.example now", nil},
		{"cut", "View it: " + long + " now", 20, "View it: https://git.example/someone/project/pul... now", []string{long}},
		{"keep 5", "<" + long + ">", 5, "<https://git.example/some...>", []string{long}},
		{"off", long, 0, long, nil},
		{"3 more stay", "https://a.example/1234567", 5, "https://a.example/1234567", nil},
		{"4 more go", "https://a.example/12345678", 5, "https://a.example/1234...", []string{"https://a.example/12345678"}},
		{"query", "https://a.example?token=" + strings.Repeat("Z", 40), 6, "https://a.example?token...", []string{"https://a.example?token=" + strings.Repeat("Z", 40)}},
		{"www", "go to www.a.example/a/long/way/down/the/site.", 6, "go to www.a.example/a/lon....", []string{"http://www.a.example/a/long/way/down/the/site"}},
		{"scheme later", "www.a.example/r?u=https://b.example/" + strings.Repeat("x", 30), 4, "www.a.example/r?u...", []string{"http://www.a.example/r?u=https://b.example/" + strings.Repeat("x", 30)}},
		{"upper", "HTTPS://A.EXAMPLE/" + strings.Repeat("Q", 30), 3, "HTTPS://A.EXAMPLE/QQ...", []string{"HTTPS://A.EXAMPLE/" + strings.Repeat("Q", 30)}},
		{"mailto", "mailto:someone@a.example", 3, "mailto:someone@a.example", nil},
		{"mailto query", "mailto:someone@a.example?subject=unsubscribe-0123456789", 8, "mailto:someone@a.example?subject...", []string{"mailto:someone@a.example?subject=unsubscribe-0123456789"}},
		{"two", "a " + long + " b " + long + "x c", 4, "a https://git.example/som... b https://git.example/som... c", []string{long, long + "x"}},
		{"quote", "> > " + long, 4, "> > https://git.example/som...", []string{long}},
		{"runes", "https://a.example/żółć/" + strings.Repeat("ą", 20), 6, "https://a.example/żółć/...", []string{"https://a.example/żółć/" + strings.Repeat("ą", 20)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown, out, urls := shortened(tt.line, tt.keep)
			if shown != tt.want {
				t.Errorf("shows %q, want %q", shown, tt.want)
			}
			if strings.Join(urls, " ") != strings.Join(tt.urls, " ") {
				t.Errorf("links %q, want %q", urls, tt.urls)
			}
			// Each link made is a run of its own, with the cut text.
			n := 0
			for _, r := range StyleRuns(out) {
				if r.Link == 0 {
					continue
				}
				n++
				if n > len(tt.urls) {
					break
				}
				if r.Link != n || !strings.HasSuffix(r.Text, linkMore) || !strings.HasPrefix(linkURL(tt.urls[n-1]), linkURL(strings.TrimSuffix(r.Text, linkMore))) {
					t.Errorf("link %d is the run %q of link %d, want the start of %q", n, r.Text, r.Link, tt.urls[n-1])
				}
			}
			if n != len(tt.urls) {
				t.Errorf("%d link runs, want %d: %q", n, len(tt.urls), out)
			}
		})
	}
}

// The text of a link the line has already (the text of an <a>) is cut and
// keeps its link. Style marks stay.
func TestShortLinksMarked(t *testing.T) {
	long := "https://a.example/" + strings.Repeat("path/", 20)
	line := "see " + LinkOpen(3) + long + " [-> b.example]" + LinkClose(3) + " and \x01" + long + "x\x02 end"
	shown, out, urls := shortened(line, 4)
	if want := "see https://a.example/pat... [-> b.example] and https://a.example/pat... end"; shown != want {
		t.Errorf("shows %q, want %q", shown, want)
	}
	if len(urls) != 1 || urls[0] != long+"x" {
		t.Errorf("links made: %q, want only the address that was no link", urls)
	}
	runs := StyleRuns(out)
	var got []string
	for _, r := range runs {
		got = append(got, r.Text+"|"+string(rune('0'+r.Link))+"|"+string(rune('0'+int(r.Style&Bold))))
	}
	want := []string{"see |0|0", "https://a.example/pat... [-> b.example]|3|0", " and |0|0", "https://a.example/pat...|1|1", " end|0|0"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("runs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// No number for a link: the address stays whole, and no mark is left open.
	none := ShortLinks("a "+long+" b", 4, func(string) int { return 0 })
	if none != "a "+long+" b" {
		t.Errorf("with no number: %q", none)
	}
}

func FuzzShortLinks(f *testing.F) {
	f.Add("see https://a.example/x/"+strings.Repeat("y", 50)+" now", 20)
	f.Add("> www.a.example/"+strings.Repeat("y", 90)+" mailto:a@b.example?subject="+strings.Repeat("s", 30), 3)
	f.Add("a \x01https://a.example/\x02"+strings.Repeat("z", 50)+"\x05 b \x0e\x11https://b.example/"+strings.Repeat("q", 40)+"\x0f c", 6)
	f.Add("  >  https://ü.example/ż"+strings.Repeat("ó", 40), 12)
	f.Fuzz(func(t *testing.T, line string, keep int) {
		if strings.ContainsAny(line, "\n\r") || len(line) > 4000 || keep > 5000 {
			return
		}
		var urls []string
		out := ShortLinks(line, keep, func(u string) int {
			urls = append(urls, u)
			return len(urls)
		})
		if keep <= 0 && out != line {
			t.Fatalf("keep %d changed the line: %q", keep, out)
		}
		plain, shown := StripStyle(line), StripStyle(out)
		if len(shown) > len(plain) {
			t.Fatalf("the line got longer: %q from %q", shown, plain)
		}
		if len(urls) == 0 && out != line && !HasLink(line) {
			t.Fatalf("no link made, but the line changed: %q from %q", out, line)
		}
		// What is not cut stays: with each cut address put back whole,
		// the text is the old text.
		if !HasLink(line) {
			var whole strings.Builder
			for _, r := range StyleRuns(out) {
				switch {
				case r.Link == 0:
					whole.WriteString(r.Text)
				case r.Link > len(urls) || !strings.HasSuffix(r.Text, linkMore):
					t.Fatalf("the run %q of link %d is no cut address (%d links)", r.Text, r.Link, len(urls))
				default:
					u := urls[r.Link-1]
					if !hasPrefixFold(r.Text, "http") {
						u = strings.TrimPrefix(u, "http://") // linkURL added it
					}
					if !strings.HasPrefix(u, strings.TrimSuffix(r.Text, linkMore)) {
						t.Fatalf("the run %q is not the start of its link %q", r.Text, u)
					}
					whole.WriteString(u)
				}
			}
			if whole.String() != plain {
				t.Fatalf("with the links whole again: %q, want %q", whole.String(), plain)
			}
		}
		// Each address that was cut opens whole: it is in the old line.
		for _, u := range urls {
			if !strings.Contains(plain, strings.TrimPrefix(u, "http://")) {
				t.Fatalf("link %q is not in the line %q", u, plain)
			}
		}
		// A second pass cuts nothing more.
		if again := ShortLinks(out, keep, func(string) int { return 1 }); StripStyle(again) != shown {
			t.Fatalf("a second pass changed %q to %q", shown, StripStyle(again))
		}
	})
}
