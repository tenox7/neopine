package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backup"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// backupApp starts the App on the demo account and opens BACKUP. The
// helper waits for slow commands: a backup writes each message to disk.
func backupApp(t *testing.T, general string) (*testApp, *BackupScreen) {
	t.Helper()
	ta := newTestAppWith(t, general, "type = \"demo\"\nemail = \"you@neopine.example\"\n", 60*time.Second)
	ta.key("f2")
	ta.key("b")
	s, ok := ta.a.top().(*BackupScreen)
	if !ok {
		t.Fatalf("B in the main menu: top screen is %T", ta.a.top())
	}
	return ta, s
}

// body is the text of the screen.
func (ta *testApp) body() string {
	return ansi.Strip(strings.Join(ta.a.top().View(ta.a, ta.a.w, ta.a.h-4), "\n"))
}

func backupFiles(dir string) []string {
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && !strings.Contains(p, ".neopine-backup") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestBackupScreen(t *testing.T) {
	ta, _ := backupApp(t, "")
	dir := filepath.Join(config.DataDir(), "backup")
	if !strings.HasPrefix(dir, t.TempDir()[:len(os.TempDir())]) && !strings.Contains(dir, "TestBackupScreen") {
		t.Fatalf("the backup folder of the test is %s", dir)
	}
	body := ta.body()
	for _, want := range []string{"Folder   : " + dir[:20], "Format   : eml - one .eml file", "Accounts : 1 (TestBackupScreen)", "Last run : never", "B copies all mail"} {
		if !strings.Contains(body, want) {
			t.Errorf("the screen lacks %q:\n%s", want, body)
		}
	}
	if len(backupFiles(dir)) != 0 {
		t.Fatal("files before the backup")
	}
	ta.key("b")
	j := ta.a.backup
	if j == nil || j.running || !strings.HasPrefix(j.result, "Backup done: 42 new messages") {
		t.Fatalf("after B: %+v", j)
	}
	if n := len(backupFiles(dir)); n != 42 {
		t.Fatalf("%d files", n)
	}
	if ta.a.status != j.result || ta.a.statusErr {
		t.Errorf("status: %q (error %v)", ta.a.status, ta.a.statusErr)
	}
	body = ta.body()
	if !strings.Contains(body, "Backup done: 42 new messages") || !strings.Contains(body, ": 42 new messages") || strings.Contains(body, "never") {
		t.Errorf("the screen after the backup:\n%s", body)
	}
	// Again: nothing new. Return is B.
	ta.key("enter")
	if j := ta.a.backup; !strings.HasPrefix(j.result, "Backup done: 0 new messages") {
		t.Fatalf("second backup: %q", j.result)
	}
	// Verify.
	ta.key("v")
	if j := ta.a.backup; !j.verify || !strings.HasPrefix(j.result, "Backup good: 42 messages in 9 folders of 1 account") || ta.a.statusErr {
		t.Fatalf("verify: %q", j.result)
	}
	// A file goes away: verify tells it, and B gets it again.
	os.Remove(backupFiles(dir)[0])
	ta.key("v")
	if j := ta.a.backup; !strings.HasPrefix(j.result, "Backup NOT good: 1 missing") || !ta.a.statusErr || len(j.lines) != 1 {
		t.Fatalf("verify of a damaged backup: %q %q", j.result, j.lines)
	}
	if !strings.Contains(ta.body(), "1 messages are missing") {
		t.Errorf("the screen does not show the problem:\n%s", ta.body())
	}
	ta.key("b")
	if j := ta.a.backup; !strings.HasPrefix(j.result, "Backup done: 1 new message ") {
		t.Fatalf("backup after: %q", j.result)
	}
	// Read all.
	ta.key("a")
	if j := ta.a.backup; !strings.HasPrefix(j.result, "Backup done: 0 new messages") {
		t.Fatalf("read all: %q", j.result)
	}
	// The backup changed nothing in the mail.
	if n := len(ta.uids("INBOX")); n != 12 {
		t.Errorf("INBOX has %d messages", n)
	}
	// E leaves the screen.
	ta.key("e")
	if _, ok := ta.a.top().(*MainMenu); !ok {
		t.Errorf("after E: %T", ta.a.top())
	}
}

// TestBackupMenu: BACKUP is in the main menu, by key, by Return and by
// the mouse. B outside the main menu is not Backup.
func TestBackupMenu(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("b") // in the index
	if _, ok := ta.a.top().(*BackupScreen); ok {
		t.Fatal("B in the index opened BACKUP")
	}
	ta.key("f2")
	menu := ta.a.top().(*MainMenu)
	found := -1
	for i, it := range mainItems {
		if it.key == "B" && it.name == "BACKUP" {
			found = i
		}
	}
	if found < 0 {
		t.Fatal("no BACKUP in the main menu")
	}
	if !strings.Contains(ta.body(), "BACKUP") || !strings.Contains(ta.body(), "Copy all mail into files") {
		t.Errorf("menu:\n%s", ta.body())
	}
	menu.sel = found
	ta.key("enter")
	if _, ok := ta.a.top().(*BackupScreen); !ok {
		t.Fatalf("Return on BACKUP: %T", ta.a.top())
	}
	ta.key("<")
	for row, i := range menu.rows {
		if i == found {
			ta.run(menu.Mouse(ta.a, MouseEvent{Y: row, Kind: MouseDouble}))
		}
	}
	if _, ok := ta.a.top().(*BackupScreen); !ok {
		t.Fatalf("double click on BACKUP: %T", ta.a.top())
	}
	if !strings.Contains(helpMain, "BACKUP") || !strings.Contains(ta.a.top().Help(), "HELP FOR BACKUP") {
		t.Error("no help")
	}
}

// TestBackupSettings: D and F change the folder and the format, and the
// config file keeps them.
func TestBackupSettings(t *testing.T) {
	ta, s := backupApp(t, "")
	other := filepath.Join(t.TempDir(), "other place")
	ta.key("d")
	if ta.a.prompt == nil || ta.a.prompt.Label != "Backup folder: " {
		t.Fatalf("D: prompt %+v", ta.a.prompt)
	}
	ta.a.prompt.Input.Set(other)
	ta.key("enter")
	if ta.a.cfg.General.BackupDir != other || backup.Dir(ta.a.cfg) != other {
		t.Fatalf("folder: %q", ta.a.cfg.General.BackupDir)
	}
	ta.key("f")
	// (The tests of this package have only the mbox formats; NeoPine has all.)
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Note, "Formats: eml, mbox") {
		t.Fatalf("F: prompt %+v", ta.a.prompt)
	}
	ta.a.prompt.Input.Set("zip")
	ta.key("enter")
	if ta.a.cfg.General.BackupFormat != "" || !ta.a.statusErr || !strings.Contains(ta.a.status, `No format "zip"`) {
		t.Fatalf("a wrong format: %q %q", ta.a.cfg.General.BackupFormat, ta.a.status)
	}
	ta.key("f")
	ta.a.prompt.Input.Set(" MBox ")
	ta.key("enter")
	if ta.a.cfg.General.BackupFormat != "mbox" || s.format(ta.a) != "mbox" {
		t.Fatalf("format: %q", ta.a.cfg.General.BackupFormat)
	}
	saved, err := config.Load("")
	if err != nil || saved.General.BackupDir != other || saved.General.BackupFormat != "mbox" {
		t.Fatalf("the config file: %v %q %q", err, saved.General.BackupDir, saved.General.BackupFormat)
	}
	if !strings.Contains(ta.body(), "Format   : mbox - one file for each folder") {
		t.Errorf("screen:\n%s", ta.body())
	}
	ta.key("b")
	if _, err := os.Stat(filepath.Join(other, ta.ac.Name(), "INBOX.mbox")); err != nil {
		t.Fatalf("no mbox in the new folder: %v (%q)", err, ta.a.backup.result)
	}
	// The folder has a backup now: it keeps its format.
	ta.key("f")
	ta.a.prompt.Input.Set("eml")
	ta.key("enter")
	if !strings.Contains(ta.a.status, "keeps its format (mbox)") || s.format(ta.a) != "mbox" {
		t.Fatalf("status: %q, format %q", ta.a.status, s.format(ta.a))
	}
	ta.key("b")
	if j := ta.a.backup; !strings.Contains(j.result, "the backup has another format: mbox") || !ta.a.statusErr {
		t.Fatalf("backup with another format: %q", j.result)
	}
	// V with no backup in the folder.
	ta.key("d")
	ta.a.prompt.Input.Set(filepath.Join(t.TempDir(), "empty"))
	ta.key("enter")
	ta.key("v")
	if !strings.Contains(ta.a.status, "No backup in") {
		t.Fatalf("V without a backup: %q", ta.a.status)
	}
	// An empty folder name is the default folder again.
	ta.key("d")
	ta.a.prompt.Input.Set("  ")
	ta.key("enter")
	if backup.Dir(ta.a.cfg) != backup.DefaultDir() {
		t.Fatalf("default folder: %q", backup.Dir(ta.a.cfg))
	}
	// Setup has the same two options.
	for _, name := range []string{"backup-dir", "backup-format"} {
		found := false
		for _, o := range options {
			if o.name == name {
				found = true
				if err := o.set(ta.a.cfg, "mmdf"); err != nil {
					t.Error(err)
				}
				if o.get(ta.a.cfg) != "mmdf" {
					t.Errorf("%s: %q", name, o.get(ta.a.cfg))
				}
				if name == "backup-format" && o.set(ta.a.cfg, "zip") == nil {
					t.Error("Setup takes the format zip")
				}
			}
		}
		if !found {
			t.Errorf("no option %s in Setup", name)
		}
	}
}

