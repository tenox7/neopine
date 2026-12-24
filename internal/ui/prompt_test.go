package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
)

// A question wider than the screen wraps onto lines above the prompt line:
// nothing is cut off.
func TestPromptWraps(t *testing.T) {
	th := NewTheme("none", config.General{}, config.ThemeOverride{})
	q := "Found (MX -> messagingengine.com): IMAP imap.fastmail.com:993 (tls), SMTP smtp.fastmail.com:465 (tls). Use these?"
	text := func(above []string, line string) string {
		var all []string
		for _, l := range append(above, line) {
			all = append(all, strings.TrimSpace(ansi.Strip(l)))
		}
		return strings.Join(all, " ")
	}
	for _, w := range []int{40, 80} {
		p := &Prompt{Label: q, Choices: []Key{K("Y", "Yes"), K("E", "Edit all")}, Default: "y"}
		above, line, cur := p.render(th, w)
		if len(above) == 0 {
			t.Fatalf("w=%d: no wrap", w)
		}
		for _, l := range append(above, line) {
			if lw := ansi.StringWidth(l); lw > w {
				t.Errorf("w=%d: line %q is %d wide", w, ansi.Strip(l), lw)
			}
		}
		got := text(above, line)
		if !strings.Contains(got, "smtp.fastmail.com:465") || !strings.HasSuffix(got, "Use these? [y]") {
			t.Errorf("w=%d: text lost: %q", w, got)
		}
		if cur < 0 || cur >= w {
			t.Errorf("w=%d: cursor %d", w, cur)
		}

		in := &Prompt{Label: "MOVE 12 messages to folder in <Fastmail work account> [Archive/2026] : ", Input: NewLineEdit("")}
		above, line, cur = in.render(th, w)
		if got := text(above, line); !strings.Contains(got, "[Archive/2026] :") {
			t.Errorf("w=%d: input label lost: %q", w, got)
		}
		if cur < 0 || cur >= w {
			t.Errorf("w=%d: input cursor %d", w, cur)
		}
	}
	short := &Prompt{Label: "Expunge?", Choices: []Key{K("Y", "Yes"), K("N", "No")}}
	if above, _, _ := short.render(th, 80); len(above) != 0 {
		t.Errorf("short question wrapped: %q", above)
	}
}

// The field stays on the line of its label while it has room there: the
// cursor is not alone on a line below the question.
func TestPromptFieldSameLine(t *testing.T) {
	th := NewTheme("none", config.General{}, config.ThemeOverride{})
	label := "MOVE to folder in <you@neopine.example> [Archive] : "
	lw := len(label)
	for _, c := range []struct {
		w    int
		same bool
	}{
		{120, true}, {96, true}, {80, true}, {lw + promptField + 1, true},
		{lw + promptField, false}, {lw + 2, false},
	} {
		p := &Prompt{Label: label, Input: NewLineEdit("")}
		above, line, cur := p.render(th, c.w)
		got := len(above) == 0
		if got != c.same {
			t.Errorf("w=%d: field on the label's line = %v, want %v", c.w, got, c.same)
		}
		want := 0
		if c.same {
			want = lw
			if !strings.HasPrefix(ansi.Strip(line), label) {
				t.Errorf("w=%d: line %q", c.w, ansi.Strip(line))
			}
		}
		if cur != want {
			t.Errorf("w=%d: cursor %d, want %d", c.w, cur, want)
		}
		if lw := ansi.StringWidth(line); lw > c.w {
			t.Errorf("w=%d: line is %d wide", c.w, lw)
		}
	}
}

// A long status or error message wraps too: nothing is cut off.
func TestStatusWraps(t *testing.T) {
	th := NewTheme("none", config.General{}, config.ThemeOverride{})
	long := `Dovecot: tls: failed to verify certificate: x509: "localhost" certificate is not standards compliant`
	a := &App{th: th, w: 40, status: long, statusErr: true}
	above, line, _ := a.statusLine()
	if len(above) == 0 {
		t.Fatal("no wrap")
	}
	var all []string
	for _, l := range append(above, line) {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("line %q too wide", ansi.Strip(l))
		}
		all = append(all, strings.TrimSpace(ansi.Strip(l)))
	}
	if got := strings.Join(all, " "); got != "["+long+"]" {
		t.Errorf("got %q", got)
	}
	a.status = "short"
	if above, _, _ := a.statusLine(); len(above) != 0 {
		t.Errorf("short status wrapped")
	}
}
