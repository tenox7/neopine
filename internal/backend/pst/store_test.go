package pst

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	pstfile "github.com/tenox7/neopine/internal/pst"
	"github.com/tenox7/neopine/internal/pst/psttest"
)

var ctx = context.Background()

// store writes a test file and opens it.
func store(t *testing.T, f *psttest.File, o psttest.Options) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.pst")
	if err := os.WriteFile(path, psttest.Build(f, o), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := New(&config.Account{Name: "t", Type: "pst", Path: path}, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*Store), path
}

func sum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestFolders(t *testing.T) {
	st, _ := store(t, psttest.Sample(), psttest.Options{})
	list, err := st.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range list {
		got = append(got, strings.Join([]string{f.Name, string(f.Role), f.Leaf()}, "|")+"|"+strings.Repeat("m", f.Messages)+strings.Repeat("u", f.Unseen))
	}
	want := []string{"INBOX|inbox|INBOX|mmmmmu", "INBOX/Projects||Projects|m", "Sent Items|sent|Sent Items|m", "Calendar||Calendar|m", "Deleted Items|trash|Deleted Items|"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("folders:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, name := range []string{"INBOX", "inbox", "INBOX/Projects", "sent items"} {
		if _, err := st.Status(ctx, name); err != nil {
			t.Errorf("Status(%q): %v", name, err)
		}
	}
	if _, err := st.Status(ctx, "Nothing"); !errors.Is(err, mail.ErrNoFolder) {
		t.Errorf("a folder that is not there: %v", err)
	}
}

// parsed fetches a message by its subject.
func parsed(t *testing.T, st *Store, folder, subject string) (*mail.Message, *msg.Parsed) {
	t.Helper()
	state, err := st.Open(ctx, folder)
	if err != nil {
		t.Fatal(err)
	}
	envs, err := st.Envelopes(ctx, folder, state.UIDs)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Subject == subject {
			m, err := st.Fetch(ctx, folder, e.UID)
			if err != nil {
				t.Fatal(err)
			}
			p, _ := msg.Parse(m.Raw, msg.Options{})
			return m, p
		}
	}
	t.Fatalf("no message %q in %s", subject, folder)
	return nil, nil
}

