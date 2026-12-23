package ui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

const demoAccount = "type = \"demo\"\nemail = \"you@neopine.example\"\n"

// panesApp opens the index of the demo INBOX with these lines in
// [general]. The test has no timers.
func panesApp(t *testing.T, general string) (*testApp, *IndexScreen) {
	t.Helper()
	ta := newTestAppWith(t, general, demoAccount, 5*time.Second)
	s := ta.a.top().(*IndexScreen)
	ta.key("home")
	ta.a.View()
	return ta, s
}

// cut gives the cells x0 to x1 of a line of the screen (colors taken out).
func cut(line string, x0, x1 int) string {
	line = ansi.Strip(line)
	return ansi.Cut(line, x0, x1)
}

// paneRow finds the row of a folder in the folder pane.
func paneRow(t *testing.T, s *IndexScreen, name string) int {
	t.Helper()
	for i, r := range s.fl.rows {
		if !r.header && r.folder.Name == name {
			return i - s.fl.top
		}
	}
	t.Fatalf("no folder %q in the pane", name)
	return 0
}

// toFolder moves the selection of the folder pane to a folder.
func toFolder(t *testing.T, ta *testApp, s *IndexScreen, name string) {
	t.Helper()
	ta.key("home")
	for i := 0; i < 50; i++ {
		if r := s.fl.current(); r != nil && r.folder.Name == name {
			return
		}
		ta.key("n")
	}
	t.Fatalf("the pane did not get to %q", name)
}

// TestPanesOff: without the options the index is as it was.
func TestPanesOff(t *testing.T) {
	ta, s := panesApp(t, "")
	if s.lay.fw != 0 || s.fl != nil || s.pvRows != 0 || s.lay.per != 1 || s.lay.lw != ta.a.w {
		t.Fatalf("panes without the options: %+v", s.lay)
	}
	lines := ta.screen()
	if len(lines) != 12 || strings.Contains(strings.Join(lines, "\n"), "│") {
		t.Fatalf("the index:\n%s", strings.Join(lines, "\n"))
	}
	// < leaves the index for the folder list.
	ta.key("<")
	if fl, ok := ta.a.top().(*FolderList); !ok || fl.pane {
		t.Fatalf("<: %T", ta.a.top())
	}
}

func TestFolderPane(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	h := a.h - 4
	if s.lay.fw != 20 || s.lay.lx != 21 || s.lay.lw != 79 || s.fl == nil || !s.fl.pane || s.inFolders {
		t.Fatalf("the layout: %+v, pane %v", s.lay, s.fl)
	}
	lines := ta.screen()
	if len(lines) != h {
		t.Fatalf("%d lines, want %d", len(lines), h)
	}
	for y, l := range lines {
		if got := cut(l, 20, 21); got != "│" {
			t.Fatalf("line %d has %q at column 20: %q", y, got, l)
		}
	}
	// The account, then its folders: INBOX first.
	if !strings.Contains(cut(lines[0], 0, 20), ta.ac.Name()[:10]) {
		t.Errorf("the first line of the pane: %q", cut(lines[0], 0, 20))
	}
	row := paneRow(t, s, "INBOX")
	unseen, _ := a.folder.Counts()
	if got := cut(lines[row], 0, 20); !strings.Contains(got, "INBOX") || !strings.HasSuffix(strings.TrimRight(got, " "), fmt.Sprint(unseen)) || unseen == 0 {
		t.Errorf("the INBOX line: %q, %d new", got, unseen)
	}
	// Folders in a folder stand in from it.
	in, sub := cut(lines[paneRow(t, s, "Lists")], 0, 20), cut(lines[paneRow(t, s, "Lists/alpine-info")], 0, 20)
	if !strings.Contains(sub, "alpine-info") || strings.Contains(sub, "Lists") ||
		len(sub)-len(strings.TrimLeft(sub, " ")) <= len(in)-len(strings.TrimLeft(in, " ")) {
		t.Errorf("a folder in a folder: %q under %q", sub, in)
	}
	// The list of messages is at the right, whole lines.
	if got := cut(lines[0], 21, 100); !strings.Contains(got, "Welcome to NeoPine") || !strings.Contains(got, "Neopine Team") {
		t.Errorf("the list: %q", got)
	}
	// The open folder has the weak bar, the selected message the strong
	// one: the keys go to the messages.
	raw := a.top().View(a, a.w, h)
	weak, strong := a.th.SelectedOff.Render("x"), a.th.Selected.Render("x")
	weak, strong = weak[:strings.Index(weak, "x")], strong[:strings.Index(strong, "x")]
	if !strings.HasPrefix(raw[row], weak) || !strings.Contains(raw[0], strong) {
		t.Errorf("the bars:\n%q\n%q", raw[row], raw[0])
	}
	// The key menu has the keys of the panes.
	want := map[string]string{"=": "Preview", "\\": "FldrPane", "~": "Layout"}
	for _, k := range s.Keys(a) {
		if want[k.Label] == k.Name {
			delete(want, k.Label)
		}
	}
	if len(want) != 0 {
		t.Errorf("the key menu lacks %v", want)
	}
}

