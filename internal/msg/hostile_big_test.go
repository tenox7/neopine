//go:build !race

package msg

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// TestHugeBody parses 50 MB bodies. Not with -race (too slow there) nor
// -short.
func TestHugeBody(t *testing.T) {
	if testing.Short() {
		t.Skip("50 MB")
	}
	line := strings.Repeat("abcdefghij ", 7) + "\r\n"
	plain := []byte(hdr + "Content-Type: text/plain\r\n\r\n" + strings.Repeat(line, 50<<20/len(line)))
	html := append([]byte(hdr+"Content-Type: text/html\r\n\r\n"),
		bytes.Repeat([]byte("<p>hello <b>world</b> <a href='http://x/'>x</a></p>\n"), 50<<20/52)...)
	b64 := []byte(hdr + "Content-Type: application/octet-stream\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVphYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5ejAx\r\n", 50<<20/74))
	for name, raw := range map[string][]byte{"plain": plain, "html": html, "base64": b64} {
		start := time.Now()
		p, _ := Parse(raw, Options{})
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: %d MB took %v", name, len(raw)>>20, d)
		}
		if len(p.Parts) != 1 || len(p.Parts[0].Body) < 30<<20 {
			t.Errorf("%s: %d parts", name, len(p.Parts))
		}
		t.Logf("%s: %d MB in %v", name, len(raw)>>20, time.Since(start))
	}
}
