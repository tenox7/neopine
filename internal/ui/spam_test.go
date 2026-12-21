package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Tests of the ! key: report spam, and not spam (spam.go).

// envIn finds a message of a folder by its subject, straight from the
// store. nil: the folder has no such message.
func (ta *testApp) envIn(folder, subject string) *mail.Envelope {
	ta.t.Helper()
	ctx := context.Background()
	envs, err := ta.ac.Store.Envelopes(ctx, folder, ta.uids(folder))
	if err != nil {
		ta.t.Fatal(err)
	}
	for _, e := range envs {
		if e != nil && e.Subject == subject {
			return e
		}
	}
	return nil
}

// subject is the subject of the message under the cursor.
func (ta *testApp) subject() string {
	ta.t.Helper()
	e := ta.a.folder.EnvAt(ta.a.folder.cur)
	if e == nil || e.Subject == "" {
		ta.t.Fatal("no message under the cursor")
	}
	return e.Subject
}

func (ta *testApp) openFolder(name string) {
	ta.t.Helper()
	ta.run(ta.a.openCmd(ta.ac, name, false, true))
	if ta.a.folder.name != name {
		ta.t.Fatalf("%s did not open (status %q)", name, ta.a.status)
	}
}

func hasKey(keys []Key, label, name string) bool {
	for _, k := range keys {
		if k.Label == label && k.Name == name {
			return true
		}
	}
	return false
}

// ! in a folder: the message gets $Junk and goes to Junk. ! in Junk: it
// gets $NotJunk, loses $Junk and $Phishing, and goes to INBOX.
func TestSpamReport(t *testing.T) {
	ta := newTestApp(t, "")
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	subj := ta.subject()
	if !hasKey(ta.a.top().Keys(ta.a), "!", "Spam") {
		t.Error("the key menu of the index has no ! Spam")
	}
	ta.key("!")
	ta.want("INBOX", inbox-1)
	ta.want("Junk", junk+1)
	ta.wantShown(inbox - 1)
	ta.wantStatus("1 message moved to Junk as spam")
	e := ta.envIn("Junk", subj)
	if e == nil || !e.Flags.Has(mail.FlagJunk) || e.Flags.Has(mail.FlagNotJunk) {
		t.Fatalf("the message in Junk: %+v", e)
	}
	if ta.envIn("INBOX", subj) != nil {
		t.Fatal("the message is in INBOX too")
	}

	// A server marked it as phishing: "not spam" takes that away too.
	ctx := context.Background()
	if err := ta.ac.Store.SetFlags(ctx, "Junk", []mail.UID{e.UID}, []mail.Flag{mail.FlagPhishing}, true); err != nil {
		t.Fatal(err)
	}
	ta.openFolder("Junk")
	if !hasKey(ta.a.top().Keys(ta.a), "!", "NotSpam") {
		t.Error("the key menu in Junk has no ! NotSpam")
	}
	ta.subjectAt(subj)
	ta.key("!")
	ta.want("Junk", junk)
	ta.want("INBOX", inbox)
	ta.wantStatus("1 message moved to INBOX as not spam")
	e = ta.envIn("INBOX", subj)
	if e == nil || !e.Flags.Has(mail.FlagNotJunk) || e.Flags.Has(mail.FlagJunk) || e.Flags.Has(mail.FlagPhishing) {
		t.Fatalf("the message back in INBOX: %+v", e)
	}
}

// The report waits as D and V do: U takes it back, and the server is
// told nothing before the wait ends.
func TestSpamUndo(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	subj := ta.subject()
	uid := ta.cur()
	ta.key("!")
	ta.wantShown(inbox - 1)
	ta.want("INBOX", inbox)
	ta.want("Junk", junk)
	if e := ta.envIn("INBOX", subj); e == nil || e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the server has the mark before the wait ended: %+v", e)
	}
	if hint := ta.a.movesHint(); hint != "1 message waits for Junk as spam. U undoes the last !" {
		t.Fatalf("the waiting line is %q", hint)
	}
	ta.key("u")
	ta.wantShown(inbox)
	if ta.cur() != uid {
		t.Error("the cursor is not on the message that came back")
	}
	ta.tick()
	ta.want("INBOX", inbox)
	ta.want("Junk", junk)
	if e := ta.envIn("INBOX", subj); e == nil || e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("after U the message has the mark: %+v", e)
	}
	// Again, and the wait ends.
	ta.key("!")
	ta.tick()
	ta.want("INBOX", inbox-1)
	ta.want("Junk", junk+1)
	if e := ta.envIn("Junk", subj); e == nil || !e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the message in Junk: %+v", e)
	}
}