func TestFolderPaneKeys(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	count, trash := a.folder.Count(), len(ta.uids("Trash"))
	// < gives the keys to the folders: the index stays.
	ta.key("<")
	if !s.inFolders || a.top() != Screen(s) {
		t.Fatalf("<: in the folders %v, screen %T", s.inFolders, a.top())
	}
	if r := s.fl.current(); r == nil || r.folder.Name != "INBOX" {
		t.Fatalf("the pane starts on %+v", r)
	}
	open := false
	for _, k := range s.Keys(a) {
		open = open || k.Name == "[Open]"
	}
	if !open {
		t.Error("the key menu of the pane has no [Open]")
	}
	// The bars change places.
	raw := a.top().View(a, a.w, a.h-4)
	strong := a.th.Selected.Render("x")
	strong = strong[:strings.Index(strong, "x")]
	if row := paneRow(t, s, "INBOX"); !strings.HasPrefix(raw[row], strong) || strings.Contains(raw[0], strong) {
		t.Errorf("the bars with the keys in the pane:\n%q\n%q", raw[row], raw[0])
	}
	// The commands for messages and for folders do nothing here.
	for _, k := range []string{"d", "x", "r", "u", "*", ":", "f", "e", "t", "$", "|", ";", "v"} {
		ta.key(k)
		if a.prompt != nil || a.top() != Screen(s) || !s.inFolders {
			t.Fatalf("%s in the folder pane: prompt %v, screen %T", k, a.prompt != nil, a.top())
		}
		if !a.statusErr || !strings.Contains(a.status, "for messages") {
			t.Errorf("%s: status %q", k, a.status)
		}
	}
	if a.folder.Count() != count || len(ta.uids("Trash")) != trash || len(a.folder.marked) != 0 {
		t.Fatal("a key in the folder pane changed mail")
	}
	// N and P move, Return opens the folder and gives the keys back.
	toFolder(t, ta, s, "Junk")
	if a.folder.name != "INBOX" {
		t.Fatal("moving in the pane opened a folder")
	}
	ta.key("enter")
	if a.folder.name != "Junk" || s.inFolders || a.top() != Screen(s) {
		t.Fatalf("Return: folder %q, in the folders %v, screen %T", a.folder.name, s.inFolders, a.top())
	}
	if r := s.fl.current(); r == nil || r.folder.Name != "Junk" {
		t.Errorf("the pane does not show the open folder: %+v", r)
	}
	if got := strings.Join(ta.screen(), "\n"); !strings.Contains(got, "URGENT business proposal") {
		t.Errorf("the list of Junk:\n%s", got)
	}
	// Tab goes back and opens nothing. Return on the open folder too.
	ta.key("<")
	ta.key("p")
	ta.key("tab")
	if s.inFolders || a.folder.name != "Junk" {
		t.Fatalf("Tab: in the folders %v, folder %q", s.inFolders, a.folder.name)
	}
	ta.key("left")
	seq := a.reloadSeq
	ta.key("enter")
	if s.inFolders || a.reloadSeq != seq {
		t.Fatalf("Return on the open folder: in the folders %v, opened again %v", s.inFolders, a.reloadSeq != seq)
	}
	// A folder that only holds folders does not open.
	ta.key("<")
	for i := range s.fl.rows {
		if s.fl.rows[i].folder.Name == "Lists" {
			s.fl.rows[i].folder.NoSelect = true
		}
	}
	toFolder(t, ta, s, "Lists")
	ta.key("enter")
	if !s.inFolders || a.folder.name != "Junk" || !a.statusErr {
		t.Fatalf("Return on a folder of folders: folder %q, status %q", a.folder.name, a.status)
	}
	// The page keys and the ends.
	ta.key("end")
	if r := s.fl.current(); r == nil || r.folder.Name != "Trash" {
		t.Errorf("End: %+v", r)
	}
	ta.key("-")
	if r := s.fl.current(); r == nil || r.folder.Name != "INBOX" {
		t.Errorf("-: %+v", r)
	}
	ta.key("space")
	if r := s.fl.current(); r == nil || r.folder.Name != "Trash" {
		t.Errorf("Space: %+v", r)
	}
	// < again: the folder list, with its commands.
	ta.key("<")
	if fl, ok := a.top().(*FolderList); !ok || fl.pane {
		t.Fatalf("< in the pane: %T", a.top())
	}
	// From there a folder opens in a new index: the keys are in the list.
	ta.key("enter")
	s2, ok := a.top().(*IndexScreen)
	if !ok || s2.inFolders {
		t.Fatalf("after the folder list: %T", a.top())
	}
	// Help and the main menu work from the pane.
	ta.key("<")
	ta.key("?")
	if _, ok := a.top().(*TextScreen); !ok {
		t.Fatalf("? in the pane: %T", a.top())
	}
}

// M in the folder pane is the main menu, as on the other screens. V (Move,
// a command for messages) does nothing there: TestFolderPaneKeys.
func TestFolderPaneMainMenu(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	ta.key("<")
	if !s.inFolders {
		t.Fatal("< did not give the keys to the folders")
	}
	menu := false
	for _, k := range s.Keys(a) {
		menu = menu || (k.Label == "M" && k.Name == "Main Menu")
		if k.Label == "F2" || k.Name == "Move" {
			t.Errorf("the key menu of the pane has %s %s", k.Label, k.Name)
		}
	}
	if !menu {
		t.Error("the key menu of the pane has no M Main Menu")
	}
	// V and S move messages: in the pane they are refused, and nothing
	// is asked. S does not open Setup from the index.
	for _, k := range []string{"v", "s"} {
		a.status, a.statusErr = "", false
		ta.key(k)
		if a.top() != Screen(s) || a.prompt != nil || !a.statusErr || !strings.Contains(a.status, "is for messages") {
			t.Fatalf("%s in the folder pane: %T, prompt %v, status %q", k, a.top(), a.prompt != nil, a.status)
		}
	}
	ta.key("m")
	if _, ok := a.top().(*MainMenu); !ok || a.prompt != nil {
		t.Fatalf("M in the folder pane gave %T, prompt %v", a.top(), a.prompt != nil)
	}
}

func TestFolderPaneMouse(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	// A click on a message selects it.
	ta.msg(nil)
	s.inFolders = true
	if cmd := s.Mouse(a, MouseEvent{X: s.lay.lx + 5, Y: 3, Kind: MouseClick}); cmd != nil || a.folder.cur != 3 || s.inFolders {
		t.Fatalf("a click on the list: cursor %d, in the folders %v", a.folder.cur, s.inFolders)
	}
	// The line between does nothing, the name of the account too.
	s.Mouse(a, MouseEvent{X: s.lay.fw, Y: 5, Kind: MouseClick})
	if cmd := s.Mouse(a, MouseEvent{X: 3, Y: 0, Kind: MouseClick}); cmd != nil || a.folder.cur != 3 || a.folder.name != "INBOX" {
		t.Fatal("a click on the line or on the account did something")
	}
	// Below the last folder: nothing.
	if cmd := s.Mouse(a, MouseEvent{X: 3, Y: len(s.fl.rows) + 2, Kind: MouseClick}); cmd != nil {
		t.Fatal("a click below the folders did something")
	}
	// A click on a folder opens it.
	ta.run(s.Mouse(a, MouseEvent{X: 3, Y: paneRow(t, s, "Sent"), Kind: MouseClick}))
	if a.folder.name != "Sent" || s.inFolders {
		t.Fatalf("a click on Sent: folder %q", a.folder.name)
	}
	// The wheel scrolls the pane when it has more folders than rows, and
	// the list keeps its place.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 10})
	a.View()
	top, cur := s.top, a.folder.cur
	s.Mouse(a, MouseEvent{X: 3, Y: 2, Kind: MouseWheelDown})
	a.View()
	ta.msg(nil)
	a.View()
	if s.fl.top != 3 || s.top != top || a.folder.cur != cur {
		t.Fatalf("the wheel over the pane: pane %d, list %d, cursor %d", s.fl.top, s.top, a.folder.cur)
	}
	for i := 0; i < 10; i++ {
		s.Mouse(a, MouseEvent{X: 3, Y: 2, Kind: MouseWheelDown})
	}
	a.View()
	if want := len(s.fl.rows) - s.fl.h; s.fl.top != want {
		t.Fatalf("the wheel at the end: %d, want %d", s.fl.top, want)
	}
	for i := 0; i < 10; i++ {
		s.Mouse(a, MouseEvent{X: 3, Y: 2, Kind: MouseWheelUp})
	}
	if s.fl.top != 0 {
		t.Fatalf("the wheel up: %d", s.fl.top)
	}
	// The wheel over the list moves the selected line, and the list
	// follows it.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	ta.run(a.openCmd(ta.ac, "INBOX", false, true))
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 10})
	ta.key("home")
	a.View()
	s.Mouse(a, MouseEvent{X: s.lay.lx + 2, Y: 2, Kind: MouseWheelDown})
	if a.folder.cur != 1 || s.fl.top != 0 {
		t.Fatalf("the wheel over the list: cursor %d, pane %d", a.folder.cur, s.fl.top)
	}
	for range a.folder.Count() + 3 {
		s.Mouse(a, MouseEvent{X: s.lay.lx + 2, Y: 2, Kind: MouseWheelDown})
		a.View()
	}
	if last := a.folder.Count() - 1; a.folder.cur != last || s.top+s.height <= last {
		t.Fatalf("the wheel to the end: cursor %d of %d, list from %d, %d rows", a.folder.cur, last, s.top, s.height)
	}
	for range a.folder.Count() + 3 {
		s.Mouse(a, MouseEvent{X: s.lay.lx + 2, Y: 2, Kind: MouseWheelUp})
		a.View()
	}
	if a.folder.cur != 0 || s.top != 0 {
		t.Fatalf("the wheel to the start: cursor %d, list from %d", a.folder.cur, s.top)
	}
}

