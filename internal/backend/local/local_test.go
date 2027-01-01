package local_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/local"
	_ "github.com/tenox7/neopine/internal/backend/local/mbox"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

const spool = "From alice@example.com Wed Dec  9 10:01:00 2026\n" +
	"From: alice@example.com\nSubject: one\n\nOne.\n\n" +
	"From bob@example.com Wed Dec  9 10:02:00 2026\n" +
	"From: bob@example.com\nSubject: two\n\nTwo.\n\n" +
	"From carol@example.com Wed Dec  9 10:03:00 2026\n" +
	"From: carol@example.com\nSubject: three\n\nThree.\n"

type env struct {
	st    mail.Store
	inbox string
	root  string
}

func newStore(t *testing.T) env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(dir, "cache"))
	inbox := filepath.Join(dir, "spool", "you")
	root := filepath.Join(dir, "mail")
	os.MkdirAll(filepath.Dir(inbox), 0o700)
	if err := os.WriteFile(inbox, []byte(spool), 0o600); err != nil {
		t.Fatal(err)
	}
	acct := &config.Account{Name: "local", Type: "local", InboxPath: inbox, Path: root,
		Sent: "sent-mail", Drafts: "postponed-msgs", Trash: "Trash"}
	st, err := backend.NewStore(acct, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return env{st, inbox, root}
}

func TestFolders(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(e.root, "saved-messages"), []byte(spool), 0o600)
	os.WriteFile(filepath.Join(e.root, "empty"), nil, 0o600)
	os.WriteFile(filepath.Join(e.root, "notes.txt"), []byte("not mail\n"), 0o600)
	os.MkdirAll(filepath.Join(e.root, "lists", "go"), 0o700)
	os.WriteFile(filepath.Join(e.root, "lists", "go", "nuts"), []byte(spool), 0o600)
	os.WriteFile(filepath.Join(e.root, ".hidden"), []byte(spool), 0o600)
	if err := e.st.CreateFolder(ctx, "sent-mail"); err != nil {
		t.Fatal(err)
	}
	fs, err := e.st.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range fs {
		n := f.Name
		if f.NoSelect {
			n += "/"
		}
		names = append(names, n)
	}
	want := "INBOX empty lists/ lists/go/ lists/go/nuts saved-messages sent-mail"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("folders %q, want %q", got, want)
	}
	if fs[0].Role != mail.RoleInbox || fs[len(fs)-1].Role != mail.RoleSent || !fs[len(fs)-1].RoleSure {
		t.Errorf("roles: %+v", fs)
	}
	st, err := e.st.Status(ctx, "lists/go/nuts")
	if err != nil || st.Messages != 3 || st.Unseen != 3 {
		t.Errorf("status %+v %v", st, err)
	}
	if _, err := e.st.Open(ctx, "../etc/passwd"); err == nil {
		t.Error("opened a path outside the folder collection by a relative name")
	}
	if _, err := e.st.Open(ctx, "nosuch"); !errors.Is(err, mail.ErrNoFolder) {
		t.Errorf("missing folder: %v", err)
	}
	// Any file by its path, as in Pine.
	if st, err := e.st.Open(ctx, filepath.Join(e.root, "saved-messages")); err != nil || st.Count() != 3 {
		t.Errorf("open by path: %v", err)
	}
}

func TestMoveToTrash(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	st, err := e.st.Open(ctx, "INBOX")
	if err != nil || st.Count() != 3 {
		t.Fatalf("open: %v %v", st, err)
	}
	// Trash does not exist yet: it is the account's, so it is made.
	if err := e.st.Move(ctx, "INBOX", st.UIDs[1:2], "Trash"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(e.root, "Trash"))
	if !strings.Contains(string(data), "Two.") {
		t.Fatalf("Trash: %q", data)
	}
	if st2, _ := e.st.Open(ctx, "INBOX"); st2.Count() != 2 {
		t.Errorf("INBOX still lists %d", st2.Count())
	}
	// The spool is written later, or at Close.
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(e.inbox)
	if strings.Contains(string(data), "Two.") || !strings.Contains(string(data), "One.") || !strings.Contains(string(data), "Three.") {
		t.Errorf("spool after Close:\n%s", data)
	}
	// A move to a folder that is not the account's and does not exist
	// fails and removes nothing.
	st, _ = e.st.Open(ctx, "INBOX")
	if err := e.st.Move(ctx, "INBOX", st.UIDs[:1], "nosuch"); err == nil {
		t.Fatal("move to a missing folder worked")
	}
	if st2, _ := e.st.Open(ctx, "INBOX"); st2.Count() != 2 {
		t.Error("failed move removed mail")
	}
}

