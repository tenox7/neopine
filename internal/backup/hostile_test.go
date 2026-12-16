package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"
)

// outside lists everything in the parent folder of a backup but the
// backup itself: a backup must never write there.
func outside(t testing.TB, parent, backup string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(parent, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == backup {
			return filepath.SkipDir
		}
		if p != parent {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestHostileNames: folder and account names that try to leave the backup
// folder, or that a file system cannot take. Every message is in the
// backup, and nothing is outside it.
func TestHostileNames(t *testing.T) {
	formats := []string{"eml", "mbox"}
	if long() {
		formats = []string{"eml", "mbox", "maildir", "mh", "mix"}
	}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "deep", "backup")
			var stores []*fakeStore
			n := 0
			for i, acct := range []string{"plain", "../../evil", "/abs", "CON", ".hidden", "a/b", "Plain", "", "x\x00y", strings.Repeat("A", 400)} {
				s := newFake(acct)
				for j, name := range hostileNames {
					// Each account gets a part of the names, with one
					// of the delimiters. Only eml gets all names in one
					// account: the other formats sync each message.
					if (j+i)%len(hostileNames) >= 14 && i > 0 || i == 0 && format != FormatEML && j%4 != 0 {
						continue
					}
					n++
					s.add(name, msgText(n, "in "+fmt.Sprintf("%q", name)))
					s.folder(name).delim = []string{"/", ".", ""}[(i+j)%3]
				}
				stores = append(stores, s)
			}
			o := Options{Dir: dir, Format: format}
			for _, s := range stores {
				o.Sources = append(o.Sources, s.source())
			}
			res := mustRun(t, o)
			if res.New != n || res.Accounts != len(stores) {
				t.Fatalf("%d new of %d: %s", res.New, n, resText(res))
			}
			if out := outside(t, parent, filepath.Join(parent, "deep")); len(out) > 0 {
				t.Fatalf("files outside the backup: %q", out)
			}
			if out := outside(t, filepath.Join(parent, "deep"), dir); len(out) > 0 {
				t.Fatalf("files outside the backup: %q", out)
			}
			// Every path is safe on every file system.
			for name := range tree(t, dir) {
				for _, c := range strings.Split(name, "/") {
					if c == stateDir || strings.HasPrefix(c, ".mix") || c == ".mxindex" || c == ".mh_sequences" {
						continue
					}
					if !validComponent(c) && !validComponent(strings.ReplaceAll(c, ":", "x")) {
						t.Fatalf("unsafe file name %q in %q", c, name)
					}
				}
				if len(name) > maxRelPath+maxComponent+120 {
					t.Errorf("path of %d bytes: %q", len(name), name)
				}
			}
			c, err := Verify(context.Background(), Options{Dir: dir})
			if err != nil || !c.OK() || c.Copies != n || c.Extra != 0 {
				t.Fatalf("verify: %+v %v", c, err)
			}
			if res := mustRun(t, o); res.New != 0 {
				t.Fatalf("second run: %s", resText(res))
			}
			// Without the state, the same places are found again.
			if err := os.RemoveAll(filepath.Join(dir, stateDir)); err != nil {
				t.Fatal(err)
			}
			before := len(mailFiles(t, dir))
			if res := mustRun(t, o); res.New != 0 || len(mailFiles(t, dir)) != before {
				t.Fatalf("run without state: %s, %d files more", resText(res), len(mailFiles(t, dir))-before)
			}
		})
	}
}