func TestFolderPaneToggle(t *testing.T) {
	ta, s := panesApp(t, "")
	a := ta.a
	// The key alone shows the pane: no other event is needed.
	ta.key("\\")
	if s.lay.fw == 0 || s.fl == nil || len(s.fl.rows) == 0 || !strings.Contains(a.status, "Folder pane on") {
		t.Fatalf("after \\: %+v, status %q", s.lay, a.status)
	}
	if got := cut(ta.screen()[paneRow(t, s, "Trash")], 0, s.lay.fw); !strings.Contains(got, "Trash") {
		t.Errorf("no pane on the screen: %q", got)
	}
	if saved, err := config.Load(""); err != nil || !config.Bool(saved.General.FolderPane, false) {
		t.Fatalf("the config file does not have folder_pane = true: %v", err)
	}
	// Off while the keys are in the pane: they go back to the messages.
	ta.key("<")
	ta.key("\\")
	a.View()
	if s.lay.fw != 0 || s.fl != nil || s.inFolders || a.status != "Folder pane off" || len(ta.screen()) != 12 {
		t.Fatalf("after the second \\: %+v, status %q", s.lay, a.status)
	}
	if saved, _ := config.Load(""); config.Bool(saved.General.FolderPane, true) {
		t.Fatal("the config file still has folder_pane = true")
	}
	ta.key("n")
	if a.folder.cur != 1 {
		t.Fatal("N does not move in the list after the pane went")
	}
	// A screen that is too narrow says so, and shows the pane when it
	// gets wider.
	ta.msg(tea.WindowSizeMsg{Width: 46, Height: 30})
	ta.key("\\")
	a.View()
	if s.lay.fw != 0 || !strings.Contains(a.status, "too narrow") || !strings.Contains(a.status, "47 columns") {
		t.Errorf("on a narrow screen: %+v, status %q", s.lay, a.status)
	}
	ta.key("<") // no pane: the folder list
	if _, ok := a.top().(*FolderList); !ok {
		t.Fatalf("< without room for the pane: %T", a.top())
	}
	ta.key("enter")
	s = a.top().(*IndexScreen)
	ta.msg(tea.WindowSizeMsg{Width: 47, Height: 30})
	a.View()
	if s.lay.fw != 16 || s.lay.lw != 30 {
		t.Errorf("47 columns: %+v", s.lay)
	}
	// The keys of the panes are not commands of the message text.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	ta.key("enter")
	if _, ok := a.top().(*ViewerScreen); !ok {
		t.Fatalf("Return: %T", a.top())
	}
	g := a.cfg.General
	was := [3]any{config.Bool(g.FolderPane, false), config.Bool(g.Preview, false), g.PreviewSide}
	ta.key("\\")
	ta.key("~")
	g = a.cfg.General
	if now := [3]any{config.Bool(g.FolderPane, false), config.Bool(g.Preview, false), g.PreviewSide}; now != was {
		t.Errorf("keys in the message text changed the panes: %v, was %v", now, was)
	}
}

