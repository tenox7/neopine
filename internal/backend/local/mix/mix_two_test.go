package mix

import (
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// TestAppendSeqAfterRemoves: two removals make the index sequence pass
// the metadata sequence. An append must still give the index a new
// sequence, else another session does not read it, and its next removal
// writes the index without the new message (lost).
func TestAppendSeqAfterRemoves(t *testing.T) {
	dir, b := newBox(t)
	date := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for _, n := range []string{"1", "2", "3"} {
		if err := b.Append(msgText(n), nil, date); err != nil {
			t.Fatal(err)
		}
	}
	ms := scan(t, b)
	for _, m := range ms[:2] {
		if err := b.Remove([]mail.UID{m.UID}); err != nil {
			t.Fatal(err)
		}
	}
	a := open(t, dir)
	am := scan(t, a)
	if err := b.Append(msgText("4"), nil, date); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove([]mail.UID{am[0].UID}); err != nil { // message 3
		t.Fatal(err)
	}
	got := scan(t, open(t, dir))
	if len(got) != 1 {
		t.Fatalf("%d messages, want 1 (message 4)", len(got))
	}
	if raw, err := b.Read(got[0].UID); err != nil || string(raw) != string(crlf(msgText("4"))) {
		t.Fatalf("read %q %v", raw, err)
	}
}
