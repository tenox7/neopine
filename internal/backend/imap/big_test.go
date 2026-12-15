package imap

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/cache"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveBig appends very large messages to a real server (the variables
// of TestLive), reads them back byte for byte, directly and through the
// cache, moves them and removes them. A server may refuse a size (its
// limit): that is logged, and the next size is tried.
//
//	NEOPINE_BIG_MB  sizes in MB, default "30,60"
func TestLiveBig(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	fs := fuzzServer{addr: addr, tls: os.Getenv("NEOPINE_TEST_IMAP_TLS"),
		user: os.Getenv("NEOPINE_TEST_USER"), pass: os.Getenv("NEOPINE_TEST_PASS")}
	if fs.tls == "" {
		fs.tls = "tls"
	}
	sizes := []int{30, 60}
	if v := os.Getenv("NEOPINE_BIG_MB"); v != "" {
		sizes = nil
		for _, f := range strings.Split(v, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil {
				t.Fatal(err)
			}
			sizes = append(sizes, n)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	s := fs.store(t, "")
	cs, err := cache.Wrap(fs.store(t, ""), cache.Options{Dir: t.TempDir(), MaxBody: 128 << 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	p := prefix()
	a, b := p+"-big", p+"-big ü" // Courier refuses emoji names
	for _, f := range []string{a, b} {
		if err := s.CreateFolder(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, f := range []string{a, b} {
			s.DeleteFolder(context.Background(), f)
		}
	})
	for _, mb := range sizes {
		raw := bigMessage(mb)
		sum := sha256.Sum256(raw)
		start := time.Now()
		err := s.Append(ctx, a, raw, []mail.Flag{mail.FlagFlagged}, time.Now())
		if err != nil {
			t.Logf("%d MB (%d bytes): append refused after %v: %v", mb, len(raw), time.Since(start).Round(time.Millisecond), err)
			continue
		}
		t.Logf("%d MB: append %v", mb, time.Since(start).Round(time.Millisecond))
		st, err := s.Open(ctx, a)
		if err != nil || len(st.UIDs) != 1 {
			t.Fatalf("open %q: %v %v", a, st, err)
		}
		uid := st.UIDs[0]
		for name, store := range map[string]mail.Store{"direct": s, "cache": cs} {
			if _, err := store.Open(ctx, a); err != nil {
				t.Fatalf("%s open: %v", name, err)
			}
			for try := range 2 { // the second read of the cache comes from disk
				start = time.Now()
				m, err := store.Fetch(ctx, a, uid)
				if err != nil {
					t.Fatalf("%d MB %s fetch: %v", mb, name, err)
				}
				if got := sha256.Sum256(m.Raw); got != sum {
					t.Fatalf("%d MB %s fetch %d: %d bytes, want %d, content differs", mb, name, try, len(m.Raw), len(raw))
				}
				t.Logf("%d MB: %s fetch %d %v", mb, name, try, time.Since(start).Round(time.Millisecond))
			}
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		t.Logf("%d MB: heap in use %d MB", mb, ms.HeapInuse>>20)
		if err := s.Move(ctx, a, []mail.UID{uid}, b); err != nil && err != mail.ErrLeftDeleted {
			t.Fatalf("%d MB move: %v", mb, err)
		}
		st, err = s.Open(ctx, b)
		if err != nil || len(st.UIDs) != 1 {
			t.Fatalf("after move, %q: %v %v", b, st, err)
		}
		m, err := s.Fetch(ctx, b, st.UIDs[0])
		if err != nil || sha256.Sum256(m.Raw) != sum {
			t.Fatalf("%d MB after move: %v", mb, err)
		}
		if !st.Flags[st.UIDs[0]][mail.FlagFlagged] {
			t.Errorf("%d MB: the move lost \\Flagged", mb)
		}
		for _, f := range []string{a, b} { // empty both for the next size
			st, _ := s.Open(ctx, f)
			if len(st.UIDs) == 0 {
				continue
			}
			s.SetFlags(ctx, f, st.UIDs, []mail.Flag{mail.FlagDeleted}, true)
			if err := s.Expunge(ctx, f, st.UIDs); err == mail.ErrExpungeAll {
				s.Expunge(ctx, f, nil) // test folders: only this run's mail
			}
		}
	}
}

// bigMessage is a message of about mb MB: text, then a random attachment.
func bigMessage(mb int) []byte {
	data := make([]byte, mb<<20*3/4) // base64 makes it 4/3 larger
	rand.Read(data)
	enc := base64.StdEncoding.EncodeToString(data)
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: big@neopine.test\r\nTo: friend@neopine.example\r\nSubject: big %d MB\r\nMessage-ID: <big.%d.%d@neopine.test>\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b\"\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nA big attachment.\r\n--b\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"big.bin\"\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		mb, mb, time.Now().UnixNano(), time.Now().Format(time.RFC1123Z))
	for len(enc) > 76 {
		b.WriteString(enc[:76])
		b.WriteString("\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n--b--\r\n")
	return b.Bytes()
}
