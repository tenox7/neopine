package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backup"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// cli is a test of "neopine backup": NeoPine's own directories are in a
// temporary folder, and the keychain is not the real one.
type cli struct {
	t    *testing.T
	root string
}

func newCLI(t *testing.T, cfg string) *cli {
	t.Helper()
	keyring.MockInit()
	root := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(root, "cache"))
	t.Setenv("NEOPINE_DATA_DIR", filepath.Join(root, "data"))
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg != "" {
		if err := os.WriteFile(filepath.Join(root, "config", "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &cli{t: t, root: root}
}

// run runs "neopine backup ARGS" and returns the exit status and what it
// wrote.
func (c *cli) run(args ...string) (code int, stdout, stderr string) {
	c.t.Helper()
	var out, errw bytes.Buffer
	code = runBackup(context.Background(), args, backupDefaults{}, &out, &errw)
	return code, out.String(), errw.String()
}

func (c *cli) files(dir string) []string {
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && !strings.Contains(p, ".neopine-backup") {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func TestBackupDemo(t *testing.T) {
	c := newCLI(t, "")
	dir := filepath.Join(c.root, "out")
	code, out, errs := c.run("-demo", dir)
	if code != 0 || errs != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{"Backup to " + dir + "\n", "Demo: INBOX: reading 12 of 12\n", "Backup done: 42 new messages (", "format eml. Read: 42 messages in 9 folders of 1 account.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if n := len(c.files(dir)); n != 42 {
		t.Fatalf("%d files", n)
	}
	// Again: nothing new. The options may follow the folder.
	code, out, _ = c.run(dir, "-demo", "-q")
	if code != 0 || !strings.HasPrefix(out, "Backup done: 0 new messages (0 bytes)") || strings.Count(out, "\n") != 1 {
		t.Fatalf("second run: exit %d\n%s", code, out)
	}
	// The check.
	code, out, errs = c.run("-verify", dir)
	if code != 0 || !strings.HasPrefix(out, "Backup good: 42 messages in 9 folders of 1 account") || errs != "" {
		t.Fatalf("verify: exit %d\n%s\n%s", code, out, errs)
	}
	os.Remove(filepath.Join(dir, c.files(dir)[0]))
	code, out, errs = c.run("-verify", dir)
	if code != 1 || !strings.HasPrefix(out, "Backup NOT good: 1 missing, 0 changed") || !strings.Contains(errs, "1 messages are missing") {
		t.Fatalf("verify of a damaged backup: exit %d\n%s\n%s", code, out, errs)
	}
	// The next run gets the message again.
	if code, out, _ = c.run("-demo", "-q", dir); code != 0 || !strings.HasPrefix(out, "Backup done: 1 new message (") {
		t.Fatalf("run after: exit %d\n%s", code, out)
	}
	if code, _, _ = c.run("-verify", dir); code != 0 {
		t.Fatalf("verify after: exit %d", code)
	}
	// A full run reads all and adds nothing.
	if code, out, _ = c.run("-demo", "-full", "-q", dir); code != 0 || !strings.HasPrefix(out, "Backup done: 0 new messages") {
		t.Fatalf("full run: exit %d\n%s", code, out)
	}
}

func TestBackupFormats(t *testing.T) {
	c := newCLI(t, "")
	code, out, _ := c.run("-formats")
	if code != 0 || strings.Count(out, "\n") != len(backup.Formats()) || !strings.HasPrefix(out, "eml      one .eml file for each message") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, format := range backup.Formats() {
		dir := filepath.Join(c.root, format)
		code, out, errs := c.run("-demo", "-q", "-format", format, dir)
		if code != 0 || !strings.Contains(out, "format "+format+".") {
			t.Fatalf("%s: exit %d\n%s\n%s", format, code, out, errs)
		}
		if code, out, errs = c.run("-verify", dir); code != 0 {
			t.Fatalf("%s: verify: exit %d\n%s\n%s", format, code, out, errs)
		}
		// The format of a backup stays.
		other := "eml"
		if format == "eml" {
			other = "mbox"
		}
		code, _, errs = c.run("-demo", "-format", other, dir)
		if code != 1 || !strings.Contains(errs, "the backup has another format: "+format) {
			t.Fatalf("%s: another format: exit %d\n%s", format, code, errs)
		}
		// With no format given, the backup's own is used.
		if code, out, _ = c.run("-demo", "-q", dir); code != 0 || !strings.Contains(out, "0 new messages") {
			t.Fatalf("%s: no format given: exit %d\n%s", format, code, out)
		}
	}
	if code, _, errs := c.run("-demo", "-format", "zip", filepath.Join(c.root, "z")); code != 1 || !strings.Contains(errs, `unknown backup format "zip"`) {
		t.Fatalf("unknown format: exit %d\n%s", code, errs)
	}
}

func TestBackupUsage(t *testing.T) {
	c := newCLI(t, "")
	if code, _, errs := c.run("-h"); code != 0 || !strings.Contains(errs, "usage: neopine backup [options] [folder]") || !strings.Contains(errs, "-verify") {
		t.Fatalf("-h: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run("-nosuch"); code != 2 || !strings.Contains(errs, "flag provided but not defined") {
		t.Fatalf("bad option: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run("-demo", "a", "b"); code != 2 || !strings.Contains(errs, "one folder, not 2: a b") {
		t.Fatalf("two folders: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run(); code != 1 || !strings.Contains(errs, "no accounts in the config") {
		t.Fatalf("no accounts: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run("-demo", "-account", "Nobody"); code != 1 || !strings.Contains(errs, `no account "Nobody"`) {
		t.Fatalf("unknown account: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run("-verify", filepath.Join(c.root, "none")); code != 1 || errs == "" {
		t.Fatalf("verify of nothing: exit %d\n%s", code, errs)
	}
	if code, _, errs := c.run("-c", filepath.Join(c.root, "bad.toml"), "-demo"); code != 0 {
		t.Fatalf("a config file that is not there is an empty config: exit %d\n%s", code, errs)
	}
	os.WriteFile(filepath.Join(c.root, "bad.toml"), []byte("not toml ["), 0o600)
	if code, _, errs := c.run("-c", filepath.Join(c.root, "bad.toml"), "-demo"); code != 1 || errs == "" {
		t.Fatalf("a bad config file: exit %d\n%s", code, errs)
	}
	// Nothing was written outside the test's folders.
	if _, err := os.Stat(filepath.Join(c.root, "data", "backup")); err != nil {
		t.Errorf("the default folder is not in NeoPine's data folder: %v", err)
	}
}

// mailAccounts makes a config with a maildir account, a local account and
// an IMAP account that cannot connect.
func mailAccounts(t *testing.T, c *cli, extra string) {
	t.Helper()
	md := filepath.Join(c.root, "Maildir")
	lm := filepath.Join(c.root, "mail")
	os.MkdirAll(lm, 0o700)
	cfg := fmt.Sprintf(`[general]
keyring = false
%s
[[account]]
name = "Home"
type = "maildir"
path = %q

[[account]]
name = "Shell"
type = "local"
path = %q
inbox_path = %q
folder_format = "mbx"
`, extra, md, lm, filepath.Join(c.root, "spool"))
	if err := os.WriteFile(filepath.Join(c.root, "config", "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	conf, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, acct := range conf.Accounts {
		st, err := backend.NewStore(acct, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"Sent", "Trash"} {
			if err := st.CreateFolder(ctx, f); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 9; i++ {
			raw := fmt.Sprintf("From: a@example.com\r\nSubject: %s %d\r\nDate: Tue, 01 Dec 2026 10:00:%02d +0000\r\n\r\nbody\r\n", acct.Name, i, i)
			if err := st.Append(ctx, []string{"INBOX", "Sent", "Trash"}[i%3], []byte(raw), []mail.Flag{mail.FlagSeen}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		st.Close()
	}
}

func TestBackupAccounts(t *testing.T) {
	c := newCLI(t, "")
	mailAccounts(t, c, "")
	// The default folder is in NeoPine's data folder.
	code, out, errs := c.run()
	dir := filepath.Join(c.root, "data", "backup")
	if code != 0 || !strings.Contains(out, "Backup to "+dir) || !strings.Contains(out, "Backup done: 18 new messages") || !strings.Contains(out, "in 6 folders of 2 accounts") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{"Home/INBOX/20261201-100000_Home-0_", "Shell/Sent/20261201-100001_Shell-1_"} {
		if !strings.Contains(strings.Join(c.files(dir), "\n"), want) {
			t.Errorf("no file %s*: %q", want, c.files(dir))
		}
	}
	// One account, one folder, not a folder.
	d2 := filepath.Join(c.root, "two")
	if code, out, _ = c.run("-q", "-account", "Shell", d2); code != 0 || !strings.Contains(out, "9 new messages") || !strings.Contains(out, "of 1 account") {
		t.Fatalf("-account: exit %d\n%s", code, out)
	}
	d3 := filepath.Join(c.root, "three")
	if code, out, _ = c.run("-q", "-folder", "inbox", "-folder", "Sent", d3); code != 0 || !strings.Contains(out, "12 new messages") || !strings.Contains(out, "in 4 folders") {
		t.Fatalf("-folder: exit %d\n%s", code, out)
	}
	if code, out, _ = c.run("-q", "-exclude", "Trash", "-account", "Home", "-account", "Shell", d3); code != 0 || !strings.Contains(out, "0 new messages") {
		t.Fatalf("-exclude: exit %d\n%s", code, out)
	}
	if code, out, _ = c.run("-q", d3); code != 0 || !strings.Contains(out, "6 new messages") {
		t.Fatalf("the rest: exit %d\n%s", code, out)
	}
}

// TestBackupConfig: backup_dir and backup_format of the config.
func TestBackupConfig(t *testing.T) {
	c := newCLI(t, "")
	dir := filepath.Join(c.root, "from-config")
	mailAccounts(t, c, fmt.Sprintf("backup_dir = %q\nbackup_format = \"maildir\"", dir))
	code, out, errs := c.run("-q")
	if code != 0 || !strings.Contains(out, "in "+dir+", format maildir.") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(dir, "Home", "INBOX.maildir", "cur")); err != nil {
		t.Error(err)
	}
	// The folder and the format on the command line win.
	other := filepath.Join(c.root, "other")
	if code, out, _ = c.run("-q", "-format", "mbox", other); code != 0 || !strings.Contains(out, "in "+other+", format mbox.") {
		t.Fatalf("on the command line: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(other, "Shell", "Sent.mbox")); err != nil {
		t.Error(err)
	}
}

// TestBackupErrors: an account that fails gives exit status 1, and the
// other accounts are backed up.
func TestBackupErrors(t *testing.T) {
	c := newCLI(t, "")
	mailAccounts(t, c, "")
	// An IMAP account on a port where nothing listens, with a password
	// from a command (no terminal, no keychain).
	f, _ := os.OpenFile(filepath.Join(c.root, "config", "config.toml"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("\n[[account]]\nname = \"Gone\"\ntype = \"imap\"\nimap = \"127.0.0.1:1\"\nimap_tls = \"none\"\nusername = \"x\"\npassword_cmd = \"echo neopine\"\n")
	f.Close()
	dir := filepath.Join(c.root, "out")
	code, out, errs := c.run(dir)
	if code != 1 || !strings.Contains(errs, "Gone: cannot connect: ") || !strings.Contains(out, "Backup NOT complete, 1 error: 18 new messages") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if strings.Contains(out+errs, "neopine\n") && strings.Contains(out+errs, "echo neopine") {
		t.Errorf("the password command is in the output:\n%s\n%s", out, errs)
	}
	// Stopped before the start (^C).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var o, e bytes.Buffer
	if code := runBackup(ctx, []string{filepath.Join(c.root, "stopped")}, backupDefaults{}, &o, &e); code != 1 || !strings.Contains(o.String(), "Backup stopped: 0 new messages") || !strings.Contains(o.String(), "Run it again to go on.") {
		t.Fatalf("stopped: exit %d\n%s\n%s", code, o.String(), e.String())
	}
	// A backup folder that cannot be made.
	file := filepath.Join(c.root, "file")
	os.WriteFile(file, nil, 0o600)
	if code, _, errs := c.run(filepath.Join(file, "sub")); code != 1 || !strings.HasPrefix(errs, "neopine backup: ") {
		t.Fatalf("bad folder: exit %d\n%s", code, errs)
	}
}

// TestBackupDefaults: the options given before the word "backup".
func TestBackupDefaults(t *testing.T) {
	c := newCLI(t, "")
	var out, errw bytes.Buffer
	dir := filepath.Join(c.root, "out")
	debug := filepath.Join(c.root, "debug.log")
	code := runBackup(context.Background(), []string{"-q", dir}, backupDefaults{demo: true, debug: debug}, &out, &errw)
	if code != 0 || !strings.Contains(out.String(), "42 new messages") {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errw.String())
	}
	if _, err := os.Stat(debug); err != nil {
		t.Errorf("no debug log: %v", err)
	}
}

func TestBackupPrinter(t *testing.T) {
	var out, errw bytes.Buffer
	cols := 100
	p := &backupPrinter{out: &out, err: &errw, tty: true, cols: func() int { return cols }}
	sec := time.Second
	counted := backup.Total{Folders: 2, Messages: 40, Todo: 40}
	read := func(done int, d time.Duration) backup.Event {
		t := counted
		t.Done, t.Elapsed = done, d
		return backup.Event{Account: "a", Folder: "INBOX", Done: done, Todo: 40, Total: t}
	}
	p.event(backup.Event{Account: "a", Counting: true})
	p.event(backup.Event{Account: "a", Folder: "INBOX", Counting: true, Total: backup.Total{Folders: 1, Messages: 40}}) // too soon: not shown
	p.event(backup.Event{Text: counted.Counted()})
	p.event(read(1, sec)) // too soon
	p.last = time.Time{}
	p.event(read(10, 5*sec))
	p.event(read(11, 5*sec)) // too soon
	p.event(backup.Event{Account: "a", Text: "Sent: reading 1 of 1"})
	p.event(backup.Event{Account: "a", Text: "a: Sent: message 1: gone", Err: true})
	p.event(read(40, 20*sec)) // the end: always shown
	p.clear()
	want := "\r\x1b[KCounting: 0 folders, 0 messages  a" +
		"\r\x1b[KCounted 40 messages in 2 folders: 40 to read\n" +
		"\r\x1b[K[######...................] 25%  10/40  2.0/s  15 s left  a: INBOX" +
		"\r\x1b[Ka: Sent: reading 1 of 1\n" +
		"\r\x1b[K[#########################] 100%  40/40  2.0/s  a: INBOX" +
		"\r\x1b[K"
	if got := out.String(); got != want {
		t.Errorf("terminal:\n%q\n%q", got, want)
	}
	if errw.String() != "a: Sent: message 1: gone\n" {
		t.Errorf("errors: %q", errw.String())
	}

	// The line is never as wide as the terminal: it would wrap. A narrow
	// terminal gets no bar. A name from the server cannot send an escape.
	ev := read(10, 5*sec)
	ev.Folder = "Arch\x1b[2Jive/" + strings.Repeat("\u00e9t\u00e9/", 30)
	for cols = 1; cols <= 200; cols++ {
		line := p.line(ev)
		if w := msg.Width(line); w >= cols && cols > 1 || strings.ContainsRune(line, 0x1b) {
			t.Fatalf("%d columns: a line of %d: %q", cols, w, line)
		}
		if bar := strings.HasPrefix(line, "["); bar != (cols >= 60) {
			t.Errorf("%d columns: bar %v: %q", cols, bar, line)
		}
	}
	cols = 0 // not known: 80
	if line := p.line(read(10, 5*sec)); line != "[#####...............] 25%  10/40  2.0/s  15 s left  a: INBOX" {
		t.Errorf("width not known: %q", line)
	}
	// Nothing to read: no line.
	if line := p.line(backup.Event{Account: "a", Total: backup.Total{Folders: 2, Messages: 40}}); line != "" {
		t.Errorf("nothing to read: %q", line)
	}

	// Not a terminal: the lines of the log, no bar.
	out.Reset()
	errw.Reset()
	p = &backupPrinter{out: &out, err: &errw}
	p.event(backup.Event{Account: "a", Counting: true})
	p.event(backup.Event{Text: counted.Counted()})
	p.event(read(40, 20*sec))
	p.event(backup.Event{Account: "a", Text: "Sent: reading 1 of 1"})
	p.clear()
	if got, want := out.String(), "Counted 40 messages in 2 folders: 40 to read\na: Sent: reading 1 of 1\n"; got != want {
		t.Errorf("not a terminal:\n%q\n%q", got, want)
	}
	// Quiet: only the errors.
	out.Reset()
	errw.Reset()
	p = &backupPrinter{out: &out, err: &errw, quiet: true}
	p.event(backup.Event{Text: counted.Counted()})
	p.event(read(1, sec))
	p.event(backup.Event{Account: "a", Text: "Sent: reading 1 of 1"})
	p.event(backup.Event{Account: "a", Text: "bad", Err: true})
	if out.String() != "" || errw.String() != "bad\n" {
		t.Errorf("quiet: %q %q", out.String(), errw.String())
	}
}