// gate is a store whose Fetch waits until the test lets it go, to hold a
// backup in the middle.
type gate struct {
	mail.Store
	mu      sync.Mutex
	waiting chan struct{} // gets a value when a Fetch waits
	open    chan struct{} // closed: Fetch goes on
}

func (g *gate) Fetch(ctx context.Context, folder string, uid mail.UID) (*mail.Message, error) {
	select {
	case g.waiting <- struct{}{}:
	default:
	}
	select {
	case <-g.open:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.Store.Fetch(ctx, folder, uid)
}

var gates sync.Map // account name -> *gate

func init() {
	backend.RegisterStore("gatetest", func(acct *config.Account, env backend.Env) (mail.Store, error) {
		demo := *acct
		demo.Type = "demo"
		st, err := backend.NewStore(&demo, env)
		if err != nil {
			return nil, err
		}
		g := &gate{Store: st, waiting: make(chan struct{}, 1), open: make(chan struct{})}
		if old, ok := gates.Load(acct.Name); ok {
			return old.(*gate), nil
		}
		gates.Store(acct.Name, g)
		return g, nil
	})
}

// TestBackupStop: ^C stops a backup that runs; quit stops it too. The
// part that is done stays, and the next backup goes on.
func TestBackupStop(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"gatetest\"\nemail = \"you@neopine.example\"\n", 150*time.Millisecond)
	v, _ := gates.Load(t.Name())
	g := v.(*gate)
	ta.key("f2")
	ta.key("b")
	// The events of the backup come from another goroutine: keep them.
	var mu sync.Mutex
	var events []tea.Msg
	ta.a.SetSend(func(m tea.Msg) {
		mu.Lock()
		events = append(events, m)
		mu.Unlock()
	})
	done := make(chan tea.Msg, 1)
	cmd := ta.a.startBackup(false, false)
	go func() { done <- cmd() }()
	select {
	case <-g.waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the backup did not start to read")
	}
	j := ta.a.backup
	if !j.running {
		t.Fatal("not running")
	}
	if got := ta.a.top().Info(ta.a); got != "Running..." {
		t.Errorf("title bar: %q", got)
	}
	keys := ta.a.top().Keys(ta.a)
	if len(keys) != 3 || keys[2].Label != "^C" || keys[2].Name != "Stop" {
		t.Errorf("keys while it runs: %+v", keys)
	}
	// A second backup, or a change of the folder, is refused.
	for _, k := range []string{"b", "a", "v", "d", "f", "enter"} {
		ta.key(k)
		if !ta.a.statusErr || !strings.Contains(ta.a.status, "A backup runs") || ta.a.prompt != nil || ta.a.backup != j {
			t.Fatalf("%s while a backup runs: %q", k, ta.a.status)
		}
	}
	// The user leaves the screen and comes back: the backup goes on.
	ta.key("<")
	if _, ok := ta.a.top().(*MainMenu); !ok || !j.running {
		t.Fatalf("after <: %T running=%v", ta.a.top(), j.running)
	}
	ta.key("b")
	// The events so far reach the screen.
	mu.Lock()
	got := events
	events = nil
	mu.Unlock()
	for _, m := range got {
		ta.msg(m)
	}
	// The run counted all folders before it began to read.
	if len(j.lines) != 2 || j.lines[0] != "Counted 42 messages in 9 folders: 42 to read" || !strings.Contains(j.lines[1], ": INBOX: reading 12 of 12") {
		t.Fatalf("lines: %q", j.lines)
	}
	if !strings.Contains(ta.body(), "INBOX: reading 12 of 12") || !strings.Contains(ta.body(), "0 new messages (0 bytes), 0 errors so far") {
		t.Errorf("screen while it runs:\n%s", ta.body())
	}
	// The bar: nothing is read yet, so no speed and no time left.
	if body := ta.body(); !strings.Contains(body, strings.Repeat(ta.a.th.Icons.BarEmpty, 20)+" 0%") || !strings.Contains(body, "\n  0 of 42 messages\n") {
		t.Errorf("no bar while it runs:\n%s", body)
	}
	// ^C stops it, and does not quit NeoPine.
	ta.key("ctrl+c")
	if ta.a.quitting || !strings.Contains(ta.a.status, "Stopping the backup") {
		t.Fatalf("^C: quitting=%v status=%q", ta.a.quitting, ta.a.status)
	}
	var m tea.Msg
	select {
	case m = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the backup did not stop")
	}
	ta.msg(m)
	if j.running || !strings.HasPrefix(j.result, "Backup stopped: 0 new messages") || !strings.Contains(j.result, "Run it again to go on.") || !ta.a.statusErr {
		t.Fatalf("after ^C: running=%v %q", j.running, j.result)
	}
	select {
	case <-j.done:
	default:
		t.Error("done is not closed")
	}
	if got := ta.a.top().Info(ta.a); got != "" {
		t.Errorf("title bar after: %q", got)
	}
	// With no backup running, ^C is the quit of every screen.
	ta.key("ctrl+c")
	if !ta.a.quitting {
		t.Error("^C with no backup running did not quit")
	}
}