func TestIndex(t *testing.T) {
	st, _ := store(t, psttest.Sample(), psttest.Options{})
	state, err := st.Open(ctx, "INBOX")
	if err != nil || len(state.UIDs) != 5 || !state.ReadOnly {
		t.Fatalf("open: %+v, %v", state, err)
	}
	envs, _ := st.Envelopes(ctx, "INBOX", state.UIDs)
	var got []string
	for _, e := range envs {
		fl := ""
		for _, f := range []mail.Flag{mail.FlagSeen, mail.FlagFlagged, mail.FlagAnswered} {
			if e.Flags.Has(f) {
				fl += string(f)
			}
		}
		at := ""
		if e.Attachment {
			at = " +file"
		}
		got = append(got, e.Date.Format("01-02")+" "+e.FromDisplay()+": "+e.Subject+" "+fl+at)
	}
	// Oldest first.
	want := []string{`01-02 Ann Example: Welcome \Seen`, `02-10 Builder, Bob: Report \Flagged +file`,
		"03-05 Erin Exchange: Café déjà vu \\Seen\\Answered", `03-06 Ann Example: Fwd: inner \Seen +file`, `03-07 Ann Example: Rich text only \Seen`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("index:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Each item is a normal message: header, text, HTML, files.
func TestFetch(t *testing.T) {
	for _, o := range []psttest.Options{{}, {ANSI: true, Crypt: 1}, {Block: 200}} {
		st, path := store(t, psttest.Sample(), o)
		before := sum(t, path)

		m, p := parsed(t, st, "INBOX", "Welcome")
		if mail.FormatDisplay(p.From) != "Ann Example <ann@example.org>" || mail.FormatDisplay(p.To) != "You <you@example.net>" ||
			p.MessageID != "welcome@example.org" || !p.Date.Equal(psttest.Day(1, 2)) {
			t.Errorf("Welcome: from %v to %v id %q date %v", p.From, p.To, p.MessageID, p.Date)
		}
		if !strings.Contains(p.Text, "this is the plain text") || !strings.Contains(p.HTML, "<b>HTML</b>") || len(p.Attachments) != 0 {
			t.Errorf("Welcome: text %q html %q, %d attachments", p.Text, p.HTML, len(p.Attachments))
		}
		if mail.FormatDisplay(m.Envelope.From) != "Ann Example <ann@example.org>" || m.Envelope.Size != int64(len(m.Raw)) {
			t.Errorf("Welcome: envelope %+v", m.Envelope)
		}
		// The same item gives the same bytes each time.
		if again, _ := st.Fetch(ctx, "INBOX", m.Envelope.UID); !bytes.Equal(again.Raw, m.Raw) {
			t.Error("two reads of one message differ")
		}

		// A sender with no internet address; a file; a picture of the HTML.
		_, p = parsed(t, st, "INBOX", "Report")
		if got := p.HeaderValue("From"); got != `"Builder, Bob"` {
			t.Errorf("Report: From %q", got)
		}
		if got := p.HeaderValue("Cc"); got != `"Dave Copy" <dave@example.org>` {
			t.Errorf("Report: Cc %q", got)
		}
		if len(p.Attachments) != 2 || p.Attachments[0].Name() != "pic.png" || p.Attachments[1].Name() != "report.pdf" {
			t.Fatalf("Report: attachments %v", partNames(p.Attachments))
		}
		pic, pdf := p.Attachments[0], p.Attachments[1]
		if pic.ContentID != "pic1@example" || pic.Type != "image/png" || pic.Disposition != "inline" || !bytes.Equal(pic.Body, psttest.Bytes(300, 2)) || p.PartByCID("pic1@example") != pic {
			t.Errorf("Report: picture %+v", pic)
		}
		if pdf.Type != "application/pdf" || pdf.Disposition != "attachment" || !bytes.Equal(pdf.Body, psttest.Bytes(20000, 1)) {
			t.Errorf("Report: file %s %s, %d bytes", pdf.Type, pdf.Disposition, len(pdf.Body))
		}

		// The header the message came with stays, but for its MIME lines.
		m, p = parsed(t, st, "INBOX", "Café déjà vu")
		head := string(m.Raw[:bytes.Index(m.Raw, []byte("\r\n\r\n"))])
		for _, want := range []string{"Received: from mx.example.org", "X-Kept: yes", "Message-ID: <cafe@example.org>", "Content-Type: text/plain; charset=utf-8"} {
			if !strings.Contains(head, want) {
				t.Errorf("stored header: no %q in\n%s", want, head)
			}
		}
		for _, not := range []string{"old-boundary", "multipart/mixed"} {
			if strings.Contains(head, not) {
				t.Errorf("stored header: %q stays in\n%s", not, head)
			}
		}
		if strings.Count(head, "MIME-Version:") != 1 || strings.Count(head, "Subject:") != 1 || mail.FormatDisplay(p.From) != "Erin Exchange <erin@example.org>" {
			t.Errorf("stored header:\n%s", head)
		}
		if !strings.Contains(p.Text, "Text with a stored header.") {
			t.Errorf("stored header: text %q", p.Text)
		}

		// A message in a message.
		_, p = parsed(t, st, "INBOX", "Fwd: inner")
		if len(p.Attachments) != 1 || p.Attachments[0].Type != "message/rfc822" {
			t.Fatalf("Fwd: attachments %v", partNames(p.Attachments))
		}
		in, _ := msg.Parse(p.Attachments[0].Body, msg.Options{})
		if in.Subject != "Inner message" || mail.FormatDisplay(in.From) != "Carol Inner <carol@example.org>" || !strings.Contains(in.Text, "the inner text") ||
			len(in.Attachments) != 1 || in.Attachments[0].Name() != "inner.txt" || string(in.Attachments[0].Body) != "inner file\n" {
			t.Errorf("inner message: %q from %v, text %q, attachments %v", in.Subject, in.From, in.Text, partNames(in.Attachments))
		}

		// RTF only.
		_, p = parsed(t, st, "INBOX", "Rich text only")
		if !strings.Contains(p.Text, "first line\nsecond line") {
			t.Errorf("RTF: text %q", p.Text)
		}

		// The sender's own copy names the hidden recipients.
		_, p = parsed(t, st, "Sent Items", "Re: Welcome")
		if p.HeaderValue("Bcc") != `"Hidden Reader" <hidden@example.org>` || mail.FormatDisplay(p.To) != "Ann Example <ann@example.org>" {
			t.Errorf("sent: to %v bcc %q", p.To, p.HeaderValue("Bcc"))
		}

		// Not mail: the class says what it is.
		_, p = parsed(t, st, "Calendar", "Meeting")
		if p.HeaderValue("X-Outlook-Class") != "IPM.Appointment" || !strings.Contains(p.Text, "In room 1.") {
			t.Errorf("appointment: class %q text %q", p.HeaderValue("X-Outlook-Class"), p.Text)
		}

		if sum(t, path) != before {
			t.Fatal("the file changed")
		}
	}
}

func partNames(parts []*msg.Part) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p.Type+" "+p.Name())
	}
	return out
}

