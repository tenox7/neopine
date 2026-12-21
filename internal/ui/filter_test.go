package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// Tests of the filter of the index: the / key (filter.go).

// typeKeys types text into the prompt, with no Return.
func (ta *testApp) typeKeys(s string) {
	for _, r := range s {
		k := string(r)
		if r == ' ' {
			k = "space"
		}
		ta.key(k)
	}
}

// subjects are the subjects the index shows, in its order.
func (ta *testApp) subjects() []string {
	ta.t.Helper()
	f := ta.a.folder
	var out []string
	for i := 0; i < f.Count(); i++ {
		e := f.EnvAt(i)
		if e == nil {
			ta.t.Fatalf("the header of line %d is not loaded", i)
		}
		out = append(out, e.Subject)
	}
	return out
}

func (ta *testApp) info() string { return ta.a.top().Info(ta.a) }

// While the user types, the index shows only the messages that match in
// sender, recipients or subject. Esc in the prompt puts all back.
func TestFilterLive(t *testing.T) {
	ta := newTestApp(t, "")
	all := len(ta.uids("INBOX"))
	if !hasKey(ta.a.top().Keys(ta.a), "/", "Filter") || !hasKey(ta.a.top().Keys(ta.a), "W", "WhereIs") {
		t.Error("the key menu lacks / Filter or W WhereIs")
	}
	ta.key("/")
	if ta.a.prompt == nil || ta.a.prompt.Label != "Filter: " {
		t.Fatalf("no filter prompt (status %q)", ta.a.status)
	}
	ta.wantShown(all) // nothing typed: all messages
	ta.typeKeys("running on real")
	got := ta.subjects()
	if len(got) != 3 {
		t.Fatalf("\"running on real\" shows %q", got)
	}
	for _, s := range got {
		if !strings.Contains(strings.ToLower(s), "running on real") {
			t.Errorf("%q is in the view", s)
		}
	}
	if !strings.Contains(ta.info(), "Filter: running on real") || !strings.Contains(ta.info(), "of 3") {
		t.Errorf("title: %q", ta.info())
	}
	// More text: fewer messages. Text that is nowhere: none.
	ta.typeKeys("zzz")
	ta.wantShown(0)
	if !strings.Contains(ta.info(), "No Messages") {
		t.Errorf("title with no match: %q", ta.info())
	}
	// One key back: the three again.
	ta.key("ctrl+h")
	ta.key("ctrl+h")
	ta.key("ctrl+h")
	ta.wantShown(3)
	// Esc in the prompt: as it was before the /.
	ta.key("esc")
	ta.wantShown(all)
	if ta.a.folder.filter != nil || strings.Contains(ta.info(), "Filter") {
		t.Fatalf("after Esc the filter is %+v, title %q", ta.a.folder.filter, ta.info())
	}

	// The sender and the recipients match too, in any case of letters.
	ta.key("/")
	ta.typeKeys("GRACE")
	if got := ta.subjects(); len(got) != 1 || !strings.Contains(got[0], "COBOL") {
		t.Fatalf("\"GRACE\" shows %q", got)
	}
	ta.key("esc")
	ta.key("/")
	ta.typeKeys("you@neopine.example") // every message of INBOX is to this address
	if n := ta.a.folder.Count(); n < all-3 {
		t.Fatalf("the recipient shows %d of %d", n, all)
	}
	ta.key("esc")
	// A paste is typed text too.
	ta.key("/")
	ta.msg(tea.PasteMsg{Content: "lunch"})
	if got := ta.subjects(); len(got) != 1 || got[0] != "lunch?" {
		t.Fatalf("a paste of \"lunch\" shows %q", got)
	}
	ta.key("esc")
	ta.wantShown(all)
}

