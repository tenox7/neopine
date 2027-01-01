package mailfile

import (
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

func TestMatchesDecoded(t *testing.T) {
	for raw, want := range map[string]bool{
		"Subject: x\n\nJohn Smith\n":                                                   true,
		"Subject: x\nContent-Transfer-Encoding: base64\n\nSm9obiBTbWl0aA==\n":          true,
		"Subject: x\nContent-Transfer-Encoding: quoted-printable\n\nJohn=\n Smith\n":   true,
		"Subject: x\nReply-To: =?utf-8?b?Sm9obiBTbWl0aA==?= <j@example.com>\n\nbody\n": true,
		"Subject: x\nContent-Transfer-Encoding: base64\n\nSmFuZSBTbWl0aA==\n":          false,
	} {
		m := &mail.Message{Envelope: Envelope(1, []byte(raw), time.Time{}, nil, int64(len(raw))), Raw: []byte(raw)}
		if got := Matches(m, mail.Query{Text: "john smith"}); got != want {
			t.Errorf("%q: %v, want %v", raw, got, want)
		}
	}
}
