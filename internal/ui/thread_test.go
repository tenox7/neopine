package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// Tests of the thread sort and H (thread.go).

// threadFolder is a folder of test messages, all headers loaded, sorted
// by thread. Each message: UID, Message-ID, In-Reply-To, subject, day.
func threadFolder(t *testing.T, order string, msgs ...threadMsg) *Folder {
	t.Helper()
	st := &mail.FolderState{Name: "INBOX", UIDValidity: 1}
	var envs []*mail.Envelope
	day0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, m := range msgs {
		st.UIDs = append(st.UIDs, m.uid)
		envs = append(envs, &mail.Envelope{UID: m.uid, MessageID: m.id, InReplyTo: m.reply, Subject: m.subj,
			Date: day0.Add(time.Duration(m.hours) * time.Hour), Flags: mail.NewFlags(mail.FlagSeen)})
	}
	f := NewFolder(nil, "INBOX", st, order)
	f.AddEnvelopes(envs, st.UIDs)
	if !f.threaded() {
		t.Fatal("no threads with every header loaded")
	}
	return f
}

type threadMsg struct {
	uid       mail.UID
	id, reply string
	subj      string
	hours     int
}

// lines gives each message of the view as "UID prefix".
func treeLines(f *Folder, ic Icons) []string {
	var out []string
	for _, u := range f.order {
		out = append(out, fmt.Sprintf("%d %s", u, f.treePrefix(u, ic)))
	}
	return out
}

var testThread = []threadMsg{
	{1, "<a@x>", "", "Plans", 0},
	{2, "<b@x>", "<a@x>", "Re: Plans", 24},
	{3, "<c@x>", "b@x", "Re: Plans", 48},        // In-Reply-To without brackets
	{4, "<d@x>", " <a@x> (A)", "Re: Plans", 72}, // with a comment
	{5, "<e@x>", "", "Other", 36},
	{6, "<f@x>", "<sent@x>", "Re: Plans", 96}, // its message is in Sent: joins by subject
	{7, "<g@x>", "<gone@x>", "Re: Lost", 60},  // nothing to join
	{8, "<h@x>", "", "Plans", 100},            // the same subject, no Re: a thread of its own
}

func TestThreadSort(t *testing.T) {
	f := threadFolder(t, "thread", testThread...)
	ic := unicodeIcons
	want := []string{"5 ", "7 ", "1 ", "2 ├─> ", "3 │ └─> ", "4 ├─> ", "6 └─> ", "8 "}
	if got := treeLines(f, ic); !slices.Equal(got, want) {
		t.Fatalf("threads:\n%q\nwant\n%q", got, want)
	}
	// reverse-thread: the threads turn, the replies stay under their
	// message.
	f = threadFolder(t, "reverse-thread", testThread...)
	want = []string{"8 ", "1 ", "2 ├─> ", "3 │ └─> ", "4 ├─> ", "6 └─> ", "7 ", "5 "}
	if got := treeLines(f, ic); !slices.Equal(got, want) {
		t.Fatalf("reverse:\n%q\nwant\n%q", got, want)
	}
	if got := f.treePrefix(3, asciiIcons); got != "| `-> " {
		t.Errorf("ASCII tree %q", got)
	}
}

// Messages that name each other, copies with one Message-ID, a long
// chain: every message shows once, nothing loops.
func TestThreadOddMail(t *testing.T) {
	f := threadFolder(t, "thread",
		threadMsg{1, "<a@x>", "<b@x>", "Loop", 0},
		threadMsg{2, "<b@x>", "<a@x>", "Re: Loop", 1},
		threadMsg{3, "<a@x>", "", "Copy", 2},
		threadMsg{4, "<self@x>", "<self@x>", "Self", 3},
		threadMsg{5, "", "", "", 4},
		threadMsg{6, "", "", "", 5},
	)
	if len(f.order) != 6 {
		t.Fatalf("%d of 6 messages show: %v", len(f.order), f.order)
	}
	var chain []threadMsg
	for i := range 3000 {
		reply := ""
		if i > 0 {
			reply = fmt.Sprintf("<%d@x>", i-1)
		}
		chain = append(chain, threadMsg{mail.UID(i + 1), fmt.Sprintf("<%d@x>", i), reply, "Re: chain", i})
	}
	f = threadFolder(t, "thread", chain...)
	if len(f.order) != 3000 || f.tree[3000].depth != 2999 {
		t.Fatalf("chain: %d shown, depth %d", len(f.order), f.tree[3000].depth)
	}
	if w := len([]rune(f.treePrefix(3000, unicodeIcons))); w > 2*treeMaxDepth+4 {
		t.Fatalf("the tree of a deep reply is %d wide", w)
	}
}

