package demo

import (
	"context"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/msg"
)

func TestSeedParses(t *testing.T) {
	s := New("me@neopine.example")
	ctx := context.Background()
	st, err := s.Open(ctx, "INBOX")
	if err != nil || st.Count() < 8 {
		t.Fatalf("open: %v %d", err, st.Count())
	}
	envs, _ := s.Envelopes(ctx, "INBOX", st.UIDs)
	for _, e := range envs {
		m, err := s.Fetch(ctx, "INBOX", e.UID)
		if err != nil {
			t.Fatal(err)
		}
		p, err := msg.Parse(m.Raw, msg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-40q from=%q att=%d html=%v text=%d", e.Subject, e.FromDisplay(), len(p.Attachments), p.FromHTML, len(p.Text))
		if strings.TrimSpace(p.Text) == "" {
			t.Errorf("%q: empty text", e.Subject)
		}
	}
}