// TestBackupQuit: quit stops a backup that runs; StopBackup (main calls
// it) waits for it.
func TestBackupQuit(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"gatetest\"\nemail = \"you@neopine.example\"\n", 150*time.Millisecond)
	v, _ := gates.Load(t.Name())
	g := v.(*gate)
	if got := ta.a.StopBackup(time.Second); got != nil {
		t.Fatalf("StopBackup with no backup: %q", got)
	}
	done := make(chan tea.Msg, 1)
	cmd := ta.a.startBackup(false, false)
	go func() { done <- cmd() }()
	select {
	case <-g.waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the backup did not start to read")
	}
	ta.key("q")
	if !ta.a.quitting {
		t.Fatal("did not quit")
	}
	if got := ta.a.StopBackup(20 * time.Second); got != nil {
		t.Fatalf("StopBackup: %q", got)
	}
	m := (<-done).(backupDoneMsg)
	if m.err == nil || m.res == nil || m.res.New != 0 {
		t.Fatalf("the stopped backup: %+v %v", m.res, m.err)
	}
	// The next backup gets all (the gate is open now).
	close(g.open)
	ta2 := newTestAppWith(t, "", "type = \"gatetest\"\nemail = \"you@neopine.example\"\n", 60*time.Second)
	ta2.run(ta2.a.startBackup(false, false))
	if j := ta2.a.backup; j.running || !strings.HasPrefix(j.result, "Backup done: 42 new messages") {
		t.Fatalf("the next backup: %q", j.result)
	}
}