// H in the folder model: a collapsed thread is one line with the count;
// show opens it for a message it hides.
func TestThreadCollapse(t *testing.T) {
	f := threadFolder(t, "thread", testThread...)
	f.collapsed = map[mail.UID]bool{1: true}
	f.resort()
	if got := treeLines(f, unicodeIcons); !slices.Equal(got, []string{"5 ", "7 ", "1 [+4] ", "8 "}) {
		t.Fatalf("collapsed: %q", got)
	}
	if len(f.folds) != 4 || !f.folds[3] {
		t.Fatalf("folds %v", f.folds)
	}
	f.SetFlag(3, mail.FlagSeen, false)
	if !f.foldedUnseen(1) {
		t.Fatal("the unread reply does not show on the collapsed line")
	}
	if i := f.show(3); i < 0 || f.UIDAt(i) != 3 || f.collapsed[1] || len(f.folds) != 0 {
		t.Fatalf("show: %d, collapsed %v", i, f.collapsed)
	}
}

// $ then T in the index: the demo thread is a tree; H collapses it and
// expands it; the sort is kept.
func TestThreadIndex(t *testing.T) {
	ta := newTestApp(t, "")
	f := ta.a.folder
	ta.key("$")
	ta.key("t")
	if f.sortBy != "thread" || !f.threaded() || ta.a.cfg.General.SortOrder != "thread" {
		t.Fatalf("sort %q, threads %v, config %q (status %q)", f.sortBy, f.threaded(), ta.a.cfg.General.SortOrder, ta.a.status)
	}
	root := ta.subjectAt("Running on real terminals")
	last := ta.subjectAt("Re: Running on real terminals")
	for _, u := range f.order[f.indexOf(root)+1:][:2] {
		if f.rootOf(u) != root {
			t.Fatalf("the replies do not follow their message: %v", f.order)
		}
	}
	screen := strings.Join(ta.screen(), "\n")
	if !strings.Contains(screen, "└─> Re: Running on real terminals") {
		t.Fatalf("no tree on the screen:\n%s", screen)
	}
	if !hasKey(ta.a.top().Keys(ta.a), "H", "Collapse") {
		t.Error("no H Collapse in the key menu")
	}
	// H on a reply collapses its thread; the cursor goes to the first
	// message.
	f.cur = f.indexOf(last)
	ta.key("h")
	if !f.collapsed[root] || ta.cur() != root || len(f.folds) != 2 || !hasKey(ta.a.top().Keys(ta.a), "H", "Expand") {
		t.Fatalf("collapsed %v, cursor %d, folds %v (status %q)", f.collapsed, ta.cur(), f.folds, ta.a.status)
	}
	if !strings.Contains(strings.Join(ta.screen(), "\n"), "[+2] Running on real terminals") {
		t.Fatalf("no count on the collapsed line:\n%s", strings.Join(ta.screen(), "\n"))
	}
	ta.key("h")
	if f.collapsed[root] || len(f.folds) != 0 || f.indexOf(last) < 0 {
		t.Fatalf("H did not expand: %v", f.collapsed)
	}
	// H on a message with no replies; H in another sort.
	ta.subjectAt("lunch?")
	ta.key("h")
	if !strings.Contains(ta.a.status, "no replies") {
		t.Errorf("status %q", ta.a.status)
	}
	ta.key("$")
	ta.key("d")
	ta.key("h")
	if !strings.Contains(ta.a.status, "first sort by thread") || f.threaded() {
		t.Errorf("status %q, threads %v", ta.a.status, f.threaded())
	}
}

