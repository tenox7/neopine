package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
)

// verifyWorld makes a backup of a few folders.
func verifyWorld(t *testing.T, format string) (dir string, s *fakeStore, o Options) {
	dir = filepath.Join(t.TempDir(), "bk")
	s = newFake("a")
	for i := 1; i <= 5; i++ {
		s.add("INBOX", msgText(i, strings.Repeat("some text\r\n", 20)))
	}
	s.add("Old", msgText(6, "old"))
	s.add("Lists/go", msgText(7, "go"))
	o = Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
	mustRun(t, o)
	return dir, s, o
}

func mustVerify(t *testing.T, dir string) *Check {
	t.Helper()
	c, err := Verify(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	return c
}

// mailboxPath is where the copies of a folder are.
func mailboxPath(dir, format, folder string) string {
	if format == FormatEML {
		return filepath.Join(dir, "a", filepath.FromSlash(folder))
	}
	return filepath.Join(dir, "a", filepath.FromSlash(folder)+"."+format)
}

// TestVerifyGood: a good backup passes, and the check changes no file of
// the formats that are plain files.
func TestVerifyGood(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir, _, _ := verifyWorld(t, format)
		before := snapshot(t, dir)
		c := mustVerify(t, dir)
		if !c.OK() || c.Copies != 7 || c.Folders != 3 || c.Accounts != 1 || c.Extra != 0 || c.Format != format {
			t.Fatalf("%+v", c)
		}
		if !strings.HasPrefix(c.Line(), "Backup good: 7 messages in 3 folders of 1 account") {
			t.Errorf("line: %s", c.Line())
		}
		switch format {
		case "eml", "mbox", "mmdf", "maildir", "mh":
			after := snapshot(t, dir)
			delete(before, filepath.Join(stateDir, "lock"))
			delete(after, filepath.Join(stateDir, "lock"))
			for name, data := range before {
				if after[name] != data {
					t.Errorf("verify changed %s", name)
				}
			}
			if len(after) != len(before) {
				t.Errorf("verify made or removed files: %d -> %d", len(before), len(after))
			}
		}
	})
}

// TestVerifyMailboxGone: a mailbox that was removed is told, and the next
// plain run copies the mail again that the server still has.
func TestVerifyMailboxGone(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		dir, s, o := verifyWorld(t, format)
		if err := os.RemoveAll(mailboxPath(dir, format, "INBOX")); err != nil {
			t.Fatal(err)
		}
		s.deleteFolder("Old")
		if err := os.RemoveAll(mailboxPath(dir, format, "Old")); err != nil {
			t.Fatal(err)
		}
		c := mustVerify(t, dir)
		if c.OK() || c.Missing != 6 || c.Changed != 0 {
			t.Fatalf("%+v", c)
		}
		if !strings.Contains(c.Line(), "Backup NOT good: 6 missing") {
			t.Errorf("line: %s", c.Line())
		}
		// INBOX is on the server: a plain run gets it again. Old is not:
		// its mail is lost, and the check keeps telling so.
		if res := mustRun(t, o); res.New != 5 {
			t.Fatalf("run after: %s", resText(res))
		}
		if c := mustVerify(t, dir); c.Missing != 1 || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "a: Old: ") {
			t.Fatalf("after the run: %+v", c)
		}
	})
}