// No call changes the file. Marks last for the session.
func TestReadOnly(t *testing.T) {
	st, path := store(t, psttest.Sample(), psttest.Options{})
	before := sum(t, path)
	state, _ := st.Open(ctx, "INBOX")
	all := state.UIDs
	var unread mail.UID
	for _, uid := range all {
		if !state.Flags[uid].Has(mail.FlagSeen) {
			unread = uid
		}
	}
	for what, err := range map[string]error{
		"Copy":         st.Copy(ctx, "INBOX", all, "Sent Items"),
		"Move":         st.Move(ctx, "INBOX", all, "Sent Items"),
		"Expunge":      st.Expunge(ctx, "INBOX", all),
		"Append":       st.Append(ctx, "INBOX", []byte("Subject: x\r\n\r\nx\r\n"), nil, time.Now()),
		"CreateFolder": st.CreateFolder(ctx, "New"),
		"DeleteFolder": st.DeleteFolder(ctx, "Sent Items"),
		"RenameFolder": st.RenameFolder(ctx, "Sent Items", "Old"),
		"mark deleted": st.SetFlags(ctx, "INBOX", all, []mail.Flag{mail.FlagDeleted}, true),
	} {
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if !st.ReadOnly() {
		t.Error("ReadOnly")
	}
	// A message that was read shows as read, in this session.
	if err := st.SetFlags(ctx, "INBOX", []mail.UID{unread}, []mail.Flag{mail.FlagSeen}, true); err != nil {
		t.Fatal(err)
	}
	state, _ = st.Open(ctx, "INBOX")
	if !state.Flags[unread].Has(mail.FlagSeen) || state.Flags[unread].Has(mail.FlagDeleted) {
		t.Errorf("flags after the mark: %v", state.Flags[unread])
	}
	if f, _ := st.Status(ctx, "INBOX"); f.Unseen != 0 || f.Messages != 5 {
		t.Errorf("status after the mark: %+v", f)
	}
	if err := st.SetFlags(ctx, "INBOX", []mail.UID{unread}, []mail.Flag{mail.FlagSeen}, false); err != nil {
		t.Fatal(err)
	}
	if state, _ = st.Open(ctx, "INBOX"); state.Flags[unread].Has(mail.FlagSeen) {
		t.Error("the mark did not go")
	}
	st.Close()
	if sum(t, path) != before {
		t.Fatal("the file changed")
	}
	// A new session has the marks of the file again.
	st2, _ := New(&config.Account{Name: "t", Type: "pst", Path: path}, backend.Env{})
	defer st2.Close()
	if f, err := st2.Status(ctx, "INBOX"); err != nil || f.Unseen != 1 {
		t.Errorf("a new session: %+v, %v", f, err)
	}
}

func TestSearch(t *testing.T) {
	st, _ := store(t, psttest.Sample(), psttest.Options{})
	subjects := func(q mail.Query) string {
		uids, err := st.Search(ctx, "INBOX", q)
		if err != nil {
			t.Fatal(err)
		}
		envs, _ := st.Envelopes(ctx, "INBOX", uids)
		var out []string
		for _, e := range envs {
			out = append(out, e.Subject)
		}
		return strings.Join(out, ", ")
	}
	for _, c := range []struct {
		q    mail.Query
		want string
	}{
		{mail.Query{Subject: "report"}, "Report"},
		{mail.Query{From: "builder"}, "Report"},
		{mail.Query{From: "erin@example.org"}, "Café déjà vu"},
		{mail.Query{To: "dave"}, "Report"},
		{mail.Query{Body: "stored header"}, "Café déjà vu"},
		{mail.Query{Text: "report.pdf"}, "Report"},
		{mail.Query{Text: "second line"}, "Rich text only"},
		{mail.Query{Unseen: true}, "Report"},
		{mail.Query{Flagged: true}, "Report"},
		{mail.Query{Since: psttest.Day(3, 6)}, "Fwd: inner, Rich text only"},
		{mail.Query{Before: psttest.Day(2, 1)}, "Welcome"},
		{mail.Query{Deleted: true}, ""},
		{mail.Query{Subject: "nothing like it"}, ""},
	} {
		if got := subjects(c.q); got != c.want {
			t.Errorf("%+v: %q, want %q", c.q, got, c.want)
		}
	}
}

// INBOX is the Inbox with mail: some files have an empty one at the top
// and the mail of a person below it.
func TestInboxBelow(t *testing.T) {
	file := &psttest.File{Folders: []*psttest.Folder{
		{Name: "Inbox"},
		{Name: "person", Folders: []*psttest.Folder{
			{Name: "Inbox", Messages: []*psttest.Message{{Subject: "the mail", Date: psttest.Day(1, 1)}}},
		}},
	}}
	st, _ := store(t, file, psttest.Options{})
	list, _ := st.Folders(ctx)
	var names []string
	for _, f := range list {
		names = append(names, f.Name+"="+string(f.Role))
	}
	if got := strings.Join(names, " "); got != "Inbox= person= person/Inbox=inbox" {
		t.Errorf("folders: %s", got)
	}
	state, err := st.Open(ctx, "INBOX")
	if err != nil || len(state.UIDs) != 1 || state.Name != "person/Inbox" {
		t.Errorf("INBOX: %+v, %v", state, err)
	}
	// Two folders of one name; a name with the "/" of the paths.
	file = &psttest.File{Folders: []*psttest.Folder{{Name: "a/b"}, {Name: "a_b"}, {Name: "A_B"}, {Name: ""}}}
	st, _ = store(t, file, psttest.Options{})
	list, _ = st.Folders(ctx)
	names = nil
	for _, f := range list {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, "|"); got != "a_b|a_b (2)|A_B (3)|(no name)" {
		t.Errorf("names: %s", got)
	}
}

func TestNoFile(t *testing.T) {
	if _, err := New(&config.Account{Name: "t", Type: "pst"}, backend.Env{}); err == nil {
		t.Error("no path: no error")
	}
	dir := t.TempDir()
	st, _ := New(&config.Account{Name: "t", Type: "pst", Path: filepath.Join(dir, "none.pst")}, backend.Env{})
	if err := st.Connect(ctx); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}
	other := filepath.Join(dir, "text.pst")
	os.WriteFile(other, bytes.Repeat([]byte("not an Outlook file\n"), 100), 0o644)
	st, _ = New(&config.Account{Name: "t", Type: "pst", Path: other}, backend.Env{})
	if err := st.Connect(ctx); !errors.Is(err, pstfile.ErrFormat) {
		t.Errorf("another kind of file: %v", err)
	}
	if _, err := st.Folders(ctx); err == nil {
		t.Error("Folders of a bad file: no error")
	}
}

