package imap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver/imapmemserver"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

type creds struct{ pw string }

func (c creds) Password(*config.Account) (string, error) {
	if c.pw == "" {
		return "", auth.ErrNeedPassword
	}
	return c.pw, nil
}
func (creds) Token(*config.Account) (string, error) { return "", auth.ErrNeedLogin }

const plainMsg = "From: Alice <alice@example.com>\r\n" +
	"To: Bob <bob@example.com>\r\n" +
	"Subject: =?UTF-8?Q?Caf=C3=A9_time?=\r\n" +
	"Message-Id: <one@example.com>\r\n" +
	"Date: Mon, 07 Dec 2026 10:00:00 +0000\r\n" +
	"Content-Type: text/plain; charset=utf-8\r\n" +
	"\r\n" +
	"Hello Bob, the coffee is ready.\r\n"

const attachMsg = "From: Carol <carol@example.com>\r\n" +
	"To: bob@example.com\r\n" +
	"Subject: report\r\n" +
	"In-Reply-To: <one@example.com>\r\n" +
	"Date: Tue, 08 Dec 2026 10:00:00 +0000\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/mixed; boundary=XX\r\n" +
	"\r\n" +
	"--XX\r\nContent-Type: text/plain\r\n\r\nsee attached\r\n" +
	"--XX\r\nContent-Type: application/pdf; name=r.pdf\r\n" +
	"Content-Disposition: attachment; filename=r.pdf\r\n\r\n%PDF\r\n" +
	"--XX--\r\n"

