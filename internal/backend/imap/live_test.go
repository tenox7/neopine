package imap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLive runs the store against a real IMAP server (make itest starts
// Dovecot in Docker). It skips without NEOPINE_TEST_IMAP=host:port.
// It works only in folders it makes (neopine-test-*) and deletes them;
// it reads INBOX and the folder list, and changes nothing else.
//
//	NEOPINE_TEST_IMAP      host:port
//	NEOPINE_TEST_IMAP_TLS  tls (default), starttls or none
//	NEOPINE_TEST_USER      login
//	NEOPINE_TEST_PASS      password
//	NEOPINE_TEST_NO_WATCH  set: the server sends no new-mail notice to a watch (UW imapd)
func TestLive(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	tlsMode := os.Getenv("NEOPINE_TEST_IMAP_TLS")
	if tlsMode == "" {
		tlsMode = "tls"
	}
	acct := &config.Account{Name: "live", Type: "imap", IMAP: addr, IMAPTLS: tlsMode,
		Username: os.Getenv("NEOPINE_TEST_USER"), Insecure: true}
	st, err := backend.NewStore(acct, backend.Env{Credentials: creds{pw: os.Getenv("NEOPINE_TEST_PASS")}})
	if err != nil {
		t.Fatal(err)
	}
	s := st.(*Store)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	delim := "/"
	roles := map[mail.Role]string{}
	for _, f := range folders {
		if f.Role != mail.RoleNone {
			roles[f.Role] = f.Name
			t.Logf("folder %q: role %s (server said: %v)", f.Name, f.Role, f.RoleSure)
		}
		if f.Delim != "" {
			delim = f.Delim
		}
	}
	for _, r := range []mail.Role{mail.RoleInbox, mail.RoleSent, mail.RoleDrafts, mail.RoleTrash} {
		if roles[r] == "" {
			t.Errorf("no %s folder found", r)
		}
	}

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	base := "neopine-test-" + hex.EncodeToString(b)
	a, bb := base+delim+"a", base+delim+"b"
	defer func() {
		for _, f := range []string{a, bb, base + delim + "c", base, base + delim} {
			_ = s.DeleteFolder(context.Background(), f)
		}
	}()
	// The trailing delimiter says the folder will hold folders (RFC 3501):
	// UW's mbox folders hold either mail or folders, not both.
	for _, f := range []string{base + delim, a, bb} {
		if err := s.CreateFolder(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	for _, m := range []string{plainMsg, attachMsg} {
		if err := s.Append(ctx, a, []byte(m), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	fs, err := s.Open(ctx, a)
	if err != nil || fs.Count() != 2 {
		t.Fatalf("open: %v %+v", err, fs)
	}
	other, mine := fs.UIDs[0], fs.UIDs[1]
	envs, err := s.Envelopes(ctx, a, fs.UIDs)
	if err != nil || len(envs) != 2 {
		t.Fatalf("envelopes: %v %d", err, len(envs))
	}
	// The size of a folder is what its messages have together: the same
	// from STATUS (a server with STATUS=SIZE) and from the count.
	var sum int64
	for _, e := range envs {
		sum += e.Size
	}
	if n, err := s.FolderSize(ctx, a); err != nil || n != sum {
		t.Errorf("FolderSize of the open folder: %d %v, its messages have %d", n, err, sum)
	}
	if n, err := s.FolderSize(ctx, bb); err != nil || n != 0 {
		t.Errorf("FolderSize of an empty folder: %d %v", n, err)
	}
	if _, err := s.FolderSize(ctx, base+delim+"none"); err == nil {
		t.Error("FolderSize of a folder that is not there gave no error")
	}
	t.Logf("folder sizes at hand (STATUS=SIZE): %v", s.QuickSize())
	for _, e := range envs {
		switch e.UID {
		case other:
			if e.Subject != "Café time" || e.Attachment {
				t.Errorf("plain message: %+v", e)
			}
		case mine:
			if e.Subject != "report" || !e.Attachment {
				t.Errorf("attachment message: %+v", e)
			}
		}
	}
	m, err := s.Fetch(ctx, a, mine)
	if err != nil || len(m.Raw) == 0 {
		t.Fatalf("fetch: %v", err)
	}

	if err := s.SetFlags(ctx, a, []mail.UID{mine}, []mail.Flag{mail.FlagSeen}, true); err != nil {
		t.Fatal(err)
	}
	if f, err := s.Status(ctx, a); err != nil || f.Messages != 2 || f.Unseen != 1 {
		t.Fatalf("status: %v %+v", err, f)
	}
	// Some servers (Stalwart) index new mail a moment after APPEND: try for 3 s.
	var found []mail.UID
	for try := 0; try < 30; try++ {
		if found, err = s.Search(ctx, a, mail.Query{Subject: "report"}); err != nil || slices.Equal(found, []mail.UID{mine}) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || !slices.Equal(found, []mail.UID{mine}) {
		t.Fatalf("search: %v %v", err, found)
	}

	// Delete safety on a real server: another program flagged a message
	// \Deleted; moving and expunging ours must leave it.
	if err := s.SetFlags(ctx, a, []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Move(ctx, a, []mail.UID{mine}, base+delim+"nosuch"); err == nil {
		t.Fatal("move to a missing folder worked")
	}
	if err := s.Move(ctx, a, []mail.UID{mine}, bb); err != nil && !errors.Is(err, mail.ErrLeftDeleted) {
		t.Fatal(err)
	}
	if f, _ := s.Status(ctx, bb); f.Messages != 1 {
		t.Fatalf("b has %d messages after the move", f.Messages)
	}
	fs, _ = s.Open(ctx, a)
	if !slices.Contains(fs.UIDs, other) {
		t.Fatal("move expunged a message another program flagged")
	}
	bs, err := s.Open(ctx, bb)
	if err != nil || bs.Count() != 1 {
		t.Fatalf("open b: %v %+v", err, bs)
	}
	if err := s.Copy(ctx, bb, bs.UIDs, a); err != nil {
		t.Fatal(err)
	}
	fs, _ = s.Open(ctx, a)
	var copied mail.UID
	for _, u := range fs.UIDs {
		if u != other && u != mine {
			copied = u
		}
	}
	if err := s.SetFlags(ctx, a, []mail.UID{copied}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	err = s.Expunge(ctx, a, []mail.UID{copied})
	fs, _ = s.Open(ctx, a)
	if !slices.Contains(fs.UIDs, other) {
		t.Fatal("expunge removed a message it was not given")
	}
	if err == nil && slices.Contains(fs.UIDs, copied) {
		t.Fatal("expunge said yes, but the message is there")
	}
	t.Logf("expunge of one message: %v", err)

	// New mail while watching (IDLE, or polling).
	wctx, wcancel := context.WithCancel(ctx)
	changed := make(chan struct{}, 10)
	done := make(chan error, 1)
	go func() { done <- s.Watch(wctx, bb, func() { changed <- struct{}{} }) }()
	time.Sleep(time.Second)
	if err := s.Append(ctx, bb, []byte(plainMsg), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(40 * time.Second):
		if os.Getenv("NEOPINE_TEST_NO_WATCH") != "" {
			// UW imapd checks for new mail only in read-write sessions.
			t.Log("watch: no change reported (NEOPINE_TEST_NO_WATCH: expected)")
		} else {
			t.Error("watch: no change reported")
		}
	}
	wcancel()
	if err := <-done; err != nil {
		t.Error(err)
	}

	if err := s.RenameFolder(ctx, bb, base+delim+"c"); err != nil {
		t.Fatal(err)
	}
	if f, err := s.Status(ctx, base+delim+"c"); err != nil || f.Messages != 2 {
		t.Fatalf("renamed folder: %v %+v", err, f)
	}
}
