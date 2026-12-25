package ui

import (
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

func TestAttachWord(t *testing.T) {
	words := attachWords(&config.Config{})
	for _, c := range []struct{ text, want string }{
		{"Please see the attached report.", "attached"},
		{"The ATTACHMENT has the numbers", "ATTACHMENT"},
		{"Enclosed you find the invoice", "Enclosed"},
		{"Im Anhang die Rechnung", "Anhang"},
		{"Voir la pièce jointe.", "pièce jointe"},
		{"W załączniku przesyłam plan", "załączniku"},
		{"Te envío el archivo adjunto", "adjunto"},
		{"I will reattach later", ""},            // not the start of a word
		{"Lunch at noon?", ""},                   // nothing
		{"> see the attached file", ""},          // quoted
		{"Thanks\n\n-- \nAttached: my card", ""}, // the signature
		{"Hi\nOn Monday Bob wrote:\n> attached", ""},
		{"FYI\n\n---------- Forwarded message ----------\nSee attached", ""},
		{"Text\n\n-- \nSig\n\nAfter the signature: attached", "attached"},
	} {
		if got := attachWord(lines(c.text), words); got != c.want {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
	}
	own := attachWords(&config.Config{General: config.General{AttachWords: []string{" Invoice ", ""}}})
	if got := attachWord(lines("The invoices are here, attached"), own); got != "invoices" {
		t.Errorf("own words: %q", got)
	}
}

func lines(text string) [][]rune {
	var out [][]rune
	for _, l := range strings.Split(text, "\n") {
		out = append(out, []rune(l))
	}
	return out
}

// ^X asks with default n; n puts the cursor on the Attchmnt line.
func TestAttachReminder(t *testing.T) {
	ta, rec := sendApp(t, "")
	s := ta.writeMail("friend@neopine.example", "Report", "Please see the attached report.")
	ta.key("ctrl+x")
	p := ta.a.prompt
	if p == nil || !strings.Contains(p.Label, `The text says "attached", but no file is attached`) || p.Default != "n" {
		t.Fatalf("question %+v", p)
	}
	ta.key("enter") // the default: n
	if rec.count() != 0 || ta.a.top() != s || s.cur() == nil || s.cur().name != "Attchmnt" || !strings.Contains(ta.a.status, "^J attaches") {
		t.Fatalf("sent %d, field %v, status %q", rec.count(), s.cur(), ta.a.status)
	}
	// With a file: the usual question.
	s.attach = append(s.attach, msg.Attachment{Name: "report.pdf", Type: "application/pdf", Data: []byte("%PDF")})
	ta.key("ctrl+x")
	if p := ta.a.prompt; p == nil || p.Label != "Send message?" || p.Default != "y" {
		t.Fatalf("question %+v", p)
	}
	ta.key("y")
	if rec.count() != 1 {
		t.Fatalf("sent %d", rec.count())
	}
}

// y sends without the file; no Subject is told in the same question.
func TestAttachReminderYes(t *testing.T) {
	ta, rec := sendApp(t, "")
	ta.writeMail("friend@neopine.example", "", "The attachment follows.")
	ta.key("ctrl+x")
	if p := ta.a.prompt; p == nil || !strings.HasPrefix(p.Label, "No Subject. The text says \"attachment\"") || !strings.HasSuffix(p.Label, "Send message anyway?") {
		t.Fatalf("question %+v", p)
	}
	ta.key("y")
	if rec.count() != 1 {
		t.Fatalf("sent %d", rec.count())
	}
}

// attach_reminder = false: no reminder.
func TestAttachReminderOff(t *testing.T) {
	ta, _ := sendApp(t, "attach_reminder = false\n")
	ta.writeMail("friend@neopine.example", "Report", "See attached.")
	ta.key("ctrl+x")
	if p := ta.a.prompt; p == nil || p.Label != "Send message?" {
		t.Fatalf("question %+v", p)
	}
	ta.key("n")
}