// TestBackupView: the screen at every size, with a long log.
func TestBackupView(t *testing.T) {
	ta, s := backupApp(t, "")
	ta.a.backup = &backupJob{running: true, last: backup.Event{Account: "acct", Folder: strings.Repeat("folder/", 40), Done: 5, Todo: 9}}
	for i := 0; i < 500; i++ {
		ta.a.backupEvent(backupEventMsg{job: ta.a.backup, ev: backup.Event{Account: "a", Text: strings.Repeat("a long line of the log ", 20)}})
	}
	if n := len(ta.a.backup.lines); n != backupLines {
		t.Fatalf("%d lines kept", n)
	}
	// An event of a backup that is not the current one is dropped.
	ta.a.backupEvent(backupEventMsg{job: &backupJob{}, ev: backup.Event{Text: "old"}})
	if got := ta.a.backup.lines[backupLines-1]; strings.Contains(got, "old") {
		t.Error("an event of an old backup is on the screen")
	}
	for _, size := range [][2]int{{100, 30}, {80, 24}, {40, 12}, {20, 8}, {200, 60}, {22, 5}} {
		ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, k := range []string{"up", "up", "k", "-", "down", "j", "space"} {
			ta.key(k)
			v := ta.a.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) > ta.a.h {
				t.Fatalf("%v: %d lines", size, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > ta.a.w {
					t.Fatalf("%v: a line of %d columns: %q", size, w, ansi.Strip(l))
				}
			}
		}
	}
	for i := 0; i < 1000; i++ {
		ta.key("up")
	}
	ta.a.View()
	if s.top > len(ta.a.backup.lines) {
		t.Errorf("scrolled past the log: %d", s.top)
	}
	ta.run(s.Mouse(ta.a, MouseEvent{Kind: MouseWheelDown}))
	ta.run(s.Mouse(ta.a, MouseEvent{Kind: MouseWheelUp}))
	// A result with problems.
	ta.a.backup.running = false
	ta.a.backupDone(backupDoneMsg{job: ta.a.backup, res: &backup.Result{Problems: []string{"acct: INBOX: message 5: gone"}, Stats: backup.Stats{Errors: 1}}})
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "Backup NOT complete, 1 error") {
		t.Errorf("status: %q", ta.a.status)
	}
	if got := ta.a.backup.lines[len(ta.a.backup.lines)-1]; got != "acct: INBOX: message 5: gone" {
		t.Errorf("last line: %q", got)
	}
	// A backup that could not start.
	ta.a.backupDone(backupDoneMsg{job: ta.a.backup, err: backup.ErrLocked})
	if !strings.Contains(ta.a.status, "Backup failed: another backup is running") {
		t.Errorf("status: %q", ta.a.status)
	}
}