// Return keeps the filter and asks the server, which also looks in the
// text of the messages. Esc in the index ends the filter, and only then
// leaves the index.
func TestFilterKeep(t *testing.T) {
	ta := newTestApp(t, "")
	all := len(ta.uids("INBOX"))
	unseen, deleted := ta.a.folder.Counts()
	ta.key("/")
	ta.typeKeys("nanosecond") // in the text of one message only
	ta.wantShown(0)
	ta.key("enter")
	if ta.a.prompt != nil {
		t.Fatal("the prompt is still there")
	}
	if got := ta.subjects(); len(got) != 1 || !strings.Contains(got[0], "COBOL") {
		t.Fatalf("after Return: %q (status %q)", got, ta.a.status)
	}
	ta.wantStatus(`Filter "nanosecond": 1 of ` + count(all) + ". / changes it, Esc ends it")
	// The counts of the folder are those of all its messages.
	if u, d := ta.a.folder.Counts(); u != unseen || d != deleted {
		t.Errorf("counts with the filter: %d %d, before %d %d", u, d, unseen, deleted)
	}
	// A check for new mail keeps the filter.
	ta.key("ctrl+r")
	ta.wantShown(1)

	// / again has the text; more text narrows; Esc in the prompt gives
	// the kept filter back, with the answer of the server.
	ta.key("/")
	if got := ta.a.prompt.Input.Value(); got != "nanosecond" {
		t.Fatalf("the prompt starts with %q", got)
	}
	ta.typeKeys("x")
	ta.wantShown(0)
	ta.key("esc")
	ta.wantShown(1)
	if fl := ta.a.folder.filter; fl == nil || fl.text != "nanosecond" || len(fl.hits) != 1 {
		t.Fatalf("after Esc in the prompt: %+v", fl)
	}

	// Esc in the index ends the filter and stays in the index.
	ta.key("esc")
	if _, ok := ta.a.top().(*IndexScreen); !ok || ta.a.folder.filter != nil {
		t.Fatalf("Esc: %T, filter %+v", ta.a.top(), ta.a.folder.filter)
	}
	ta.wantShown(all)
	ta.wantStatus("Filter off: " + count(all))
	// With no filter, Esc leaves the index as before.
	ta.key("esc")
	if _, ok := ta.a.top().(*IndexScreen); ok {
		t.Fatal("Esc with no filter did not leave the index")
	}
	ta.key("i")

	// A filter with no text ends the filter.
	ta.key("/")
	ta.typeKeys("lunch")
	ta.key("enter")
	ta.wantShown(1)
	ta.key("/")
	ta.key("ctrl+u")
	ta.key("enter")
	ta.wantShown(all)
	if ta.a.folder.filter != nil {
		t.Fatal("an empty filter is a filter")
	}
	// No match at all, also on the server.
	ta.key("/")
	ta.typeKeys("qqqqzzzz")
	ta.key("enter")
	ta.wantShown(0)
	ta.wantStatus(`No message has "qqqqzzzz"`)
	ta.key("esc")
	ta.wantShown(all)
}

// The commands work on what the index shows: D on the message under the
// cursor, X on the deleted messages in the view only, N in the message
// text on the next message of the view.
func TestFilterCommands(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	all := len(ta.uids("INBOX"))
	other := ta.subjectAt("lunch?")
	ta.key("d") // deleted, and not in the filter below
	ta.key("/")
	ta.typeKeys("running on real")
	ta.key("enter")
	ta.wantShown(3)
	ta.key("home")
	first := ta.cur()
	ta.key("d")
	if got := ta.a.folder.Deleted(); len(got) != 1 || got[0] != first {
		t.Fatalf("deleted in the view: %v, want [%d]", got, first)
	}
	ta.key("x")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label+ta.a.prompt.Note, "1 message") {
		t.Fatalf("the question of X: %+v", ta.a.prompt)
	}
	ta.key("y")
	ta.want("INBOX", all-1)
	ta.wantShown(2)
	if got := ta.uids("INBOX"); slices.Contains(got, first) || !slices.Contains(got, other) {
		t.Fatalf("X removed the wrong mail: %v", got)
	}
	// The one outside the view is still marked, and still there.
	ta.key("esc")
	ta.wantShown(all - 1)
	if !ta.a.folder.Flags(other).Has(mail.FlagDeleted) {
		t.Error("the message outside the filter lost its mark")
	}

	// N in the message text: the next message of the view.
	ta.key("/")
	ta.typeKeys("running on real")
	ta.key("enter")
	ta.key("home")
	second := ta.a.folder.UIDAt(1)
	ta.key("enter")
	ta.key("n")
	if v, ok := ta.a.top().(*ViewerScreen); !ok || v.uid != second {
		t.Fatalf("N: %T %v, want message %d", ta.a.top(), v, second)
	}
	ta.key("n") // the last one of the view: no message after it
	if v, ok := ta.a.top().(*ViewerScreen); !ok || v.uid != second {
		t.Fatalf("N on the last message of the view: %T %v", ta.a.top(), v)
	}
}

// A move that waits and the filter: D hides, U shows again, in the view.
func TestFilterUndo(t *testing.T) {
	ta := newTestApp(t, undoOn)
	all := len(ta.uids("INBOX"))
	ta.key("/")
	ta.typeKeys("running on real")
	ta.key("enter")
	ta.key("home")
	uid := ta.cur()
	ta.key("d")
	ta.wantShown(2)
	ta.key("u")
	ta.wantShown(3)
	if ta.cur() != uid {
		t.Error("the cursor is not on the message that came back")
	}
	ta.key("d")
	ta.tick()
	ta.want("INBOX", all-1)
	ta.wantShown(2)
	ta.key("esc")
	ta.wantShown(all - 1)
}