func TestExpungeOnlyGiven(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	st, _ := e.st.Open(ctx, "INBOX")
	if err := e.st.SetFlags(ctx, "INBOX", st.UIDs, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Expunge(ctx, "INBOX", st.UIDs[:1]); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(e.inbox)
	if strings.Contains(string(data), "One.") || !strings.Contains(string(data), "Two.") || !strings.Contains(string(data), "Three.") {
		t.Errorf("expunge removed the wrong messages:\n%s", data)
	}
	if !strings.Contains(string(data), "X-Status: D") {
		t.Error("deleted flags of the others not written")
	}
	st, _ = e.st.Open(ctx, "INBOX")
	if st.Count() != 2 || !st.Flags[st.UIDs[0]].Has(mail.FlagDeleted) {
		t.Errorf("after expunge: %+v", st)
	}
}

func TestDelayedSync(t *testing.T) {
	old := local.SyncDelay
	local.SyncDelay = 50 * time.Millisecond
	defer func() { local.SyncDelay = old }()
	e := newStore(t)
	ctx := context.Background()
	st, _ := e.st.Open(ctx, "INBOX")
	e.st.SetFlags(ctx, "INBOX", st.UIDs[:1], []mail.Flag{mail.FlagSeen}, true)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(e.inbox); strings.Contains(string(data), "Status: RO") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("flags not written after the delay")
}

func TestAppendAndSearch(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	if err := e.st.Append(ctx, "postponed-msgs", []byte("Subject: draft\n\nbody text\n"), []mail.Flag{mail.FlagDraft}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	st, err := e.st.Open(ctx, "postponed-msgs")
	if err != nil || st.Count() != 1 || !st.Flags[st.UIDs[0]].Has(mail.FlagDraft) {
		t.Fatalf("drafts: %+v %v", st, err)
	}
	envs, err := e.st.Envelopes(ctx, "INBOX", nil)
	if err != nil || len(envs) != 0 {
		t.Fatal(envs, err)
	}
	ist, _ := e.st.Open(ctx, "INBOX")
	envs, _ = e.st.Envelopes(ctx, "INBOX", ist.UIDs)
	if len(envs) != 3 || envs[1].Subject != "two" || envs[1].From[0].Email != "bob@example.com" {
		t.Errorf("envelopes: %+v", envs)
	}
	uids, err := e.st.Search(ctx, "INBOX", mail.Query{Body: "three"})
	if err != nil || len(uids) != 1 || uids[0] != ist.UIDs[2] {
		t.Errorf("search: %v %v", uids, err)
	}
	m, err := e.st.Fetch(ctx, "INBOX", ist.UIDs[0])
	if err != nil || string(m.Raw) != "From: alice@example.com\nSubject: one\n\nOne.\n" {
		t.Errorf("fetch: %q %v", m.Raw, err)
	}
}

func TestWatchSeesDelivery(t *testing.T) {
	e := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan bool, 1)
	go e.st.(mail.Watcher).Watch(ctx, "INBOX", func() { got <- true })
	time.Sleep(200 * time.Millisecond)
	f, _ := os.OpenFile(e.inbox, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\nFrom dave@example.com Wed Dec  9 11:00:00 2026\nSubject: new\n\nNew.\n")
	f.Close()
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no change seen")
	}
}

func TestFolderChanges(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	if err := e.st.CreateFolder(ctx, "a/b"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.CreateFolder(ctx, "a/b"); err == nil {
		t.Error("created twice")
	}
	if err := e.st.RenameFolder(ctx, "a", "c"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Open(ctx, "c/b"); err != nil {
		t.Errorf("renamed folder: %v", err)
	}
	if err := e.st.DeleteFolder(ctx, "c"); err == nil {
		t.Error("deleted a directory that holds a folder")
	}
	if err := e.st.DeleteFolder(ctx, "c/b"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteFolder(ctx, "INBOX"); err == nil {
		t.Error("deleted INBOX")
	}
}

// TestSearchDecoded: the text of a search is found in a base64 body and
// in an encoded name, as an IMAP server finds it.
func TestSearchDecoded(t *testing.T) {
	e := newStore(t)
	ctx := context.Background()
	raws := []string{
		"Subject: a\nContent-Type: text/html\nContent-Transfer-Encoding: base64\n\nPHA+Sm9obiZuYnNwO1NtaXRoPC9wPg==\n",
		"Subject: b\nCc: =?utf-8?q?John_Smith?= <js@example.com>\n\nhello\n",
		"Subject: c\n\nnobody here\n",
	}
	for _, r := range raws {
		if err := e.st.Append(ctx, "postponed-msgs", []byte(r), nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := e.st.Open(ctx, "postponed-msgs")
	uids, err := e.st.Search(ctx, "postponed-msgs", mail.Query{Text: "john smith"})
	if err != nil || len(uids) != 2 || uids[0] != st.UIDs[0] || uids[1] != st.UIDs[1] {
		t.Errorf("search: %v %v (folder %v)", uids, err, st.UIDs)
	}
}