// The commands work on what shows: D on a collapsed thread moves only its
// first message, and X does not expunge the replies it hides.
func TestThreadCommandsOnShown(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`+"\nsort = \"thread\"\n")
	f := ta.a.folder
	ta.a.View()
	ta.msg(nil)
	if !f.threaded() {
		t.Fatal("no threads from the config")
	}
	root := ta.subjectAt("Running on real terminals")
	ta.key("down") // the first reply
	reply := ta.cur()
	ta.key("d") // mark model: marks it deleted
	if !f.Flags(reply).Has(mail.FlagDeleted) {
		t.Fatal("D did not mark the reply")
	}
	f.cur = f.indexOf(root)
	ta.key("h")
	ta.key("d") // the first message only
	if !f.Flags(root).Has(mail.FlagDeleted) {
		t.Fatal("D did not mark the first message")
	}
	for _, u := range f.tree[root].folded {
		if u != reply && f.Flags(u).Has(mail.FlagDeleted) {
			t.Fatalf("D marked the hidden reply %d", u)
		}
	}
	ta.key("x")
	ta.key("y")
	got := ta.uids("INBOX")
	if slices.Contains(got, root) || !slices.Contains(got, reply) {
		t.Fatalf("X: first message gone %v, hidden reply kept %v", !slices.Contains(got, root), slices.Contains(got, reply))
	}
}

// A found message in a collapsed thread opens; U brings a message back
// into a collapsed thread and shows it.
func TestThreadSearchAndUndo(t *testing.T) {
	ta := newTestApp(t, "sort = \"thread\"\nundo_seconds = 60\n")
	f := ta.a.folder
	ta.a.View()
	ta.msg(nil)
	root := ta.subjectAt("Running on real terminals")
	ta.key("h")
	ta.key("m")
	s := ta.searchFor("ECH or ICH") // the last reply
	h := s.pick(t, "INBOX")
	if !f.folds[h.env.UID] {
		t.Fatalf("the found message %d is not in the collapsed thread", h.env.UID)
	}
	ta.key("enter")
	if v, ok := ta.a.top().(*ViewerScreen); !ok || v.uid != h.env.UID || f.collapsed[root] {
		t.Fatalf("top %T, collapsed %v (status %q)", ta.a.top(), f.collapsed, ta.a.status)
	}
	ta.key("i")
	f.cur = f.indexOf(root)
	ta.key("h")
	ta.key("d") // waits: hidden
	if f.indexOf(root) >= 0 {
		t.Fatal("D did not take the message out of the list")
	}
	ta.key("u")
	if f.indexOf(root) < 0 || ta.cur() != root {
		t.Fatalf("U: shown at %d, cursor %d", f.indexOf(root), ta.cur())
	}
	ta.tick()
}

// The preview at the right has two lines for a message: the tree is on
// the line of the subject.
func TestThreadTwoLines(t *testing.T) {
	ta := newTestApp(t, "sort = \"thread\"\npreview = true\npreview_side = \"right\"\n")
	ta.a.View()
	ta.msg(nil)
	ta.subjectAt("Re: Running on real terminals")
	screen := strings.Join(ta.screen(), "\n")
	if !strings.Contains(screen, "└─> Re: Running") {
		t.Fatalf("no tree in the two-line index:\n%s", screen)
	}
}

// Setup offers the thread sort.
func TestThreadSetup(t *testing.T) {
	for _, o := range options {
		if o.name == "sort" {
			if !slices.Contains(o.choices, "thread") || !slices.Contains(o.choices, "reverse-thread") {
				t.Fatalf("sort choices %q", o.choices)
			}
			return
		}
	}
	t.Fatal("no sort option")
}
