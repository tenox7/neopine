package local_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	_ "github.com/tenox7/neopine/internal/backend/local/mbx"
	_ "github.com/tenox7/neopine/internal/backend/local/mh"
	_ "github.com/tenox7/neopine/internal/backend/local/mix"
	_ "github.com/tenox7/neopine/internal/backend/local/mx"
	_ "github.com/tenox7/neopine/internal/backend/local/tenex"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// cclientFormats are the formats both NeoPine and c-client write.
var cclientFormats = []string{"mbox", "mmdf", "mbx", "tenex", "mtx", "mx", "mix", "mh"}

// TestCClient checks the files against Pine's c-client (make cclienttest,
// in Docker with Debian's uw-mailutils). NEOPINE_TEST_CCLIENT=write makes a
// folder of each format in NEOPINE_TEST_DIR/neo for c-client to read;
// =read reads the folders c-client made in NEOPINE_TEST_DIR/cc.
func TestCClient(t *testing.T) {
	mode, dir := os.Getenv("NEOPINE_TEST_CCLIENT"), os.Getenv("NEOPINE_TEST_DIR")
	if mode == "" {
		t.Skip("set NEOPINE_TEST_CCLIENT (make cclienttest)")
	}
	t.Setenv("NEOPINE_CACHE_DIR", t.TempDir())
	ctx := context.Background()
	for _, format := range cclientFormats {
		root := filepath.Join(dir, "neo")
		if mode == "read" {
			root = filepath.Join(dir, "cc")
		}
		acct := &config.Account{Name: "t", Type: "local", InboxPath: filepath.Join(dir, "none"), Path: root, FolderFormat: format}
		st, err := backend.NewStore(acct, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		st.Connect(ctx)
		if mode == "write" {
			if err := st.CreateFolder(ctx, format); err != nil {
				t.Fatal(err)
			}
			for i, s := range []string{"one", "two", "three"} {
				fl := [][]mail.Flag{{mail.FlagSeen}, {mail.FlagDeleted}, {mail.FlagFlagged, mail.FlagAnswered}}[i]
				raw := "From: a@example.com\nSubject: " + s + "\nDate: Thu, 10 Dec 2026 08:00:00 +0000\n\nText " + s + ".\n"
				if err := st.Append(ctx, format, []byte(raw), fl, time.Date(2026, 12, 10, 8, i, 0, 0, time.UTC)); err != nil {
					t.Fatalf("%s: %v", format, err)
				}
			}
			if err := st.Expunge(ctx, format, nil); err != nil { // removes "two"
				t.Fatalf("%s: %v", format, err)
			}
		} else {
			fs, err := st.Open(ctx, format)
			if err != nil {
				t.Errorf("%s: %v", format, err)
				st.Close()
				continue
			}
			envs, _ := st.Envelopes(ctx, format, fs.UIDs)
			var got []string
			for _, e := range envs {
				s := e.Subject
				for _, f := range []mail.Flag{mail.FlagSeen, mail.FlagFlagged, mail.FlagAnswered, mail.FlagDeleted} {
					if e.Flags.Has(f) {
						s += " " + strings.TrimPrefix(string(f), `\`)
					}
				}
				got = append(got, s)
			}
			want := "one Seen|three Seen Flagged Answered"
			if format == "mh" {
				want = "one Seen|three Seen" // c-client keeps no MH flags; it read both
			}
			if strings.Join(got, "|") != want {
				t.Errorf("%s made by c-client reads as %q, want %q", format, strings.Join(got, "|"), want)
			}
			if len(fs.UIDs) > 0 {
				m, err := st.Fetch(ctx, format, fs.UIDs[0])
				if err != nil || !strings.Contains(string(m.Raw), "Text one.") {
					t.Errorf("%s: text %q %v", format, m.Raw, err)
				}
			}
		}
		if err := st.Close(); err != nil {
			t.Errorf("%s: %v", format, err)
		}
	}
}