func TestPreviewSide(t *testing.T) {
	ta, s := panesApp(t, "")
	a := ta.a
	h := a.h - 4
	// ~ turns the preview on, at the right: the list has 40 columns of
	// the 100, a line, a space, and the text has the rest.
	ta.key("~")
	l := s.lay
	if !l.side || l.per != 2 || l.lw != 40 || l.px != 42 || l.pw != 58 || l.py != 1 || l.ph != h-1 || s.height != h/2 || s.pvRows != h-1 {
		t.Fatalf("after ~: %+v, %d messages", l, s.height)
	}
	if !strings.Contains(a.status, "at the right") {
		t.Errorf("status %q", a.status)
	}
	if saved, err := config.Load(""); err != nil || !config.Bool(saved.General.Preview, false) || saved.General.PreviewSide != "right" {
		t.Fatalf("the config file: %v", err)
	}
	uid := ta.subjectAt("COBOL code review")
	lines := ta.screen()
	if len(lines) != h {
		t.Fatalf("%d lines, want %d", len(lines), h)
	}
	for y, line := range lines {
		if got := cut(line, 40, 41); got != "│" {
			t.Fatalf("line %d has %q at column 40: %q", y, got, line)
		}
	}
	// Two lines for a message: the sender and the date, then the subject.
	// The date is 30 days before today: any month and day.
	date := regexp.MustCompile(`[A-Z][a-z][a-z] [ 0-9][0-9]\s*$`)
	if a, b := cut(lines[0], 0, 40), cut(lines[1], 0, 40); !strings.Contains(a, "Neopine Team") || !date.MatchString(a) ||
		!strings.HasPrefix(b, "     Welcome to NeoPine") || strings.Contains(a, "Welcome") {
		t.Errorf("the first message:\n%q\n%q", a, b)
	}
	if a, b := cut(lines[14], 0, 40), cut(lines[15], 0, 40); !strings.Contains(a, "Grace Hopper") || !strings.Contains(b, "COBOL code review") {
		t.Errorf("the selected message:\n%q\n%q", a, b)
	}
	// The bar with the subject, then the text, at the right.
	if got := cut(lines[0], 41, 100); !strings.HasPrefix(got, "  Re: COBOL code review") {
		t.Errorf("the bar: %q", got)
	}
	text := ""
	for _, line := range lines[1:] {
		if got := cut(line, 41, 42); got != " " && got != "" {
			t.Fatalf("the text touches the line: %q", line)
		}
		text += cut(line, 42, 100) + "\n"
	}
	if !strings.Contains(text, "Three things before Friday") || strings.Contains(text, "Subject:") {
		t.Errorf("the preview:\n%s", text)
	}
	// It did not mark the message as read; the tick does.
	if a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Fatal("the preview marked the message as read at once")
	}
	ta.msg(previewTickMsg{seq: s.pvSeq, uid: uid, read: true})
	if !a.folder.Flags(uid).Has(mail.FlagSeen) {
		t.Fatal("the message is not marked as read after the tick")
	}
	// The page keys move by the messages on the screen, not by its rows.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 16})
	ta.key("home")
	ta.key("pgdown")
	if s.height != 6 || a.folder.cur != 5 || s.top != 5 {
		t.Errorf("PgDn with %d messages on the screen: cursor %d, top %d", s.height, a.folder.cur, s.top)
	}
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	// A click on the second line of a message selects it; the wheel over
	// the preview scrolls the text.
	ta.key("home")
	s.Mouse(a, MouseEvent{X: 10, Y: 5, Kind: MouseClick})
	if a.folder.cur != 2 {
		t.Errorf("a click on row 5: cursor %d", a.folder.cur)
	}
	if cmd := s.Mouse(a, MouseEvent{X: 40, Y: 5, Kind: MouseClick}); cmd != nil || a.folder.cur != 2 {
		t.Error("a click on the line did something")
	}
	ta.subjectAt("A very long message")
	top, cur := s.top, a.folder.cur
	s.Mouse(a, MouseEvent{X: 60, Y: 8, Kind: MouseWheelDown})
	if s.pv.top != 3 || s.top != top || a.folder.cur != cur {
		t.Fatalf("the wheel over the preview: preview %d, list %d, cursor %d", s.pv.top, s.top, a.folder.cur)
	}
	// Space pages the text.
	s.pv.top = 0
	ta.key("space")
	if s.pv.top != s.pvRows-1 || a.folder.cur != cur {
		t.Fatalf("Space: preview at line %d, cursor %d", s.pv.top, a.folder.cur)
	}
	if got := cut(ta.screen()[0], 41, 100); !strings.HasSuffix(strings.TrimRight(got, " "), "%") {
		t.Errorf("the bar has no place in the text: %q", got)
	}
	// A link in the text opens from its place on the screen.
	ta.subjectAt("Terminal Times")
	s.pv.top = max(0, len(s.pv.lines)-s.pvRows)
	a.View()
	opened := false
	for row, spans := range s.pv.links {
		if len(spans) > 0 && row >= s.pv.top && !opened {
			opened = true
			if cmd := s.Mouse(a, MouseEvent{X: s.lay.px + spans[0].x0, Y: s.lay.py + row - s.pv.top, Kind: MouseClick}); cmd == nil || !strings.HasPrefix(a.status, "Opening http") {
				t.Errorf("a click on a link: status %q", a.status)
			}
		}
	}
	if !opened {
		t.Error("no link in the preview")
	}
	// ~ again: below the list, as = shows it.
	ta.key("~")
	a.View()
	if l := s.lay; l.side || l.per != 1 || l.lrows != 10 || l.ph != 14 || l.sep != 1 || l.px != 0 || l.pw != 100 || !strings.Contains(a.status, "below") {
		t.Fatalf("after the second ~: %+v, status %q", l, a.status)
	}
	if saved, _ := config.Load(""); saved.General.PreviewSide != "below" {
		t.Fatalf("the config file has preview_side = %q", saved.General.PreviewSide)
	}
	// = turns it off and on: it comes back where it was.
	ta.key("~")
	ta.key("=")
	if s.pvRows != 0 || s.lay.side || s.lay.per != 1 {
		t.Fatalf("after =: %+v", s.lay)
	}
	ta.key("=")
	if !s.lay.side || s.pvRows == 0 {
		t.Fatalf("after = again: %+v", s.lay)
	}
	// A narrow screen has the preview below.
	ta.msg(tea.WindowSizeMsg{Width: 60, Height: 30})
	a.View()
	if l := s.lay; l.side || l.ph == 0 {
		t.Fatalf("60 columns: %+v", l)
	}
	ta.key("~")
	ta.key("~")
	if !strings.Contains(a.status, "too small") {
		t.Errorf("~ on a narrow screen: status %q", a.status)
	}
	// Setup has the two options.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	found := map[string]*option{}
	for i := range options {
		found[options[i].name] = &options[i]
	}
	side, pane := found["preview-side"], found["folder-pane"]
	if side == nil || pane == nil {
		t.Fatal("Setup lacks preview-side or folder-pane")
	}
	if side.get(a.cfg) != "right" || side.set(a.cfg, "sideways") == nil || side.set(a.cfg, "Below") != nil || a.cfg.General.PreviewSide != "below" {
		t.Errorf("preview-side: %q", a.cfg.General.PreviewSide)
	}
	if pane.get(a.cfg) != "false" || pane.set(a.cfg, "true") != nil || pane.set(a.cfg, "maybe") == nil {
		t.Error("folder-pane")
	}
	ta.msg(nil)
	a.View()
	if s.lay.fw == 0 || s.lay.side || s.lay.gap != 1 || s.lay.px != s.lay.lx+1 {
		t.Errorf("after Setup: %+v", s.lay)
	}
}

// TestThreePanes: the folders, the list and the preview at the right.
func TestThreePanes(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\npreview = true\npreview_side = \"right\"\n")
	a := ta.a
	h := a.h - 4
	l := s.lay
	if l.fw != 20 || l.lx != 21 || l.lw != 31 || !l.side || l.px != 54 || l.pw != 46 || l.ph != h-1 {
		t.Fatalf("the layout: %+v", l)
	}
	ta.subjectAt("lunch?")
	lines := ta.screen()
	for y, line := range lines {
		if a, b := cut(line, 20, 21), cut(line, 52, 53); a != "│" || b != "│" {
			t.Fatalf("line %d: %q and %q: %q", y, a, b, line)
		}
		if w := ansi.StringWidth(line); w > 100 {
			t.Fatalf("line %d has %d columns", y, w)
		}
	}
	all := strings.Join(lines, "\n")
	for _, want := range []string{"INBOX", "Trash", "Ken Thompson", "     lunch?", "  lunch?"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q on the screen:\n%s", want, all)
		}
	}
	// The keys go round: folders, another folder, its messages, a message.
	ta.key("<")
	toFolder(t, ta, s, "Lists/golang-nuts")
	ta.key("enter")
	if a.folder.name != "Lists/golang-nuts" || s.inFolders || s.pv == nil || s.pv.c == nil || s.pv.f != a.folder {
		t.Fatalf("the folder from the pane: %q, preview %+v", a.folder.name, s.pv)
	}
	ta.key("enter")
	if v, ok := a.top().(*ViewerScreen); !ok || v.preview {
		t.Fatalf("Return on a message: %T", a.top())
	}
	ta.key("<")
	if a.top() != Screen(s) {
		t.Fatalf("back from the message: %T", a.top())
	}
	// An empty folder: the pane stays, the preview goes.
	ta.key("<")
	toFolder(t, ta, s, "Drafts")
	ta.key("enter")
	a.View()
	if a.folder.name != "Drafts" || a.folder.Count() != 0 {
		t.Skipf("Drafts of the demo has mail")
	}
	if s.lay.fw == 0 || s.lay.ph != 0 || s.pv != nil {
		t.Fatalf("an empty folder: %+v", s.lay)
	}
	if got := strings.Join(ta.screen(), "\n"); !strings.Contains(got, "is empty") || !strings.Contains(got, "INBOX") {
		t.Errorf("the screen of an empty folder:\n%s", got)
	}
	ta.key("<")
	if !s.inFolders {
		t.Fatal("< in an empty folder does not go to the pane")
	}
}