// Text of the file cannot add header lines or break the parts.
func TestHostileText(t *testing.T) {
	evil := "x\r\nBcc: evil@example.org\r\n\r\nbody"
	m := &pstfile.Message{
		Class: "IPM.Note" + evil, Subject: "subject" + evil, MessageID: "<id>" + evil, InReplyTo: evil, References: evil,
		From:       pstfile.Address{Name: "Name" + evil, Email: "a@example.org" + evil},
		Recipients: []pstfile.Recipient{{Kind: pstfile.To, Address: pstfile.Address{Name: evil, Email: "b@example.org"}}, {Kind: pstfile.Cc, Address: pstfile.Address{Name: evil}}},
		Text:       "the text\n--=_NeoPine_00000001_1--\n",
		HTML:       "<p>html</p>",
		Attachments: []pstfile.Attachment{
			{Name: "a\r\nX-Evil: 1\r\n\r\n.txt", Type: "text/plain\r\nX-Evil: 2", ContentID: "c\r\nX-Evil: 3", Data: []byte("file one")},
			{Name: `..\..\"quoted"; x=y/z.bin`, Type: "multipart/mixed", Data: []byte("file two")},
			{Name: strings.Repeat("n", 5000) + ".txt", Data: []byte("file three")},
		},
	}
	raw := build(1, m)
	head := string(raw[:bytes.Index(raw, []byte("\r\n\r\n"))])
	for _, line := range strings.Split(head, "\r\n") {
		key, _, _ := strings.Cut(line, ":")
		switch strings.ToLower(key) {
		case "bcc", "x-evil":
			t.Errorf("a header line from the text of the file: %q", line)
		}
	}
	p, _ := msg.Parse(raw, msg.Options{})
	if !strings.Contains(p.Text, "the text") || p.HTML != "<p>html</p>" {
		t.Errorf("text %q html %q", p.Text, p.HTML)
	}
	if len(p.Attachments) != 3 || string(p.Attachments[0].Body) != "file one" || string(p.Attachments[1].Body) != "file two" || string(p.Attachments[2].Body) != "file three" {
		t.Fatalf("attachments: %v", partNames(p.Attachments))
	}
	if p.Attachments[0].Type != "text/plain" && p.Attachments[0].Type != "application/octet-stream" {
		t.Errorf("type %q", p.Attachments[0].Type)
	}
	if p.Attachments[1].Type != "application/octet-stream" || p.Attachments[1].Name() != "z.bin" {
		t.Errorf("second: %s %q", p.Attachments[1].Type, p.Attachments[1].Name())
	}
	for _, a := range p.Attachments {
		if a.Type == "x-evil" || strings.Contains(a.ContentID, "\n") || len(a.Name()) > 255 {
			t.Errorf("attachment %+v", a)
		}
	}
	// A stored header: lines that are no fields go, its people with
	// Exchange addresses are told from the properties.
	m = &pstfile.Message{Subject: "s", From: pstfile.Address{Name: "Last, First"},
		Recipients: []pstfile.Recipient{{Kind: pstfile.To, Address: pstfile.Address{Name: "To, Name"}}},
		Headers: "Microsoft Mail Internet Headers Version 2.0\r\nReceived: by x\r\n\twith y\r\nnot a field\r\n\tits tail\r\n" +
			"From: <Last>,\"First\" </O=EX/CN=A>\r\nTo: <To>,\r\n\t\"Name\" </O=EX/CN=B>\r\nX-After: 1\r\n\r\nBcc: body@example.org\r\n",
		Text: "t"}
	raw = build(2, m)
	head = string(raw[:bytes.Index(raw, []byte("\r\n\r\n"))])
	want := "Received: by x\r\n\twith y\r\nX-After: 1\r\nFrom: \"Last, First\"\r\nTo: \"To, Name\"\r\nSubject: s\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable"
	if head != want {
		t.Errorf("header:\n%q\nwant:\n%q", head, want)
	}
}