// TestBackupProgress: while a backup runs, the screen shows the count,
// then a bar, the speed and the time left.
func TestBackupProgress(t *testing.T) {
	ta, _ := backupApp(t, "")
	job := &backupJob{running: true}
	ta.a.backup = job
	ev := func(e backup.Event) string {
		ta.a.backupEvent(backupEventMsg{job: job, ev: e})
		return ta.body()
	}
	// Before the first event: no numbers that are not known.
	if body := ta.body(); strings.Contains(body, "Counting") || strings.Contains(body, "%") {
		t.Errorf("before the first event:\n%s", body)
	}
	body := ev(backup.Event{Account: "Work", Folder: "INBOX", Counting: true, Total: backup.Total{Folders: 12, Messages: 3456, Todo: 3000}})
	if !strings.Contains(body, "Counting: 12 folders, 3456 messages  (Work)") || strings.Contains(body, "%") {
		t.Errorf("counting:\n%s", body)
	}
	// The line of the count is in the log, with no account before it.
	body = ev(backup.Event{Text: "Counted 3456 messages in 12 folders: 3000 to read", Total: backup.Total{Folders: 12, Messages: 3456, Todo: 3000}})
	if !strings.Contains(body, "\n  Counted 3456 messages in 12 folders: 3000 to read") || strings.Contains(body, "Counting:") {
		t.Errorf("counted:\n%s", body)
	}
	tot := backup.Total{Folders: 12, Messages: 3456, Todo: 3000, Done: 750, Elapsed: 30 * time.Second}
	body = ev(backup.Event{Account: "Work", Folder: "INBOX", Done: 50, Todo: 200, Total: tot})
	full, empty := ta.a.th.Icons.BarFull, ta.a.th.Icons.BarEmpty
	if full == "" || empty == "" || full == empty {
		t.Fatalf("bar cells: %q %q", full, empty)
	}
	// 100 columns: the bar has 50 cells.
	bar := strings.Repeat(full, 12) + strings.Repeat(empty, 38) + " 25%"
	for _, want := range []string{bar, "750 of 3000 messages, 25 a second, about 2 min left", "Work: INBOX: 50 of 200", "0 new messages"} {
		if !strings.Contains(body, want) {
			t.Errorf("the screen lacks %q:\n%s", want, body)
		}
	}
	// Each look has cells for the bar, and the bar fits a small screen.
	for _, look := range []string{"modern", "alpine", "vt"} {
		th := NewTheme(look, ta.a.cfg.General, ta.a.cfg.Theme)
		if th.Icons.BarFull == "" || th.Icons.BarEmpty == "" || th.Icons.BarFull == th.Icons.BarEmpty {
			t.Errorf("look %s: bar cells %q %q", look, th.Icons.BarFull, th.Icons.BarEmpty)
		}
	}
	for _, size := range [][2]int{{80, 24}, {40, 12}, {20, 8}, {200, 50}} {
		ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, l := range strings.Split(ta.a.View().Content, "\n") {
			if w := ansi.StringWidth(l); w > ta.a.w {
				t.Fatalf("%v: a line of %d columns: %q", size, w, ansi.Strip(l))
			}
		}
		if size[1] >= 24 && !strings.Contains(ta.body(), "25%") {
			t.Errorf("%v: no bar:\n%s", size, ta.body())
		}
	}
	// The end: the bar goes away with the run.
	job.running = false
	ta.a.backupDone(backupDoneMsg{job: job, res: &backup.Result{Stats: backup.Stats{New: 3000}}})
	if body := ta.body(); strings.Contains(body, "%") || !strings.Contains(body, "Backup done: 3000 new messages") {
		t.Errorf("after the run:\n%s", body)
	}
	// A check of the backup has no bar.
	job = &backupJob{running: true, verify: true}
	ta.a.backup = job
	if body := ev(backup.Event{Total: tot}); strings.Contains(body, "%") {
		t.Errorf("verify:\n%s", body)
	}
}