// Marked messages are all reported. A V to the Junk folder in the same
// wait is a plain move: its message gets no mark.
func TestSpamMarkedAndPlainMove(t *testing.T) {
	ta := newTestApp(t, undoOn)
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	ta.key("home") // the cursor starts on the newest message, the last one
	moved := ta.subject()
	ta.key("v")
	ta.typeText("Junk") // with Return
	var spam []string
	for i := 0; i < 3; i++ {
		spam = append(spam, ta.subject())
		ta.key(":")
	}
	ta.key("!")
	ta.wantShown(inbox - 4)
	ta.want("Junk", junk)
	ta.tick()
	ta.want("INBOX", inbox-4)
	ta.want("Junk", junk+4)
	for _, s := range spam {
		if e := ta.envIn("Junk", s); e == nil || !e.Flags.Has(mail.FlagJunk) {
			t.Errorf("%q in Junk: %+v", s, e)
		}
	}
	if e := ta.envIn("Junk", moved); e == nil || e.Flags.Has(mail.FlagJunk) {
		t.Errorf("the message of V has the spam mark: %+v", e)
	}
}

// No Junk folder is known: nothing moves before the user chose one, and
// NeoPine does not take a folder only for its name.
func TestSpamNoJunkFolder(t *testing.T) {
	ta := newTestApp(t, "")
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	unsure := func() {
		for i := range ta.ac.Folders {
			ta.ac.Folders[i].RoleSure = false // the role is a guess from the name
		}
	}
	unsure()
	if got := ta.ac.JunkFolder(); got != "" {
		t.Fatalf("a guessed Junk folder is used: %q", got)
	}
	ta.key("!")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, `Use "Junk" as Junk?`) {
		t.Fatalf("no question (status %q)", ta.a.status)
	}
	ta.key("n")
	ta.want("INBOX", inbox)
	ta.want("Junk", junk)
	if ta.ac.Cfg.Junk != "" {
		t.Fatalf("N saved a Junk folder: %q", ta.ac.Cfg.Junk)
	}
	unsure()
	subj := ta.subject()
	ta.key("!")
	ta.key("y")
	ta.want("INBOX", inbox-1)
	ta.want("Junk", junk+1)
	if e := ta.envIn("Junk", subj); e == nil || !e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the message in Junk: %+v", e)
	}
	// The choice is in the config file.
	cfg, err := config.Load(config.DefaultPath())
	if err != nil || len(cfg.Accounts) != 1 || cfg.Accounts[0].Junk != "Junk" {
		t.Fatalf("the config: %v %+v", err, cfg)
	}

	// A Junk folder of the config that is not on the server.
	ta.ac.Cfg.Junk = "No Such Folder"
	ta.key("!")
	ta.want("INBOX", inbox-1)
	if !ta.a.statusErr || !strings.Contains(ta.a.status, `Folder "No Such Folder" is not on the server`) {
		t.Fatalf("status %q", ta.a.status)
	}
}

// In Pine's model nothing leaves a folder before X: a copy goes to Junk
// and the original is marked deleted, as V does it.
func TestSpamMarkModel(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	subj := ta.subject()
	uid := ta.cur()
	ta.key("!")
	ta.want("INBOX", inbox)
	ta.want("Junk", junk+1)
	ta.wantStatus("1 message copied to Junk as spam and marked deleted")
	if e := ta.envIn("INBOX", subj); e == nil || !e.Flags.Has(mail.FlagDeleted) || !e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the original: %+v", e)
	}
	if e := ta.envIn("Junk", subj); e == nil || !e.Flags.Has(mail.FlagJunk) || e.Flags.Has(mail.FlagDeleted) {
		t.Fatalf("the copy: %+v", e)
	}
	if !ta.a.folder.Flags(uid).Has(mail.FlagDeleted) {
		t.Error("the index does not show the original as deleted")
	}
}