// A damaged file through the whole store: every message that still
// reads becomes mail that parses. No panic, no endless work.
// NEOPINE_PST_DAMAGE=N tries N damaged files (default 300).
func TestDamagedStore(t *testing.T) {
	rounds := 300
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_PST_DAMAGE")); err == nil {
		rounds = n
	}
	good := psttest.Build(psttest.Sample(), psttest.Options{Crypt: 1})
	path := filepath.Join(t.TempDir(), "damaged.pst")
	r := rand.New(rand.NewPCG(7, uint64(rounds)))
	read := 0
	for i := 0; i < rounds; i++ {
		b := append([]byte(nil), good...)
		for k := 0; k < 1+r.IntN(6); k++ {
			at := 0x4400 + r.IntN(len(b)-0x4400-8)
			switch r.IntN(3) {
			case 0:
				b[at] = byte(r.IntN(256))
			case 1:
				copy(b[at:at+4], []byte{0xFF, 0xFF, 0xFF, 0x7F})
			case 2:
				copy(b[at:min(len(b), at+r.IntN(300))], b[r.IntN(len(b)):])
			}
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		st, _ := New(&config.Account{Name: "t", Type: "pst", Path: path}, backend.Env{})
		folders, err := st.Folders(ctx)
		if err != nil {
			st.Close()
			continue
		}
		for _, fo := range folders {
			state, err := st.Open(ctx, fo.Name)
			if err != nil {
				continue
			}
			st.Envelopes(ctx, fo.Name, state.UIDs)
			st.Search(ctx, fo.Name, mail.Query{Text: "report"})
			for _, uid := range state.UIDs {
				m, err := st.Fetch(ctx, fo.Name, uid)
				if err != nil {
					continue
				}
				if p, _ := msg.Parse(m.Raw, msg.Options{}); p == nil {
					t.Fatalf("round %d: a message does not parse", i)
				}
				read++
			}
		}
		st.Close()
	}
	if read < rounds {
		t.Errorf("%d damaged files gave only %d messages: the damage is too hard for this test", rounds, read)
	}
}