// TestVerifyEML: a file that is gone, a file that changed, a file nobody
// wrote.
func TestVerifyEML(t *testing.T) {
	dir, _, o := verifyWorld(t, FormatEML)
	files := mailFiles(t, dir)
	var inbox []string
	for _, f := range files {
		if strings.HasPrefix(f, "a/INBOX/") {
			inbox = append(inbox, filepath.Join(dir, filepath.FromSlash(f)))
		}
	}
	if len(inbox) != 5 {
		t.Fatalf("files: %q", files)
	}
	os.Remove(inbox[0])
	data, _ := os.ReadFile(inbox[1])
	data[len(data)/2] ^= 0x20
	os.WriteFile(inbox[1], data, 0o600)
	os.WriteFile(filepath.Join(dir, "a", "INBOX", "stray.eml"), []byte("Subject: stray\n\nx\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "a", "INBOX", "notes.txt"), []byte("not mail"), 0o600)
	c := mustVerify(t, dir)
	if c.OK() || c.Missing != 1 || c.Changed != 1 || c.Extra != 1 {
		t.Fatalf("%+v", c)
	}
	if len(c.Problems) != 2 || !strings.Contains(strings.Join(c.Problems, "\n"), "is not the message that was written") || !strings.Contains(strings.Join(c.Problems, "\n"), "1 messages are missing") {
		t.Errorf("problems: %q", c.Problems)
	}
	// A plain run gets the missing one again and counts the stray one.
	// The changed one needs a full run.
	if res := mustRun(t, o); res.New != 1 {
		t.Fatalf("plain run: %s", resText(res))
	}
	if c := mustVerify(t, dir); c.Missing != 0 || c.Changed != 1 || c.Extra != 0 {
		t.Fatalf("after a plain run: %+v", c)
	}
	o.Full = true
	if res := mustRun(t, o); res.New != 1 {
		t.Fatalf("full run: %s", resText(res))
	}
	if c := mustVerify(t, dir); !c.OK() || c.Copies != 9 {
		t.Fatalf("after a full run: %+v", c)
	}
	// The file that changed is still there, next to the good copy: the
	// backup never removes a file.
	if _, err := os.Stat(inbox[1]); err != nil {
		t.Error("the changed file was removed")
	}
	if got := readAll(t, filepath.Join(dir, "a", "INBOX", "notes.txt")); got != "not mail" {
		t.Error("a file that is not mail was touched")
	}
}

// TestVerifyMailboxDamage: a mailbox file that lost its end, in the
// formats with one file for each folder.
func TestVerifyMailboxDamage(t *testing.T) {
	for _, format := range []string{"mbox", "mmdf", "mbx", "mtx", "tenex"} {
		t.Run(format, func(t *testing.T) {
			dir, _, o := verifyWorld(t, format)
			p := mailboxPath(dir, format, "INBOX")
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(p, fi.Size()/2); err != nil {
				t.Fatal(err)
			}
			c := mustVerify(t, dir)
			if c.OK() || c.Missing+c.Changed == 0 {
				t.Fatalf("a mailbox cut in half passed: %+v", c)
			}
			// A full run makes the backup whole (the half message stays
			// where it is). When the format takes no more mail into the
			// damaged file, the run says to move it away.
			o.Full = true
			res, err := Run(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Problems) > 0 {
				if res.Errors != 1 || !strings.Contains(res.Problems[0], "a: INBOX: mailbox a/INBOX."+format) || !strings.Contains(res.Problems[0], "move it out of the backup folder") {
					t.Fatalf("full run: %s", resText(res))
				}
				if res.Folders != 3 {
					t.Fatalf("the other folders were not done: %s", resText(res))
				}
				if err := os.Rename(p, p+".damaged"); err != nil {
					t.Fatal(err)
				}
				res, err = Run(context.Background(), o)
				if err != nil || len(res.Problems) > 0 {
					t.Fatalf("full run after the move: %v %s", err, resText(res))
				}
			}
			if res.New == 0 {
				t.Fatalf("full run: %s", resText(res))
			}
			o.Full = false
			res, err = Run(context.Background(), o)
			if err != nil || res.New != 0 {
				t.Fatalf("run after: %v %s", err, resText(res))
			}
			if c := mustVerify(t, dir); c.Missing != 0 {
				t.Fatalf("after a full run: %+v", c)
			}
			checkHolds(t, dir, format, o.Sources0(t))
		})
	}
}

// Sources0 gives the fake store of the first source back (for checks).
func (o Options) Sources0(t *testing.T) *fakeStore {
	r, err := o.Sources[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	return r.(*fakeStore)
}

// TestVerifyExtra: mail that another program put into a mailbox of the
// backup is counted and kept.
func TestVerifyExtra(t *testing.T) {
	for _, format := range []string{"mbox", "maildir", "mh", "mix"} {
		t.Run(format, func(t *testing.T) {
			dir, _, o := verifyWorld(t, format)
			lf := local.Lookup(format)
			mb, err := lf.Open(mailboxPath(dir, format, "INBOX"), local.Options{TempDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if err := mb.Append([]byte("Subject: from another program\n\nx\n"), nil, time.Now()); err != nil {
				t.Fatal(err)
			}
			mb.Close()
			if c := mustVerify(t, dir); !c.OK() || c.Extra != 1 || !strings.Contains(c.Line(), "1 message more than the backup wrote") {
				t.Fatalf("%+v %s", c, c.Line())
			}
			o.Full = true
			if res := mustRun(t, o); res.New != 0 {
				t.Fatalf("full run: %s", resText(res))
			}
			if c := mustVerify(t, dir); !c.OK() || c.Extra != 0 || c.Copies != 8 {
				t.Fatalf("after a full run: %+v", c)
			}
		})
	}
}

// TestVerifyState: state files that are damaged or gone.
func TestVerifyState(t *testing.T) {
	dir, _, o := verifyWorld(t, FormatEML)
	var states []string
	for name := range tree(t, dir) {
		if strings.HasSuffix(name, stateSuffix) {
			states = append(states, filepath.Join(dir, filepath.FromSlash(name)))
		}
	}
	if len(states) != 3 {
		t.Fatal(states)
	}
	os.WriteFile(states[0], []byte("garbage\n"), 0o600)
	os.Remove(states[1])
	c := mustVerify(t, dir)
	if c.OK() || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "the state file is damaged") || c.Folders != 1 {
		t.Fatalf("%+v", c)
	}
	// The next run makes the state again, from the mail.
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("run: %s", resText(res))
	}
	if c := mustVerify(t, dir); !c.OK() || c.Copies != 7 || c.Folders != 3 {
		t.Fatalf("after the run: %+v", c)
	}
	// Stopped.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Verify(ctx, Options{Dir: dir}); err == nil {
		t.Error("a stopped check gave no error")
	}
}

// TestStat: what the BACKUP screen shows about a folder.
func TestStat(t *testing.T) {
	if info := Stat(""); info.Exists {
		t.Error("no folder: exists")
	}
	if info := Stat(filepath.Join(t.TempDir(), "none")); info.Exists || info.Last != nil {
		t.Error("a folder that is not there: exists")
	}
	if info := Stat(t.TempDir()); info.Exists {
		t.Error("an empty folder: exists")
	}
	dir, s, o := verifyWorld(t, "mbox")
	info := Stat(dir)
	if !info.Exists || info.Format != "mbox" || info.Last == nil || info.Last.Status != "ok" || info.Last.New != 7 || info.Last.Accounts != 1 {
		t.Fatalf("%+v %+v", info, info.Last)
	}
	if time.Since(info.Last.Time) > time.Minute || !strings.Contains(info.Last.Line(), ": 7 new messages") {
		t.Errorf("last run: %v %q", info.Last.Time, info.Last.Line())
	}
	s.errConnect = os.ErrDeadlineExceeded
	Run(context.Background(), o)
	if info := Stat(dir); info.Last.Status != "errors" || info.Last.Errors != 1 || !strings.Contains(info.Last.Line(), "0 new messages, 1 error") {
		t.Fatalf("after a failed run: %+v %q", info.Last, info.Last.Line())
	}
	s.errConnect = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Run(ctx, o)
	if info := Stat(dir); info.Last.Status != "stopped" || !strings.Contains(info.Last.Line(), "stopped before the end") {
		t.Fatalf("after a stopped run: %+v", info.Last)
	}
	// A long log: the last line is found.
	f, _ := os.OpenFile(filepath.Join(dir, filepath.FromSlash(runLog)), os.O_APPEND|os.O_WRONLY, 0o600)
	for i := 0; i < 500; i++ {
		f.WriteString(`{"time":"2026-01-01T00:00:00Z","status":"ok","new":1}` + "\n")
	}
	f.WriteString(`{"time":"2026-06-01T00:00:00Z","status":"ok","new":42}` + "\n")
	f.Close()
	if info := Stat(dir); info.Last == nil || info.Last.New != 42 {
		t.Fatalf("long log: %+v", info.Last)
	}
	// A log with a broken last line: the line before it.
	f, _ = os.OpenFile(filepath.Join(dir, filepath.FromSlash(runLog)), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"time":"2026-07-01T00:0`)
	f.Close()
	if info := Stat(dir); info.Last == nil || info.Last.New != 42 {
		t.Fatalf("broken last line: %+v", info.Last)
	}
	// A format file that is damaged: no backup that Stat knows.
	os.WriteFile(filepath.Join(dir, filepath.FromSlash(metaFile)), []byte("{}"), 0o600)
	if info := Stat(dir); info.Exists {
		t.Error("a damaged format file: exists")
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 1: "1 byte", 1023: "1023 bytes", 1024: "1.0 KB", 1536: "1.5 KB", 5 << 20: "5.0 MB", 3 << 30: "3.0 GB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}