// TestPaneSizes: every pane on every screen size: no line is too long,
// the panes fill the screen and do not cover each other.
func TestPaneSizes(t *testing.T) {
	sizes := [][2]int{{100, 30}, {80, 24}, {120, 50}, {47, 14}, {46, 14}, {40, 14}, {30, 13}, {80, 12}, {20, 8}, {200, 60}, {300, 20}, {61, 10}, {79, 9}}
	for name, mode := range map[string]string{
		"folders":       "folder_pane = true\n",
		"right":         "preview = true\npreview_side = \"right\"\n",
		"folders-below": "folder_pane = true\npreview = true\n",
		"folders-right": "folder_pane = true\npreview = true\npreview_side = \"right\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			ta, s := panesApp(t, mode)
			a := ta.a
			for _, size := range sizes {
				ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				for _, k := range []string{"home", "n", "space", "-", "end", "p", "pgup", "<", "n", "n", "tab", "<", "end", "enter", "home", "<", "home", "enter"} {
					ta.key(k)
					// Without room for the pane < is the folder list, and
					// Return opens a message: back to the index.
					for i := 0; i < 5; i++ {
						switch a.top().(type) {
						case *IndexScreen:
						case *FolderList:
							ta.key("enter")
						default:
							ta.key("<")
						}
					}
					s = a.top().(*IndexScreen)
					v := a.View()
					lines := strings.Split(v.Content, "\n")
					if len(lines) > a.h {
						t.Fatalf("%v %s: %d lines", size, k, len(lines))
					}
					for _, line := range lines {
						if w := ansi.StringWidth(line); w > a.w {
							t.Fatalf("%v %s: a line of %d columns: %q", size, k, w, ansi.Strip(line))
						}
					}
					w, body := a.w, a.h-4
					l := s.lay
					if l.fw != 0 && (l.fw < folderPaneMin || l.fw > folderPaneMax || l.lx != l.fw+1 || l.lw < listMinCols) {
						t.Fatalf("%v: the folder pane: %+v", size, l)
					}
					if (l.fw != 0) != (strings.Contains(mode, "folder_pane") && w >= folderPaneMin+1+listMinCols) {
						t.Fatalf("%v: folder pane of %d columns", size, l.fw)
					}
					if l.fw == 0 && l.lx != 0 || s.height < 1 || s.height*l.per > l.lrows || l.lrows > body {
						t.Fatalf("%v: the list: %+v, %d messages", size, l, s.height)
					}
					switch {
					case l.ph == 0:
						if l.lx+l.lw != w || l.lrows != body || l.per != 1 {
							t.Fatalf("%v: no preview: %+v", size, l)
						}
					case l.side:
						if l.px != l.lx+l.lw+2 || l.px+l.pw != w || l.py != 1 || l.ph != body-1 || l.per != 2 || l.pw < sidePreviewMin || l.lw < listMinCols || l.lw > sideListMax {
							t.Fatalf("%v: preview at the right: %+v", size, l)
						}
					default:
						if l.px != l.lx+l.gap || l.px+l.pw != w || l.lx+l.lw != w || l.py != l.lrows+2 || l.sep != 1 || l.lrows+2+l.ph != body || l.per != 1 || l.lrows < 4 {
							t.Fatalf("%v: preview below: %+v", size, l)
						}
					}
					if a.folder.Count() > 0 && strings.Contains(mode, "preview = true") && body >= previewMinRows && l.ph == 0 {
						t.Fatalf("%v: no preview on a screen with %d rows", size, body)
					}
					if (l.fw > 0 || l.ph > 0) && len(a.top().View(a, w, body)) != body {
						t.Fatalf("%v: the panes do not fill the screen", size)
					}
				}
			}
		})
	}
}

// statusStore is a store as an IMAP server: the folder list has no
// counts, STATUS gives them. It counts the STATUS commands.
type statusStore struct {
	mail.Store
	mu    sync.Mutex
	asked map[string]int
}

func (s *statusStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	fs, err := s.Store.Folders(ctx)
	for i := range fs {
		fs[i].Messages, fs[i].Unseen = -1, 0
	}
	return fs, err
}

func (s *statusStore) Status(ctx context.Context, name string) (mail.Folder, error) {
	s.mu.Lock()
	s.asked[name]++
	s.mu.Unlock()
	st, err := s.Store.Open(ctx, name)
	if err != nil {
		return mail.Folder{}, err
	}
	f := mail.Folder{Name: name, Messages: len(st.UIDs)}
	for _, uid := range st.UIDs {
		if !st.Flags[uid].Has(mail.FlagSeen) {
			f.Unseen++
		}
	}
	return f, nil
}

func (s *statusStore) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked[name]
}