// In the message text ! goes on to the next message, as D does. When
// nothing was done it stays.
func TestSpamViewer(t *testing.T) {
	ta := newTestApp(t, "")
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	subj := ta.subject()
	next := ta.a.folder.UIDAt(ta.a.folder.cur + 1)
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("top screen is %T", ta.a.top())
	}
	if !hasKey(v.Keys(ta.a), "!", "Spam") {
		t.Error("the key menu of the viewer has no ! Spam")
	}
	ta.key("!")
	ta.want("INBOX", inbox-1)
	ta.want("Junk", junk+1)
	if e := ta.envIn("Junk", subj); e == nil || !e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the message in Junk: %+v", e)
	}
	v, ok = ta.a.top().(*ViewerScreen)
	if !ok || v.uid != next {
		t.Fatalf("after !: top screen %T, message %v, want %d", ta.a.top(), v, next)
	}
	// A Junk folder that is not there: nothing is done, the message stays.
	ta.ac.Cfg.Junk = "No Such Folder"
	ta.key("!")
	if v2, ok := ta.a.top().(*ViewerScreen); !ok || v2.uid != next || !ta.a.statusErr {
		t.Fatalf("after a ! that did nothing: %T, status %q", ta.a.top(), ta.a.status)
	}
	ta.want("INBOX", inbox-1)
	// The last message of a folder: back to the index.
	ta.ac.Cfg.Junk = ""
	ta.key("<")
	f := ta.a.folder
	f.cur = f.Count() - 1
	ta.key("enter")
	ta.key("!")
	if _, ok := ta.a.top().(*IndexScreen); !ok {
		t.Fatalf("after ! on the last message: %T", ta.a.top())
	}
	ta.want("INBOX", inbox-2)
}

// The folder pane has no ! (it has no commands for messages), and a file
// of Outlook cannot be changed.
func TestSpamRefused(t *testing.T) {
	ta := newTestApp(t, "folder_pane = true\n")
	inbox := len(ta.uids("INBOX"))
	ta.key("<") // the keys go to the folder pane
	if s := ta.a.top().(*IndexScreen); !s.inFolders {
		t.Fatal("the keys did not go to the folder pane")
	}
	ta.key("!")
	ta.want("INBOX", inbox)
	if !ta.a.statusErr || !strings.Contains(ta.a.status, `Command "!" is for messages`) {
		t.Fatalf("status %q", ta.a.status)
	}

	pa, path := pstApp(t, true)
	sum := fileSum(t, path)
	n := pa.a.folder.Count()
	pa.key("!")
	if pa.a.folder.Count() != n || !pa.a.statusErr || pa.a.prompt != nil {
		t.Fatalf("! in an Outlook data file: %d of %d shown, status %q", pa.a.folder.Count(), n, pa.a.status)
	}
	if fileSum(t, path) != sum {
		t.Fatal("the file changed")
	}
}

// noKeywords is a server that takes the system flags only.
type noKeywords struct{ mail.Store }

func (s noKeywords) SetFlags(ctx context.Context, folder string, uids []mail.UID, fl []mail.Flag, add bool) error {
	for _, f := range fl {
		if !strings.HasPrefix(string(f), `\`) {
			return errors.New("NO keywords are not permitted\r\nsecond line")
		}
	}
	return s.Store.SetFlags(ctx, folder, uids, fl, add)
}

// A server that takes no keywords still gets the move, and NeoPine says
// that the mark is not there.
func TestSpamNoKeywords(t *testing.T) {
	ta := newTestApp(t, "")
	ta.ac.Store = noKeywords{ta.ac.Store}
	inbox, junk := len(ta.uids("INBOX")), len(ta.uids("Junk"))
	subj := ta.subject()
	ta.key("!")
	ta.want("INBOX", inbox-1)
	ta.want("Junk", junk+1)
	if ta.a.statusErr || ta.a.status != "1 message moved to Junk as spam. The server did not take the mark (NO keywords are not permitted)" {
		t.Fatalf("status %q (error %v)", ta.a.status, ta.a.statusErr)
	}
	if e := ta.envIn("Junk", subj); e == nil || e.Flags.Has(mail.FlagJunk) {
		t.Fatalf("the message in Junk: %+v", e)
	}
}

// The keywords of each report, and the rule that a message never has
// $Junk and $NotJunk together.
func TestSpamFlags(t *testing.T) {
	for _, k := range []spamKind{spamJunk, spamNotJunk} {
		set, unset := k.flags()
		if len(set) != 1 || len(unset) == 0 {
			t.Fatalf("%d: %v %v", k, set, unset)
		}
		both := map[mail.Flag]bool{mail.FlagJunk: true, mail.FlagNotJunk: true}
		delete(both, set[0])
		for _, f := range unset {
			delete(both, f)
		}
		if len(both) != 0 {
			t.Errorf("%d: a message can keep %v with %v", k, both, set)
		}
	}
	if set, unset := spamNone.flags(); set != nil || unset != nil {
		t.Error("a plain move sets keywords")
	}
	if mail.FlagJunk != "$Junk" || mail.FlagNotJunk != "$NotJunk" || mail.FlagPhishing != "$Phishing" {
		t.Error("the keywords are not the registered ones")
	}
}