// TestFolderSize: the size of a folder is the sum the file gives for its
// messages, the same before and after the folder was opened, and the
// file does not change.
func TestFolderSize(t *testing.T) {
	st, path := store(t, psttest.Sample(), psttest.Options{})
	before := sum(t, path)
	var fs mail.FolderSizer = st
	if !fs.QuickSize() {
		t.Fatal("no quick sizes")
	}
	closed, err := fs.FolderSize(ctx, "INBOX")
	if err != nil || closed <= 0 {
		t.Fatalf("INBOX: %d %v", closed, err)
	}
	o, err := st.Open(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	envs, err := st.Envelopes(ctx, "INBOX", o.UIDs)
	if err != nil {
		t.Fatal(err)
	}
	var want int64
	for _, e := range envs {
		want += e.Size
	}
	if open, err := fs.FolderSize(ctx, "INBOX"); err != nil || open != closed || open != want {
		t.Fatalf("INBOX: %d before it was opened, %d after (%v), the messages have %d", closed, open, err, want)
	}
	if n, err := fs.FolderSize(ctx, "Deleted Items"); err != nil || n != 0 {
		t.Fatalf("an empty folder: %d %v", n, err)
	}
	if _, err := fs.FolderSize(ctx, "NoSuch"); err == nil {
		t.Fatal("a folder that is not there has a size")
	}
	if sum(t, path) != before {
		t.Fatal("the file changed")
	}
}