// startServer runs an in-memory IMAP server with INBOX holding two
// messages, and returns a store connected to it.
func startServer(t *testing.T, caps imap.CapSet) *Store {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("bob", "secret")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	if err := user.Create("Archive", nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{plainMsg, attachMsg} {
		if _, err := user.Append("INBOX", literal(m), &imap.AppendOptions{Time: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	acct := &config.Account{Name: "test", Type: "imap", IMAP: ln.Addr().String(), IMAPTLS: "none", Username: "bob"}
	st, err := backend.NewStore(acct, backend.Env{Credentials: creds{pw: "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*Store)
}

type lit struct{ *strings.Reader }

func (l lit) Size() int64 { return int64(l.Reader.Len()) }

func literal(s string) imap.LiteralReader { return lit{strings.NewReader(s)} }

var rev1Caps = imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIdle: {}}
var rev2Caps = imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}, imap.CapIdle: {}}

func TestStore(t *testing.T) {
	for name, caps := range map[string]imap.CapSet{"rev1": rev1Caps, "rev2": rev2Caps} {
		t.Run(name, func(t *testing.T) { testStore(t, caps) })
	}
}

func testStore(t *testing.T, caps imap.CapSet) {
	ctx := context.Background()
	s := startServer(t, caps)
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]mail.Role{}
	for _, f := range folders {
		roles[f.Name] = f.Role
	}
	if roles["INBOX"] != mail.RoleInbox || roles["Archive"] != mail.RoleArchive {
		t.Fatalf("folders: %+v", folders)
	}

	st, err := s.Open(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if st.Count() != 2 {
		t.Fatalf("open: %d messages", st.Count())
	}

	envs, err := s.Envelopes(ctx, "INBOX", []mail.UID{st.UIDs[1], st.UIDs[0]})
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 2 || envs[0].UID != st.UIDs[1] {
		t.Fatalf("envelopes order: %+v", envs)
	}
	if e := envs[1]; e.Subject != "Café time" || e.FromDisplay() != "Alice" || e.MessageID != "<one@example.com>" || e.Attachment {
		t.Fatalf("envelope 1: %+v", e)
	}
	if e := envs[0]; !e.Attachment || e.InReplyTo != "<one@example.com>" {
		t.Fatalf("envelope 2: %+v", e)
	}

	msg, err := s.Fetch(ctx, "INBOX", st.UIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(msg.Raw), "coffee is ready") {
		t.Fatalf("fetch: %q", msg.Raw)
	}
	if msg.Envelope.Flags.Has(mail.FlagSeen) {
		t.Fatal("fetch set \\Seen")
	}

	if err := s.SetFlags(ctx, "INBOX", st.UIDs[:1], []mail.Flag{mail.FlagSeen, mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	unseen, err := s.Search(ctx, "INBOX", mail.Query{Unseen: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unseen) != 1 || unseen[0] != st.UIDs[1] {
		t.Fatalf("search unseen: %v", unseen)
	}
	hits, err := s.Search(ctx, "INBOX", mail.Query{Subject: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0] != st.UIDs[1] {
		t.Fatalf("search subject: %v", hits)
	}

	if err := s.Move(ctx, "INBOX", st.UIDs[1:], "Archive"); errors.Is(err, mail.ErrLeftDeleted) {
		// rev1 without UIDPLUS: the original stays, flagged \Deleted.
		if err := s.Expunge(ctx, "INBOX", nil); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if f, err := s.Status(ctx, "Archive"); err != nil || f.Messages != 1 {
		t.Fatalf("status archive: %+v %v", f, err)
	}

	if err := s.Append(ctx, "INBOX", []byte(plainMsg), []mail.Flag{mail.FlagDraft}, time.Now()); err != nil {
		t.Fatal(err)
	}
	st, err = s.Open(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if st.Count() != 2 || !st.Flags[st.UIDs[1]].Has(mail.FlagDraft) {
		t.Fatalf("after append: %+v", st)
	}

	if err := s.SetFlags(ctx, "INBOX", st.UIDs[:1], []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Expunge(ctx, "INBOX", nil); err != nil {
		t.Fatal(err)
	}
	if st, err = s.Open(ctx, "INBOX"); err != nil || st.Count() != 1 {
		t.Fatalf("after expunge: %v %v", st, err)
	}

	if err := s.CreateFolder(ctx, "Tmp"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameFolder(ctx, "Tmp", "Tmp2"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFolder(ctx, "Tmp2"); err != nil {
		t.Fatal(err)
	}
}

func TestReconnect(t *testing.T) {
	ctx := context.Background()
	s := startServer(t, rev1Caps)
	if _, err := s.Open(ctx, "INBOX"); err != nil {
		t.Fatal(err)
	}
	s.c.Close() // simulate a dropped connection
	if _, err := s.Envelopes(ctx, "INBOX", []mail.UID{1}); err != nil {
		t.Fatalf("after drop: %v", err)
	}
}

func TestNeedPassword(t *testing.T) {
	s := startServer(t, rev1Caps)
	s.env.Credentials = creds{}
	err := s.Connect(context.Background())
	if !errors.Is(err, auth.ErrNeedPassword) {
		t.Fatalf("got %v, want ErrNeedPassword", err)
	}
}

func TestWatch(t *testing.T) {
	s := startServer(t, rev1Caps)
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{}, 10)
	done := make(chan error, 1)
	go func() {
		done <- s.Watch(ctx, "INBOX", func() { changed <- struct{}{} })
	}()
	time.Sleep(200 * time.Millisecond) // let it reach IDLE
	if err := s.Append(context.Background(), "INBOX", []byte(plainMsg), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change reported")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not stop")
	}
}

// TestDeleteSafety checks that moving and expunging never remove more
// than asked, whatever the server supports.
func TestDeleteSafety(t *testing.T) {
	uidplus := imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}}
	for name, tc := range map[string]struct {
		caps    imap.CapSet
		moveErr error
	}{
		"plain":   {rev1Caps, mail.ErrLeftDeleted},
		"uidplus": {uidplus, nil},
		"move":    {imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := startServer(t, tc.caps)
			st, err := s.Open(ctx, "INBOX")
			if err != nil {
				t.Fatal(err)
			}
			other, mine := st.UIDs[0], st.UIDs[1]
			// Another program flagged the first message \Deleted.
			if err := s.SetFlags(ctx, "INBOX", []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}

			// A move to a folder that does not exist changes nothing.
			if err := s.Move(ctx, "INBOX", []mail.UID{mine}, "NoSuchFolder"); err == nil {
				t.Fatal("move to a missing folder worked")
			}
			st, _ = s.Open(ctx, "INBOX")
			if st.Count() != 2 || st.Flags[mine].Has(mail.FlagDeleted) {
				t.Fatalf("failed move changed INBOX: %+v", st)
			}

			if err := s.Move(ctx, "INBOX", []mail.UID{mine}, "Archive"); !errors.Is(err, tc.moveErr) {
				t.Fatalf("move: %v, want %v", err, tc.moveErr)
			}
			if f, _ := s.Status(ctx, "Archive"); f.Messages != 1 {
				t.Fatalf("archive has %d messages", f.Messages)
			}
			st, _ = s.Open(ctx, "INBOX")
			if !slices.Contains(st.UIDs, other) {
				t.Fatal("move expunged a message another program flagged")
			}

			// Expunge of one message must not take the other one.
			err = s.Expunge(ctx, "INBOX", []mail.UID{mine})
			st, _ = s.Open(ctx, "INBOX")
			if !slices.Contains(st.UIDs, other) {
				t.Fatal("expunge removed a message it was not given")
			}
			if tc.moveErr != nil && !errors.Is(err, mail.ErrExpungeAll) {
				t.Fatalf("expunge without UIDPLUS: %v", err)
			}
		})
	}
}

func TestRole(t *testing.T) {
	for _, tc := range []struct {
		name  string
		attrs []imap.MailboxAttr
		role  mail.Role
		sure  bool
	}{
		{"Deleted Items", []imap.MailboxAttr{imap.MailboxAttrTrash}, mail.RoleTrash, true},
		{"Papierkorb", nil, mail.RoleTrash, false},
		{"[Gmail]/Gesendet", []imap.MailboxAttr{"\\Sent"}, mail.RoleSent, true},
		{"[Gmail]/Spam", []imap.MailboxAttr{"\\Spam"}, mail.RoleJunk, true}, // old XLIST name
		{"[Gmail]/All Mail", []imap.MailboxAttr{"\\AllMail"}, mail.RoleAll, true},
		{"INBOX.Sent Messages", nil, mail.RoleSent, false},
		{"Trash", []imap.MailboxAttr{imap.MailboxAttrDrafts}, mail.RoleDrafts, true}, // the server wins
		{"Projects", nil, mail.RoleNone, false},
	} {
		ld := &imap.ListData{Mailbox: tc.name, Attrs: tc.attrs, Delim: '/'}
		if strings.HasPrefix(tc.name, "INBOX.") {
			ld.Delim = '.'
		}
		r, sure := role(ld)
		if r != tc.role || sure != tc.sure {
			t.Errorf("%s: got %v %v, want %v %v", tc.name, r, sure, tc.role, tc.sure)
		}
	}
}

// On a server that keeps folders under "INBOX." (Courier), NeoPine shows
// short names and adds the prefix back; shared and unprefixed folders stay.
func TestNamespaceNames(t *testing.T) {
	s := &Store{}
	s.ns.Store(&namespace{prefix: "INBOX.", other: []string{"shared."}, outside: map[string]bool{"Public": true}})
	for server, shown := range map[string]string{
		"INBOX":             "INBOX",
		"INBOX.Sent":        "Sent",
		"INBOX.Lists.go":    "Lists.go",
		"INBOX.INBOX":       "INBOX.INBOX",
		"shared.team":       "shared.team",
		"Public":            "Public",
		"INBOX.neopine-x.a": "neopine-x.a",
	} {
		if got := s.short(server); got != shown {
			t.Errorf("short(%q) = %q, want %q", server, got, shown)
		}
		if got := s.full(shown); got != server {
			t.Errorf("full(%q) = %q, want %q", shown, got, server)
		}
	}
	if got := s.full("New"); got != "INBOX.New" {
		t.Errorf("full(New) = %q", got)
	}
	plain := &Store{}
	plain.ns.Store(&namespace{})
	if plain.full("Sent") != "Sent" || plain.short("Sent") != "Sent" {
		t.Error("no prefix: names changed")
	}
	if (&Store{}).full("Sent") != "Sent" {
		t.Error("before connect: name changed")
	}
}

// A store that only reads opens its folders with EXAMINE, never SELECT.
func TestExamine(t *testing.T) {
	s := startServer(t, rev1Caps)
	var mu sync.Mutex
	var trace strings.Builder
	s.env.Debug = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(&trace, format+"\n", args...)
	}
	s.Examine()
	ctx := context.Background()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, "INBOX", mail.Query{Text: "coffee"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("search: %v %v", hits, err)
	}
	if _, err := s.Search(ctx, "Archive", mail.Query{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Envelopes(ctx, "INBOX", hits); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, "INBOX"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	text := trace.String()
	mu.Unlock()
	if strings.Contains(text, " SELECT ") || strings.Count(text, " EXAMINE ") < 2 {
		t.Fatalf("protocol:\n%s", text)
	}
}