// TestFolderPaneCounts: the pane asks for the counts of its folders once,
// and again when they may be old; the open folder needs no question.
func TestFolderPaneCounts(t *testing.T) {
	ta, s := panesApp(t, "")
	a := ta.a
	st := &statusStore{Store: ta.ac.Store, asked: map[string]int{}}
	ta.ac.Store = st
	ta.run(a.foldersCmd(ta.ac))
	ta.key("\\")
	a.View()
	ta.msg(nil)
	for _, name := range []string{"Junk", "Sent", "Trash", "Lists/alpine-info"} {
		if st.count(name) != 1 {
			t.Fatalf("STATUS of %s: %d times", name, st.count(name))
		}
	}
	line := func(name string) string {
		a.View()
		return cut(ta.screen()[paneRow(t, s, name)], 0, s.lay.fw)
	}
	if got := line("Junk"); !strings.HasSuffix(strings.TrimRight(got, " "), " 1") {
		t.Errorf("Junk: %q", got)
	}
	// More events ask nothing more.
	for i := 0; i < 5; i++ {
		ta.key("n")
	}
	if st.count("Junk") != 1 {
		t.Fatalf("STATUS of Junk again: %d times", st.count("Junk"))
	}
	// The open folder: the count follows the flags at once.
	unseen, _ := a.folder.Counts()
	ta.subjectAt("lunch?")
	ta.key("ctrl+t") // read
	if now, _ := a.folder.Counts(); now != unseen-1 {
		t.Fatalf("^T: %d new, was %d", now, unseen)
	}
	if got := line("INBOX"); !strings.HasSuffix(strings.TrimRight(got, " "), fmt.Sprintf(" %d", unseen-1)) {
		t.Errorf("INBOX after a message was read: %q, want %d", got, unseen-1)
	}
	// Another folder opens: the count of the one before stays.
	ta.key("<")
	toFolder(t, ta, s, "Junk")
	ta.key("enter")
	if a.folder.name != "Junk" {
		t.Fatalf("folder %q", a.folder.name)
	}
	if got := line("INBOX"); !strings.HasSuffix(strings.TrimRight(got, " "), fmt.Sprintf(" %d", unseen-1)) {
		t.Errorf("INBOX after Junk opened: %q, want %d", got, unseen-1)
	}
	// The list of folders came again (new mail, mail moved): the counts
	// are asked again, but not more often than every 5 seconds.
	before := st.count("Sent")
	ta.run(a.foldersCmd(ta.ac))
	if !s.fl.stale && st.count("Sent") == before {
		t.Fatal("a new folder list did not make the counts old")
	}
	s.fl.stale, s.fl.askedAt = true, time.Now()
	ta.msg(nil)
	ta.msg(nil)
	soon := st.count("Sent")
	s.fl.askedAt = time.Now().Add(-2 * paneCountsEvery)
	ta.msg(nil)
	if st.count("Sent") != soon+1 || s.fl.stale {
		t.Fatalf("STATUS of Sent: %d times, then %d", soon, st.count("Sent"))
	}
	// The check for new mail makes them old too.
	s.fl.Update(a, nil)
	s.Update(a, checkTickMsg{})
	if !s.fl.stale {
		t.Fatal("the check did not make the counts old")
	}
	// Without the pane nothing is asked.
	ta.key("\\")
	n := st.count("Sent")
	s.Update(a, checkTickMsg{})
	ta.msg(nil)
	if st.count("Sent") != n || s.fl != nil {
		t.Fatal("STATUS without the pane")
	}
}

// TestPaneColors: the weak bar is a thing the user can color.
func TestPaneColors(t *testing.T) {
	found := false
	for _, it := range ColorItems {
		found = found || it.Key == "select_off"
	}
	if !found {
		t.Fatal("Kolor has no item for the bar of the other pane")
	}
	th := NewTheme("modern", config.General{}, config.ThemeOverride{"select_off_bg": "#ffcc00"})
	if want, _ := ParseColor("#ffcc00"); !sameColor(th.SelectedOff.GetBackground(), want) {
		t.Error("select_off_bg did not change the bar")
	}
	for _, mode := range []string{"alpine", "vt"} {
		th := NewTheme(mode, config.General{}, nil)
		if weak, strong := th.SelectedOff.Render("x"), th.Selected.Render("x"); weak == strong || weak == "x" {
			t.Errorf("%s: the bar of the other pane is %q, the bar is %q", mode, weak, strong)
		}
	}
}

// The mouse on the screen: the button goes down, the mouse moves with
// it, the button goes up. y counts from the first row of the body.
func (ta *testApp) mouseDown(x, y int) {
	ta.msg(tea.MouseClickMsg(tea.Mouse{X: x, Y: y + 1, Button: tea.MouseLeft}))
}

func (ta *testApp) mouseTo(x, y int) {
	ta.msg(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y + 1, Button: tea.MouseLeft}))
}

func (ta *testApp) mouseUp(x, y int) {
	ta.msg(tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y + 1, Button: tea.MouseLeft}))
}

func savedGeneral(t *testing.T) config.General {
	t.Helper()
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	return c.General
}