// New mail that matches comes into the view: the filter asks for the
// headers of all messages.
func TestFilterNewMail(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("/")
	ta.typeKeys("lunch")
	ta.key("enter")
	ta.wantShown(1)
	raw := "From: Dennis <dmr@bell-labs.example>\r\nTo: you@neopine.example\r\nSubject: Re: lunch? yes\r\nMessage-ID: <new1@x>\r\n\r\nok\r\n"
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	raw = "From: Dennis <dmr@bell-labs.example>\r\nTo: you@neopine.example\r\nSubject: dinner\r\nMessage-ID: <new2@x>\r\n\r\nok\r\n"
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.key("ctrl+r")
	ta.msg(nil) // the headers of the new mail come
	if got := ta.subjects(); len(got) != 2 || got[1] != "Re: lunch? yes" {
		t.Fatalf("after new mail: %q", got)
	}
}

// The model: what the filter lets in, and what a new UIDVALIDITY does.
func TestFilterFolder(t *testing.T) {
	env := func(uid mail.UID, from, to, subj string) *mail.Envelope {
		return &mail.Envelope{UID: uid, Subject: subj,
			From: []mail.Address{{Name: from, Email: "a@example.org"}},
			To:   []mail.Address{{Name: to, Email: "b@example.org"}}}
	}
	st := &mail.FolderState{Name: "F", UIDValidity: 7, UIDs: []mail.UID{1, 2, 3, 4, 5}}
	f := NewFolder(&Account{}, "F", st, "")
	f.AddEnvelopes([]*mail.Envelope{env(1, "Ada", "Bob", "one"), env(2, "Bob", "Ada", "two"), env(3, "Cy", "Di", "ADA's list")}, []mail.UID{1, 2, 3})
	f.SetFilter("  ada ")
	if !slices.Equal(f.order, []mail.UID{1, 2, 3}) {
		t.Fatalf("ada: %v", f.order)
	}
	// 4 and 5 have no header yet: the filter asks for them, once.
	if got := f.needFolder(); !slices.Equal(got, []mail.UID{4, 5}) {
		t.Fatalf("headers asked: %v", got)
	}
	if got := f.needFolder(); len(got) != 0 {
		t.Fatalf("asked twice: %v", got)
	}
	f.cur = 2 // message 3
	f.AddEnvelopes([]*mail.Envelope{env(4, "Ed", "Flo", "nothing"), env(5, "Adam", "x", "five")}, []mail.UID{4, 5})
	if !slices.Equal(f.order, []mail.UID{1, 2, 3, 5}) || f.UIDAt(f.cur) != 3 {
		t.Fatalf("after the headers: %v, cursor on %d", f.order, f.UIDAt(f.cur))
	}
	// The answer of the server adds what only it can see.
	fl := *f.filter
	fl.hits = map[mail.UID]bool{4: true}
	f.putFilter(&fl)
	if !slices.Equal(f.order, []mail.UID{1, 2, 3, 4, 5}) {
		t.Fatalf("with the server's answer: %v", f.order)
	}
	// A message whose move waits is not in the view, and not counted.
	f.Hide([]mail.UID{2})
	if !slices.Equal(f.order, []mail.UID{1, 3, 4, 5}) || f.total() != 4 {
		t.Fatalf("hidden: %v of %d", f.order, f.total())
	}
	f.Unhide([]mail.UID{2}, false)
	// The same text again changes nothing; other text is a new filter.
	f.SetFilter("ada")
	if f.filter.hits == nil {
		t.Fatal("the same text lost the answer of the server")
	}
	f.SetFilter("adam")
	if !slices.Equal(f.order, []mail.UID{5}) || f.filter.hits != nil {
		t.Fatalf("adam: %v %+v", f.order, f.filter)
	}
	// A new UIDVALIDITY: the UIDs name other messages; the answer of the
	// server is void.
	fl = *f.filter
	fl.hits = map[mail.UID]bool{1: true}
	f.putFilter(&fl)
	f.Reload(&mail.FolderState{Name: "F", UIDValidity: 8, UIDs: []mail.UID{1, 2}})
	if len(f.order) != 0 || f.filter == nil || f.filter.hits != nil {
		t.Fatalf("after a new UIDVALIDITY: %v %+v", f.order, f.filter)
	}
	f.SetFilter("")
	if !slices.Equal(f.order, []mail.UID{1, 2}) || f.filter != nil {
		t.Fatalf("filter off: %v", f.order)
	}
}