// snapshot is every file under dir with its content.
func snapshot(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		data, err := os.ReadFile(p)
		out[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestSymlinks: a link inside the backup folder that leads out of it is
// never written through. The place it leads to is a mailbox of the same
// format (the user's own mail): a backup that follows the link would add
// mail to it.
func TestSymlinks(t *testing.T) {
	for _, format := range []string{"eml", "mbox", "maildir", "mix", "mh", "mbx"} {
		for _, where := range []string{"account", "folder", "state", "account state", "mailbox"} {
			t.Run(format+"/"+where, func(t *testing.T) {
				parent := t.TempDir()
				dir := filepath.Join(parent, "bk")
				victim := filepath.Join(parent, "victim")
				if lf := local.Lookup(format); lf != nil && where == "mailbox" {
					// A mailbox with a message, as the format makes it.
					if err := lf.Create(victim); err != nil {
						t.Fatal(err)
					}
					mb, err := lf.Open(victim, local.Options{TempDir: t.TempDir()})
					if err != nil {
						t.Fatal(err)
					}
					if err := mb.Append([]byte(msgText(99, "mine")), nil, time.Now()); err != nil {
						t.Fatal(err)
					}
					mb.Close()
				} else {
					if err := os.MkdirAll(filepath.Join(victim, "INBOX"), 0o700); err != nil {
						t.Fatal(err)
					}
					os.WriteFile(filepath.Join(victim, "keep"), []byte("mine"), 0o600)
				}
				was := snapshot(t, victim)
				s := newFake("a")
				s.add("INBOX", msgText(1, "x"))
				s.add("Lists/go", msgText(2, "y"))
				o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
				suffix := ""
				if format != FormatEML {
					suffix = "." + format
				}
				link := map[string]string{
					"account":       "a",
					"folder":        "a/Lists",
					"state":         stateDir,
					"account state": stateDir + "/a",
					"mailbox":       "a/INBOX" + suffix,
				}[where]
				if where == "account state" || where == "folder" || where == "mailbox" {
					// The link takes the place of a part of a backup
					// that exists.
					mustRun(t, o)
					s.add("INBOX", msgText(3, "new"))
					s.add("Lists/go", msgText(4, "new"))
					if err := os.RemoveAll(filepath.Join(dir, link)); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, link)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(victim, filepath.Join(dir, link)); err != nil {
					t.Skip(err)
				}
				for _, full := range []bool{false, true} {
					o.Full = full
					res, err := Run(context.Background(), o)
					if err == nil && len(res.Problems) == 0 {
						t.Errorf("the link was not told (full=%v): %s", full, resText(res))
					}
					if now := snapshot(t, victim); !reflect.DeepEqual(was, now) {
						t.Fatalf("the backup wrote through the link (full=%v):\n was %q\n now %q", full, keys(was), keys(now))
					}
				}
				// Reading does not write through the link either.
				Verify(context.Background(), Options{Dir: dir})
				if now := snapshot(t, victim); !reflect.DeepEqual(was, now) {
					t.Fatalf("verify wrote through the link: %q", keys(now))
				}
			})
		}
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s (%d)", k, len(v)))
	}
	sort.Strings(out)
	return out
}

// TestBackupDirIsLink: the backup folder itself may be a link (a disk
// that is mounted somewhere else).
func TestBackupDirIsLink(t *testing.T) {
	parent := t.TempDir()
	real := filepath.Join(parent, "disk")
	os.MkdirAll(real, 0o700)
	link := filepath.Join(parent, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"))
	mustRun(t, Options{Dir: link, Sources: []Source{s.source()}})
	if got := inBackup(t, real)["a"]["INBOX"]; len(got) != 1 {
		t.Fatalf("backup through a link: %v", got)
	}
}

// TestBackupDirProblems: a backup folder that cannot be used.
func TestBackupDirProblems(t *testing.T) {
	parent := t.TempDir()
	file := filepath.Join(parent, "file")
	os.WriteFile(file, []byte("x"), 0o600)
	s := newFake("a")
	s.add("INBOX", msgText(1, "x"))
	if _, err := Run(context.Background(), Options{Dir: file, Sources: []Source{s.source()}}); err == nil {
		t.Error("a file as the backup folder: no error")
	}
	if _, err := Run(context.Background(), Options{Dir: filepath.Join(file, "sub"), Sources: []Source{s.source()}}); err == nil {
		t.Error("a folder inside a file: no error")
	}
	if os.Getuid() != 0 {
		ro := filepath.Join(parent, "ro")
		os.MkdirAll(ro, 0o500)
		defer os.Chmod(ro, 0o700)
		if _, err := Run(context.Background(), Options{Dir: ro, Sources: []Source{s.source()}}); err == nil {
			t.Error("a folder that cannot be written: no error")
		}
	}
	if readAll(t, file) != "x" {
		t.Error("the file was changed")
	}
	// Verify of a folder with no backup.
	if _, err := Verify(context.Background(), Options{Dir: parent}); err == nil || !strings.Contains(err.Error(), "no backup here") {
		t.Errorf("verify without a backup: %v", err)
	}
	if _, err := Verify(context.Background(), Options{Dir: filepath.Join(parent, "none")}); err == nil {
		t.Error("verify of a folder that is not there: no error")
	}
	if _, err := os.Stat(filepath.Join(parent, "none")); err == nil {
		t.Error("verify made the folder")
	}
	if _, err := os.Stat(filepath.Join(parent, stateDir)); err == nil {
		t.Error("verify made a state folder")
	}
}

// oddStore is a server that does not keep to the rules.
type oddStore struct {
	*fakeStore
	folders func() ([]mail.Folder, error)
	open    func(name string) (*mail.FolderState, error)
	fetch   func(name string, uid mail.UID) (*mail.Message, error)
}

func (o *oddStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	if o.folders != nil {
		return o.folders()
	}
	return o.fakeStore.Folders(ctx)
}

func (o *oddStore) Open(ctx context.Context, name string) (*mail.FolderState, error) {
	if o.open != nil {
		return o.open(name)
	}
	return o.fakeStore.Open(ctx, name)
}

func (o *oddStore) Fetch(ctx context.Context, name string, uid mail.UID) (*mail.Message, error) {
	if o.fetch != nil {
		return o.fetch(name, uid)
	}
	return o.fakeStore.Fetch(ctx, name, uid)
}

func (o *oddStore) source() Source {
	return Source{Name: o.name, Open: func() (Reader, error) { return o, nil }}
}

// TestOddServers: answers no server should give.
func TestOddServers(t *testing.T) {
	msg := func(raw string) *mail.Message { return &mail.Message{Raw: []byte(raw)} }
	cases := map[string]func(o *oddStore) (wantNew int, wantErrors int){
		"folder listed twice": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.folders = func() ([]mail.Folder, error) {
				return []mail.Folder{{Name: "INBOX", Delim: "/"}, {Name: "INBOX", Delim: "/"}, {Name: "INBOX", Delim: "."}}, nil
			}
			return 1, 0
		},
		"no folders": func(o *oddStore) (int, int) {
			o.folders = func() ([]mail.Folder, error) { return nil, nil }
			return 0, 0
		},
		"folder that is not there": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.folders = func() ([]mail.Folder, error) {
				return []mail.Folder{{Name: "INBOX"}, {Name: "Ghost"}}, nil
			}
			return 1, 1
		},
		"nil folder state": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.open = func(string) (*mail.FolderState, error) { return nil, nil }
			return 0, 1
		},
		"UID twice": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.open = func(string) (*mail.FolderState, error) {
				return &mail.FolderState{UIDValidity: 1, UIDs: []mail.UID{1, 1, 1}}, nil
			}
			return 1, 0
		},
		"UID 0 and the largest UID": func(o *oddStore) (int, int) {
			o.open = func(string) (*mail.FolderState, error) {
				return &mail.FolderState{UIDValidity: 1, UIDs: []mail.UID{0, 4294967295}}, nil
			}
			o.folder("INBOX")
			o.fetch = func(_ string, uid mail.UID) (*mail.Message, error) {
				return msg(fmt.Sprintf("Subject: uid %d\n\nx\n", uid)), nil
			}
			return 2, 0
		},
		"nil message": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.fetch = func(string, mail.UID) (*mail.Message, error) { return nil, nil }
			return 0, 0
		},
		"message that is not found": func(o *oddStore) (int, int) {
			o.add("INBOX", msgText(1, "x"))
			o.add("INBOX", msgText(2, "y"))
			o.fetch = func(name string, uid mail.UID) (*mail.Message, error) {
				if uid == 1 {
					return nil, fmt.Errorf("gone: %w", mail.ErrNotFound)
				}
				return o.fakeStore.Fetch(context.Background(), name, uid)
			}
			return 1, 0
		},
		"no envelope, no flags": func(o *oddStore) (int, int) {
			o.folder("INBOX")
			o.open = func(string) (*mail.FolderState, error) {
				return &mail.FolderState{UIDValidity: 1, UIDs: []mail.UID{1}}, nil
			}
			o.fetch = func(string, mail.UID) (*mail.Message, error) { return msg("Subject: bare\n\nx\n"), nil }
			return 1, 0
		},
		"another message each time": func(o *oddStore) (int, int) {
			o.folder("INBOX")
			o.open = func(string) (*mail.FolderState, error) {
				return &mail.FolderState{UIDValidity: 1, UIDs: []mail.UID{1, 2}}, nil
			}
			n := 0
			o.fetch = func(string, mail.UID) (*mail.Message, error) {
				n++
				return msg(fmt.Sprintf("Subject: %d\n\nx\n", n)), nil
			}
			return 2, 0
		},
		"a date far away": func(o *oddStore) (int, int) {
			o.folder("INBOX")
			o.open = func(string) (*mail.FolderState, error) {
				return &mail.FolderState{UIDValidity: 1, UIDs: []mail.UID{1, 2, 3}}, nil
			}
			o.fetch = func(_ string, uid mail.UID) (*mail.Message, error) {
				m := msg(fmt.Sprintf("Subject: %d\nDate: Thu, 01 Jan 99999 00:00:00 +0000\n\nx\n", uid))
				m.Envelope = &mail.Envelope{Date: time.Unix(1<<62, 0)}
				if uid == 2 {
					m.Envelope.Date = time.Unix(-1<<62, 0)
				}
				return m, nil
			}
			return 3, 0
		},
		"a header of 1 MB": func(o *oddStore) (int, int) {
			o.add("INBOX", "Subject: "+strings.Repeat("s", 1<<20)+"\nX: "+strings.Repeat("h: v\n", 1000)+"\n\nbody\n")
			o.add("INBOX", strings.Repeat("Received: x\n", 100000)+"\nbody\n")
			return 2, 0
		},
		"folder names that are one name as text": func(o *oddStore) (int, int) {
			// Bytes that are no UTF-8: both names are written the same in
			// the state. Each has its own state file and its own mailbox.
			o.add("a\xff", msgText(1, "x"))
			o.add("a\xfe", msgText(2, "y"))
			return 2, 0
		},
	}
	for name, setup := range cases {
		allFormats(t, func(t *testing.T, format string) {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				o := &oddStore{fakeStore: newFake("odd")}
				wantNew, wantErrors := setup(o)
				opts := Options{Dir: dir, Format: format, Sources: []Source{o.source()}}
				res, err := Run(context.Background(), opts)
				if err != nil || res.New != wantNew || res.Errors != wantErrors {
					t.Fatalf("%v %s; want %d new, %d errors", err, resText(res), wantNew, wantErrors)
				}
				c, err := Verify(context.Background(), Options{Dir: dir})
				if err != nil || !c.OK() {
					t.Fatalf("verify: %+v %v", c, err)
				}
				// A second run does not fail in another way.
				if _, err := Run(context.Background(), opts); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

// TestSlowServer: a server that does not answer is given up after the
// time limit, and the run ends.
func TestSlowServer(t *testing.T) {
	dir := t.TempDir()
	s := newFake("slow")
	for i := 1; i <= 8; i++ {
		s.add("INBOX", msgText(i, "x"))
	}
	o := &oddStore{fakeStore: s}
	var mu sync.Mutex
	calls := 0
	o.fetch = func(name string, uid mail.UID) (*mail.Message, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		// The real stores end when the context does. This one tells the
		// time limit the same way.
		time.Sleep(30 * time.Millisecond)
		return nil, context.DeadlineExceeded
	}
	start := time.Now()
	res, err := Run(context.Background(), Options{Dir: dir, Sources: []Source{o.source()}, opTimeout: 20 * time.Millisecond})
	if err != nil || res.Errors != errorsInRow+1 || calls != errorsInRow {
		t.Fatalf("%v %s, %d calls", err, resText(res), calls)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the run took %v", time.Since(start))
	}
}

// TestGreenMailUIDValidity: a server that gives a folder made again the
// UIDVALIDITY it had (GreenMail does; RFC 3501 forbids it). A plain run
// takes the new messages for the old ones with these UIDs. A full run
// finds them. NeoPine cannot see this fault without reading all mail.
func TestGreenMailUIDValidity(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	s.add("INBOX", msgText(1, "old"))
	o := Options{Dir: dir, Sources: []Source{s.source()}}
	mustRun(t, o)
	uv := s.folder("INBOX").uv
	s.deleteFolder("INBOX")
	s.add("INBOX", msgText(2, "new, with the UID of the old one"))
	s.folder("INBOX").uv = uv
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("plain run: %s (if this is 1 now, NeoPine got better: change the note in CLAUDE.md)", resText(res))
	}
	o.Full = true
	if res := mustRun(t, o); res.New != 1 {
		t.Fatalf("full run: %s", resText(res))
	}
	checkHolds(t, dir, FormatEML, s)
	if got := inBackup(t, dir)["a"]["INBOX"]; len(got) != 2 {
		t.Fatalf("copies: %v", got)
	}
}

// TestReadOnly: the backup has only the reading half of a store. This
// test is the note of that rule; the compiler keeps it.
func TestReadOnly(t *testing.T) {
	var r Reader = newFake("x")
	if _, ok := r.(mail.Store); ok {
		t.Fatal("the fake store can write: the tests would not see a backup that changes mail")
	}
	type writer interface {
		SetFlags(ctx context.Context, folder string, uids []mail.UID, flags []mail.Flag, add bool) error
	}
	if _, ok := r.(writer); ok {
		t.Fatal("Reader can change flags")
	}
	// A store that fails loudly on any write, given as a Reader, is
	// backed up without a write: see TestRealStores (stores_test.go).
	_ = errors.New
}