// TestPaneDrag: the mouse moves the lines between the panes, and the
// new sizes go into the config when the button goes up.
func TestPaneDrag(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\npreview = true\n")
	a := ta.a
	w, body := a.w, a.h-4 // 100 x 26
	l := s.lay
	if l.fw != 20 || l.lrows != 10 || l.sep != 1 {
		t.Fatalf("the panes at the start: %+v", l)
	}
	cur, folder := a.folder.cur, a.folder

	// The line between the list and the preview: it joins the line of
	// the folder pane.
	lines := s.View(a, w, body)
	if got := cut(lines[l.lrows], l.fw, w); got != "├"+strings.Repeat("─", w-l.fw-1) {
		t.Fatalf("the line between the list and the preview: %q", got)
	}
	if got := cut(lines[l.lrows+1], l.fw, l.fw+20); !strings.HasPrefix(got, "│  ") {
		t.Fatalf("the bar of the preview: %q", got)
	}

	// The line of the folder pane follows the mouse.
	ta.mouseDown(l.fw, 3)
	if a.drag == nil {
		t.Fatal("the mouse did not take the line of the folder pane")
	}
	ta.mouseTo(28, 4)
	if s.lay.fw != 28 || s.lay.lx != 29 || s.lay.lw != w-29 {
		t.Fatalf("the line at column 28: %+v", s.lay)
	}
	if g := savedGeneral(t); g.FolderWidth != 0 {
		t.Fatalf("folder_width = %d was saved before the button went up", g.FolderWidth)
	}
	ta.mouseTo(2, 4) // not narrower than this
	if s.lay.fw != folderPaneLow {
		t.Fatalf("the line at column 2: folder pane of %d columns", s.lay.fw)
	}
	ta.mouseTo(w+3, 40) // the list of messages keeps its columns
	if s.lay.fw != w-1-listMinCols || s.lay.lw != listMinCols {
		t.Fatalf("the line at the right end: %+v", s.lay)
	}
	ta.mouseTo(25, 9)
	ta.mouseUp(25, 9)
	if a.drag != nil || s.lay.fw != 25 || !strings.Contains(a.status, "saved") {
		t.Fatalf("after the button went up: drag %v, %+v, status %q", a.drag, s.lay, a.status)
	}
	if g := savedGeneral(t); g.FolderWidth != 25 {
		t.Fatalf("the config file has folder_width = %d", g.FolderWidth)
	}
	if got := cut(s.View(a, w, body)[2], 25, 26); got != "│" {
		t.Fatalf("no line at column 25: %q", got)
	}
	// The mouse moves without the button: nothing follows it.
	ta.mouseTo(40, 3)
	ta.mouseUp(40, 3)
	if s.lay.fw != 25 {
		t.Fatalf("the line went to column %d with no button down", s.lay.fw)
	}
	if a.folder != folder || a.folder.cur != cur {
		t.Fatal("the move of the line changed the folder or the selected message")
	}

	// The line between the list and the preview.
	l = s.lay
	ta.mouseDown(50, l.lrows)
	ta.mouseTo(50, 15)
	if s.lay.lrows != 15 || s.lay.py != 17 || s.lay.ph != body-17 || s.height != 15 {
		t.Fatalf("the line at row 15: %+v, %d messages", s.lay, s.height)
	}
	ta.mouseTo(50, -1)
	if s.lay.lrows != listRowsMin {
		t.Fatalf("the line at the top: %+v", s.lay)
	}
	ta.mouseTo(50, 200)
	if s.lay.lrows != body-2-previewRowsMin || s.lay.ph != previewRowsMin {
		t.Fatalf("the line at the bottom: %+v", s.lay)
	}
	ta.mouseTo(60, 7)
	ta.mouseUp(60, 7)
	if g := savedGeneral(t); g.ListRows != 7 || g.FolderWidth != 25 || s.lay.lrows != 7 {
		t.Fatalf("the config file has list_rows = %d, folder_width = %d; %+v", g.ListRows, g.FolderWidth, s.lay)
	}
	// The bar of the preview moves the line too: the line stays one row
	// above the mouse.
	ta.mouseDown(70, s.lay.lrows+1)
	ta.mouseTo(70, 13)
	ta.mouseUp(70, 13)
	if s.lay.lrows != 12 {
		t.Fatalf("the bar at row 13: the line is at row %d", s.lay.lrows)
	}

	// The button goes down and up on a line: nothing changes.
	a.status = ""
	ta.mouseDown(s.lay.fw, 20)
	ta.mouseUp(s.lay.fw, 20)
	if s.lay.fw != 25 || a.status != "" {
		t.Fatalf("a click on the line: %+v, status %q", s.lay, a.status)
	}
	// The second quick click: the size NeoPine chooses.
	ta.mouseDown(s.lay.fw, 20)
	ta.mouseUp(s.lay.fw, 20)
	if g := savedGeneral(t); g.FolderWidth != 0 || s.lay.fw != 20 || g.ListRows != 12 {
		t.Fatalf("after two clicks on the line: %+v, folder_width = %d, list_rows = %d", s.lay, g.FolderWidth, g.ListRows)
	}
	ta.mouseDown(40, s.lay.lrows)
	ta.mouseUp(40, s.lay.lrows)
	ta.mouseDown(40, s.lay.lrows)
	ta.mouseUp(40, s.lay.lrows)
	if g := savedGeneral(t); g.ListRows != 0 || s.lay.lrows != 10 {
		t.Fatalf("after two clicks on the line below the list: %+v, list_rows = %d", s.lay, g.ListRows)
	}

	// A question comes while the mouse has a line: the line stays where
	// it is, and that place is saved.
	ta.mouseDown(s.lay.fw, 5)
	ta.mouseTo(30, 5)
	ta.key("g")
	if a.prompt == nil {
		t.Fatal("G did not ask for a folder")
	}
	ta.mouseTo(40, 5)
	if a.drag != nil || s.lay.fw != 30 {
		t.Fatalf("the line moved under a question: drag %v, %+v", a.drag, s.lay)
	}
	if g := savedGeneral(t); g.FolderWidth != 30 {
		t.Fatalf("the config file has folder_width = %d", g.FolderWidth)
	}
	ta.key("ctrl+c")
	if a.prompt != nil {
		t.Fatal("the question stays")
	}

	// The preview at the right: the line between it and the list.
	ta.key("~")
	a.View()
	l = s.lay
	if !l.side || l.sep != 0 {
		t.Fatalf("after ~: %+v", l)
	}
	room := w - l.lx
	ta.mouseDown(l.lx+l.lw, 6)
	ta.mouseTo(l.lx+36, 6)
	if s.lay.lw != 36 || s.lay.px != l.lx+38 || s.lay.px+s.lay.pw != w {
		t.Fatalf("the list of 36 columns: %+v", s.lay)
	}
	ta.mouseTo(0, 6)
	if s.lay.lw != listMinCols {
		t.Fatalf("the line at the left end: %+v", s.lay)
	}
	ta.mouseTo(w, 6)
	if s.lay.lw != room-2-sidePreviewMin || s.lay.pw != sidePreviewMin || !s.lay.side {
		t.Fatalf("the line at the right end: %+v", s.lay)
	}
	ta.mouseTo(l.lx+33, 8)
	ta.mouseUp(l.lx+33, 8)
	if g := savedGeneral(t); g.ListWidth != 33 || s.lay.lw != 33 {
		t.Fatalf("the config file has list_width = %d; %+v", g.ListWidth, s.lay)
	}
	// The folder pane grows: the preview stays at the right.
	ta.mouseDown(s.lay.fw, 2)
	ta.mouseTo(w, 2)
	ta.mouseUp(w, 2)
	if l := s.lay; !l.side || l.pw != sidePreviewMin || l.lw != listMinCols || l.fw != w-1-listMinCols-2-sidePreviewMin {
		t.Fatalf("the folder pane as wide as it gets: %+v", l)
	}

	// No panes: the mouse has nothing to take, a click selects.
	ta.key("\\")
	ta.key("=")
	a.View()
	if s.lay.fw != 0 || s.lay.ph != 0 {
		t.Fatalf("the panes stay: %+v", s.lay)
	}
	ta.key("home")
	ta.mouseDown(20, 3)
	if a.drag != nil || a.folder.cur != 3 {
		t.Fatalf("a click on the fourth message: drag %v, cursor %d", a.drag, a.folder.cur)
	}
	ta.mouseTo(20, 8)
	ta.mouseUp(20, 8)
	if a.folder.cur != 3 {
		t.Fatalf("the mouse moved the cursor to %d", a.folder.cur)
	}
}

// TestPaneSizesSet: sizes from the config that the screen has no room
// for do no harm.
func TestPaneSizesSet(t *testing.T) {
	sizes := [][2]int{{100, 30}, {80, 24}, {47, 14}, {40, 14}, {30, 13}, {20, 8}, {200, 60}, {61, 10}, {72, 9}}
	for name, mode := range map[string]string{
		"small": "folder_width = 1\nlist_width = 1\nlist_rows = 1\n",
		"large": "folder_width = 500\nlist_width = 500\nlist_rows = 500\n",
		"mid":   "folder_width = 12\nlist_width = 44\nlist_rows = 6\n",
	} {
		for _, side := range []string{"below", "right"} {
			t.Run(name+"-"+side, func(t *testing.T) {
				ta, s := panesApp(t, "folder_pane = true\npreview = true\npreview_side = \""+side+"\"\n"+mode)
				a := ta.a
				for _, size := range sizes {
					ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					for _, k := range []string{"home", "end", "<", "n", "tab"} {
						ta.key(k)
						if _, ok := a.top().(*IndexScreen); !ok {
							ta.key("enter") // no room for the pane: < is the folder list
						}
						s = a.top().(*IndexScreen)
						for _, line := range strings.Split(a.View().Content, "\n") {
							if n := ansi.StringWidth(line); n > a.w {
								t.Fatalf("%v: a line of %d columns: %q", size, n, ansi.Strip(line))
							}
						}
						w, body := a.w, a.h-4
						l := s.lay
						if l.fw != 0 && (l.fw < folderPaneLow || l.lx != l.fw+1 || l.lw < listMinCols) || l.fw == 0 && l.lx != 0 {
							t.Fatalf("%v: the folder pane: %+v", size, l)
						}
						if s.height < 1 || s.height*l.per > l.lrows || l.lrows > body {
							t.Fatalf("%v: the list: %+v, %d messages", size, l, s.height)
						}
						switch {
						case l.ph == 0:
							if l.lx+l.lw != w || l.lrows != body {
								t.Fatalf("%v: no preview: %+v", size, l)
							}
						case l.side:
							if l.px != l.lx+l.lw+2 || l.px+l.pw != w || l.ph != body-1 || l.pw < sidePreviewMin || l.lw < listMinCols {
								t.Fatalf("%v: preview at the right: %+v", size, l)
							}
						default:
							if l.px+l.pw != w || l.lx+l.lw != w || l.py != l.lrows+2 || l.lrows+2+l.ph != body || l.lrows < listRowsMin || l.ph < previewRowsMin {
								t.Fatalf("%v: preview below: %+v", size, l)
							}
						}
						if body >= previewMinRows && l.ph == 0 {
							t.Fatalf("%v: no preview on a screen with %d rows", size, body)
						}
						if len(a.top().View(a, w, body)) != body && (l.fw > 0 || l.ph > 0) {
							t.Fatalf("%v: the panes do not fill the screen", size)
						}
					}
				}
			})
		}
	}
}

