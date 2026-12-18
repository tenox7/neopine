package term

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKittySend(t *testing.T) {
	data := make([]byte, 10000)
	for i := range data {
		data[i] = byte(i)
	}
	seq := KittySend(data, 42, 30, 8)
	chunks := strings.Split(strings.TrimSuffix(seq, "\x1b\\"), "\x1b\\")
	if len(chunks) != 4 { // 13336 base64 bytes in chunks of 4096
		t.Fatalf("%d chunks, want 4", len(chunks))
	}
	var b64 strings.Builder
	for i, c := range chunks {
		head, body, ok := strings.Cut(c, ";")
		if !ok || !strings.HasPrefix(head, "\x1b_G") {
			t.Fatalf("chunk %d: %q", i, c[:min(len(c), 40)])
		}
		more := "m=1"
		if i == len(chunks)-1 {
			more = "m=0"
		}
		want := "\x1b_G" + more
		if i == 0 {
			want = "\x1b_Ga=T,U=1,f=100,q=2,i=42,c=30,r=8," + more
		}
		if head != want {
			t.Errorf("chunk %d head %q, want %q", i, head, want)
		}
		if len(body) > 4096 || (i < len(chunks)-1 && len(body)%4 != 0) {
			t.Errorf("chunk %d has %d bytes", i, len(body))
		}
		b64.WriteString(body)
	}
	got, err := base64.StdEncoding.DecodeString(b64.String())
	if err != nil || string(got) != string(data) {
		t.Errorf("the data does not come back: %v", err)
	}
	if KittySend(nil, 42, 1, 1) != "" || KittySend(data, 0, 1, 1) != "" {
		t.Errorf("no data or no ID must send nothing")
	}
}

func TestKittyRows(t *testing.T) {
	rows := KittyRows(42, 3, 2)
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	for r, line := range rows {
		if !strings.HasPrefix(line, "\x1b[38;5;42m") || !strings.HasSuffix(line, "\x1b[39m") {
			t.Fatalf("row %d: %q", r, line)
		}
		cells := strings.TrimSuffix(strings.TrimPrefix(line, "\x1b[38;5;42m"), "\x1b[39m")
		var runes []rune
		for _, c := range cells {
			runes = append(runes, c)
		}
		if len(runes) != 9 { // 3 cells: the placeholder, its row, its column
			t.Fatalf("row %d has %d runes, want 9", r, len(runes))
		}
		for col := range 3 {
			if runes[col*3] != KittyPlaceholder || runes[col*3+1] != kittyDiacritics[r] || runes[col*3+2] != kittyDiacritics[col] {
				t.Errorf("row %d cell %d: %U %U %U", r, col, runes[col*3], runes[col*3+1], runes[col*3+2])
			}
		}
	}
	// Never more cells than there are marks for.
	if got := KittyRows(42, KittyMaxCells+50, 1); utf8.RuneCountInString(got[0]) > KittyMaxCells*3+20 {
		t.Errorf("a row wider than KittyMaxCells")
	}
	if len(KittyRows(42, 1, KittyMaxCells+50)) > KittyMaxCells {
		t.Errorf("more rows than KittyMaxCells")
	}
	if KittyRows(0, 3, 2) != nil || KittyRows(42, 0, 2) != nil {
		t.Errorf("no ID or no cells must give no rows")
	}
}

func TestKittyDiacritics(t *testing.T) {
	if len(kittyDiacritics) != 297 || kittyDiacritics[0] != 0x305 || kittyDiacritics[1] != 0x30D {
		t.Fatalf("%d marks, first %U", len(kittyDiacritics), kittyDiacritics[0])
	}
	seen := map[rune]bool{}
	for _, r := range kittyDiacritics {
		if seen[r] {
			t.Errorf("mark %U is in the table twice", r)
		}
		seen[r] = true
	}
	if KittyMaxCells > len(kittyDiacritics) {
		t.Errorf("KittyMaxCells %d is more than the %d marks", KittyMaxCells, len(kittyDiacritics))
	}
}

func TestKittyDelete(t *testing.T) {
	if got := KittyDelete(16, 17); got != "\x1b_Ga=d,d=I,q=2,i=16\x1b\\\x1b_Ga=d,d=I,q=2,i=17\x1b\\" {
		t.Errorf("%q", got)
	}
	if KittyDelete() != "" {
		t.Errorf("nothing to delete must give nothing")
	}
}

func TestTmuxPass(t *testing.T) {
	if got := TmuxPass("\x1b_Ga=d\x1b\\"); got != "\x1bPtmux;\x1b\x1b_Ga=d\x1b\x1b\\\x1b\\" {
		t.Errorf("%q", got)
	}
	if TmuxPass("") != "" {
		t.Errorf("nothing must stay nothing")
	}
}

// Placeholders: kitty and Ghostty, not inside tmux, not other terminals
// that only have the kitty protocol.
func TestInlineKitty(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, tc := range []struct {
		name string
		env  map[string]string
		pref string
		want bool
	}{
		{"kitty", map[string]string{"TERM": "xterm-kitty", "KITTY_WINDOW_ID": "1"}, "auto", true},
		{"ghostty", map[string]string{"TERM": "xterm-ghostty", "TERM_PROGRAM": "ghostty"}, "auto", true},
		{"kitty in tmux", map[string]string{"TERM": "tmux-256color", "KITTY_WINDOW_ID": "1", "TMUX": "/tmp/x"}, "auto", false},
		{"kitty in tmux, forced", map[string]string{"TERM": "tmux-256color", "KITTY_WINDOW_ID": "1", "TMUX": "/tmp/x"}, "kitty", true},
		{"wezterm", map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "WezTerm"}, "auto", false},
		{"iterm", map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "iTerm.app"}, "auto", false},
		{"kitty, sixel wanted", map[string]string{"TERM": "xterm-kitty"}, "sixel", false},
		{"kitty, iterm wanted", map[string]string{"TERM": "xterm-kitty"}, "iterm", false},
		// external is about the full-size view, not the text. off is
		// no pictures at all.
		{"kitty, external", map[string]string{"TERM": "xterm-kitty"}, "external", true},
		{"kitty, off", map[string]string{"TERM": "xterm-kitty", "KITTY_WINDOW_ID": "1"}, "off", false},
		{"kitty, no value", map[string]string{"TERM": "xterm-kitty"}, "", true},
		{"kitty in tmux, off", map[string]string{"TERM": "tmux-256color", "KITTY_WINDOW_ID": "1", "TMUX": "/tmp/x"}, "off", false},
		{"xterm, off", map[string]string{"TERM": "xterm-256color"}, "off", false},
	} {
		c := detect(env(tc.env))
		if got := c.InlineKitty(tc.pref); got != tc.want {
			t.Errorf("%s: InlineKitty(%q) = %v, want %v", tc.name, tc.pref, got, tc.want)
		}
	}
}
