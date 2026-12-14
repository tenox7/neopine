package maildir

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

const msg1 = "From: Alice <alice@example.com>\nTo: bob@example.com\n" +
	"Subject: =?ISO-8859-1?Q?caf=E9?=\nMessage-Id: <1@x>\n" +
	"Date: Mon, 07 Dec 2026 10:00:00 +0000\n\nhello coffee\n"

const msg2 = "From: carol@example.com\nTo: bob@example.com\nSubject: report\n" +
	"Content-Type: multipart/mixed; boundary=B\n\n" +
	"--B\nContent-Type: text/plain\n\nsee file\n" +
	"--B\nContent-Type: application/pdf\nContent-Disposition: attachment; filename=r.pdf\n\n%PDF\n--B--\n"

func TestMaildir(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	st, err := backend.NewStore(&config.Account{Name: "m", Type: "maildir", Path: root}, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	// One new message as an MDA would deliver it, one already read.
	os.WriteFile(filepath.Join(root, "new", "100.A.host"), []byte(msg1), 0o600)
	os.WriteFile(filepath.Join(root, "cur", "200.B.host:2,S"), []byte(msg2), 0o600)
	os.Chtimes(filepath.Join(root, "new", "100.A.host"), time.Unix(100, 0), time.Unix(100, 0))
	os.Chtimes(filepath.Join(root, "cur", "200.B.host:2,S"), time.Unix(200, 0), time.Unix(200, 0))

	if err := st.CreateFolder(ctx, "Archive"); err != nil {
		t.Fatal(err)
	}
	folders, err := st.Folders(ctx)
	if err != nil || len(folders) != 2 || folders[0].Name != "INBOX" || folders[0].Unseen != 1 ||
		folders[1].Role != mail.RoleArchive {
		t.Fatalf("folders %+v %v", folders, err)
	}

	fs, err := st.Open(ctx, "INBOX")
	if err != nil || fs.Count() != 2 {
		t.Fatalf("open %+v %v", fs, err)
	}
	if _, err := os.Stat(filepath.Join(root, "cur", "100.A.host:2,")); err != nil {
		t.Fatal("new mail not moved to cur")
	}
	envs, err := st.Envelopes(ctx, "INBOX", fs.UIDs)
	if err != nil || len(envs) != 2 {
		t.Fatalf("envelopes %v", err)
	}
	if e := envs[0]; e.Subject != "café" || e.FromDisplay() != "Alice" || e.Flags.Has(mail.FlagSeen) || e.Attachment {
		t.Fatalf("env 1 %+v", e)
	}
	if e := envs[1]; !e.Flags.Has(mail.FlagSeen) || !e.Attachment {
		t.Fatalf("env 2 %+v", e)
	}

	if err := st.SetFlags(ctx, "INBOX", fs.UIDs[:1], []mail.Flag{mail.FlagSeen, mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "cur", "100.A.host:2,FS")); err != nil {
		t.Fatal("flags not in file name")
	}
	hits, err := st.Search(ctx, "INBOX", mail.Query{Body: "COFFEE"})
	if err != nil || len(hits) != 1 || hits[0] != fs.UIDs[0] {
		t.Fatalf("search %v %v", hits, err)
	}

	m, err := st.Fetch(ctx, "INBOX", fs.UIDs[0])
	if err != nil || !strings.Contains(string(m.Raw), "hello coffee") {
		t.Fatalf("fetch %v", err)
	}

	if err := st.Move(ctx, "INBOX", fs.UIDs[1:], "Archive"); err != nil {
		t.Fatal(err)
	}
	if f, _ := st.Status(ctx, "Archive"); f.Messages != 1 {
		t.Fatalf("archive %+v", f)
	}
	if err := st.Append(ctx, "INBOX", []byte(msg1), []mail.Flag{mail.FlagDraft}, time.Unix(300, 0)); err != nil {
		t.Fatal(err)
	}
	if err := st.Copy(ctx, "INBOX", fs.UIDs[:1], "Archive"); err != nil {
		t.Fatal(err)
	}
	fs, _ = st.Open(ctx, "INBOX")
	if fs.Count() != 2 || !fs.Flags[fs.UIDs[1]].Has(mail.FlagDraft) || fs.UIDs[0] != 1 {
		t.Fatalf("after append %+v", fs)
	}

	st.SetFlags(ctx, "INBOX", fs.UIDs[:1], []mail.Flag{mail.FlagDeleted}, true)
	if err := st.Expunge(ctx, "INBOX", nil); err != nil {
		t.Fatal(err)
	}
	if fs, _ = st.Open(ctx, "INBOX"); fs.Count() != 1 {
		t.Fatalf("after expunge %+v", fs)
	}

	st.CreateFolder(ctx, "Archive.2026")
	if err := st.RenameFolder(ctx, "Archive", "Old"); err != nil {
		t.Fatal(err)
	}
	if f, err := st.Status(ctx, "Old.2026"); err != nil || f.Messages != 0 {
		t.Fatalf("renamed child %+v %v", f, err)
	}
	if f, _ := st.Status(ctx, "Old"); f.Messages != 2 {
		t.Fatalf("renamed %+v", f)
	}
	if err := st.DeleteFolder(ctx, "Old"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Open(ctx, "../etc"); err == nil {
		t.Fatal("folder name escaped the root")
	}
}