// TestFolderStep: [ and ] open the folder before and after the open
// one, with and without the folder pane.
func TestFolderStep(t *testing.T) {
	for name, mode := range map[string]string{"plain": "", "pane": "folder_pane = true\n"} {
		t.Run(name, func(t *testing.T) {
			ta, s := panesApp(t, mode)
			a := ta.a
			for _, want := range []string{"[", "]"} {
				found := false
				for _, k := range s.Keys(a) {
					found = found || k.Label == want
				}
				if !found {
					t.Errorf("the key menu has no %s", want)
				}
			}
			open := func(k, want string) {
				t.Helper()
				ta.key(k)
				if a.folder.name != want || a.opening != nil {
					t.Fatalf("%s: folder %q is open, want %q (status %q)", k, a.folder.name, want, a.status)
				}
				if _, ok := a.top().(*IndexScreen); !ok {
					t.Fatalf("%s: the screen is %T", k, a.top())
				}
			}
			open("[", "INBOX")
			if !strings.Contains(a.status, "first folder") {
				t.Fatalf("[ in the first folder: status %q", a.status)
			}
			open("]", "Archive")
			open("]", "Drafts")
			open("[", "Archive")
			open("}", "Drafts")
			open("{", "Archive")
			if mode != "" {
				// The pane shows the open folder.
				if r := s.fl.current(); r == nil || r.folder.Name != "Archive" {
					t.Fatalf("the pane is not on Archive: %+v", r)
				}
			}
			for i := 0; i < 20; i++ {
				ta.key("]")
			}
			if a.folder.name != "Trash" || !strings.Contains(a.status, "last folder") {
				t.Fatalf("] to the end: folder %q, status %q", a.folder.name, a.status)
			}
			open("[", "Sent")
			open("[", "Lists/golang-nuts")

			// A name that holds only folders has no messages: the keys
			// go past it.
			for i, f := range ta.ac.Folders {
				if f.Name == "Lists" {
					ta.ac.Folders[i].NoSelect = true
				}
			}
			if s.fl != nil {
				s.fl.rebuild(a)
			}
			open("[", "Lists/alpine-info")
			open("[", "Junk")
			open("]", "Lists/alpine-info")
			open("[", "Junk")
			open("[", "Drafts")

			// Three keys before the first folder is open: three folders
			// down, in any order the answers come.
			ta.key("home")
			for a.folder.name != "INBOX" {
				ta.key("[")
			}
			var cmds []tea.Cmd
			for i := 0; i < 3; i++ {
				cmd, ok := s.HandleKey(a, "]", tea.KeyPressMsg{})
				if !ok || cmd == nil {
					t.Fatalf("] number %d did nothing", i+1)
				}
				cmds = append(cmds, cmd)
			}
			if ac, name := a.wanted(); ac != ta.ac || name != "Junk" || a.folder.name != "INBOX" {
				t.Fatalf("after ] ] ]: NeoPine waits for %q, %q is open", name, a.folder.name)
			}
			if mode != "" {
				// The bar of the pane is where the keys went.
				ta.run(s.Fetch(a))
				row := paneRow(t, s, "Junk")
				if line := s.View(a, a.w, a.h-4)[row]; !strings.Contains(line[:strings.Index(line, "│")], "48;2;41;46;66") {
					t.Errorf("the bar of the pane is not on Junk: %q", line)
				}
			}
			ta.run(cmds[2])
			ta.run(cmds[0])
			ta.run(cmds[1])
			if a.folder.name != "Junk" || a.opening != nil {
				t.Fatalf("after ] ] ]: folder %q is open", a.folder.name)
			}

			// A folder that does not open: the next key goes past it.
			ta.ac.Folders = append(ta.ac.Folders, mail.Folder{Name: "Ghost", Delim: "/"})
			if s.fl != nil {
				s.fl.rebuild(a)
			}
			open("[", "Junk") // Ghost is before Junk
			if !a.statusErr || !strings.Contains(a.status, "Ghost") {
				t.Fatalf("[ to a folder that is not there: status %q", a.status)
			}
			open("[", "Drafts")
			open("]", "Drafts")
			if !a.statusErr {
				t.Fatalf("] to a folder that is not there: status %q", a.status)
			}
			open("]", "Junk")
			// After another folder was opened, the keys start from it.
			open("]", "Lists/alpine-info")
			open("[", "Junk")
			open("[", "Junk") // Ghost
			ta.key("g")
			for _, r := range "Sent" {
				ta.key(string(r))
			}
			ta.key("enter")
			if a.folder.name != "Sent" {
				t.Fatalf("G Sent: folder %q", a.folder.name)
			}
			open("[", "Lists/golang-nuts")
		})
	}

	// In the folder pane the keys do the same, and its bar goes with
	// them. The keys stay in the pane.
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	ta.key("<")
	ta.key("]")
	ta.key("]")
	if a.folder.name != "Drafts" || !s.inFolders {
		t.Fatalf("] ] in the folder pane: folder %q, keys in the pane: %v", a.folder.name, s.inFolders)
	}
	if r := s.fl.current(); r == nil || r.folder.Name != "Drafts" {
		t.Fatalf("the bar of the pane: %+v", r)
	}
	ta.key("[")
	if r := s.fl.current(); a.folder.name != "Archive" || r == nil || r.folder.Name != "Archive" {
		t.Fatalf("[ in the folder pane: folder %q, bar %+v", a.folder.name, r)
	}
}
