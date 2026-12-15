package local_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

var numRE = regexp.MustCompile(`X-Num: (\d+)`)

// TestConcurrentStores is two NeoPine processes on the same mailboxes,
// and a mail server that delivers to the spool meanwhile (dot-lock and
// kernel lock, then append), as long as the test runs: each store marks,
// moves to its own folder and appends to a shared folder, and closes and
// opens again. Background syncs run often. At the end every message must
// be there, whole, and in no folder twice. (A message both stores moved
// at once may be in both their folders, as with IMAP.)
func TestConcurrentStores(t *testing.T) {
	// Short: mbox (the spool) and MH. NEOPINE_FUZZ_LONG=N: N seconds for
	// each format.
	d := 300 * time.Millisecond
	formats := []string{"mbox", "mh"}
	if n, _ := strconv.Atoi(os.Getenv("NEOPINE_FUZZ_LONG")); n > 0 {
		d = time.Duration(n) * time.Second
		formats = []string{"mbox", "mmdf", "mbx", "tenex", "mtx", "mix", "mx", "mh", "maildir"}
	}
	if f := os.Getenv("NEOPINE_FUZZ_FORMAT"); f != "" {
		formats = []string{f}
	}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) { concurrent(t, format, d) })
	}
}

func concurrent(t *testing.T, format string, d time.Duration) {
	old := local.SyncDelay
	local.SyncDelay = 5 * time.Millisecond
	defer func() { local.SyncDelay = old }()
	dir := t.TempDir()
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("MH", filepath.Join(dir, "home", ".mh_profile"))
	spool := filepath.Join(dir, "spool", "you")
	os.MkdirAll(filepath.Dir(spool), 0o700)
	acct := &config.Account{Name: "l", Type: "local", InboxPath: spool, Path: filepath.Join(dir, "mail"), FolderFormat: format}
	ctx := context.Background()
	open := func() mail.Store {
		st, err := backend.NewStore(acct, backend.Env{})
		if err != nil {
			t.Error(err)
			return nil
		}
		if err := st.Connect(ctx); err != nil {
			t.Error(err)
		}
		return st
	}
	setup := open()
	for _, f := range []string{"shared", "saved-0", "saved-1"} {
		if err := setup.CreateFolder(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	setup.Close()

	var mu sync.Mutex
	made := 0 // numbers given out
	next := func() int {
		mu.Lock()
		defer mu.Unlock()
		made++
		return made
	}
	text := func(n int) []byte {
		return []byte(fmt.Sprintf("From: n%d@example.com\nSubject: number %d\nX-Num: %d\n\nFrom the body of %d\n%s\n", n, n, n, n, bodyOf(n)))
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	// The mail server.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			n := next()
			f, err := os.OpenFile(spool, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
			if err != nil {
				t.Error(err)
				return
			}
			l, err := local.LockFile(f, spool)
			if err != nil {
				f.Close()
				t.Error("deliver:", err)
				return
			}
			msg := fmt.Sprintf("From n%d@example.com Mon Dec 14 10:00:00 2026\n", n) + quoteFrom(text(n)) + "\n"
			if _, err := f.WriteString(msg); err != nil {
				t.Error(err)
			}
			l.Unlock()
			f.Close()
			time.Sleep(time.Duration(rand.Intn(3000)) * time.Microsecond)
		}
	}()
	// Two NeoPine processes.
	for id := 0; id < 2; id++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(time.Now().UnixNano() + int64(id)))
			st := open()
			defer func() { st.Close() }()
			mine := fmt.Sprintf("saved-%d", id)
			for {
				select {
				case <-stop:
					return
				default:
				}
				src := "INBOX"
				if rnd.Intn(2) == 0 {
					src = "shared"
				}
				switch rnd.Intn(6) {
				case 0:
					if err := st.Append(ctx, "shared", text(next()), nil, time.Time{}); err != nil {
						t.Errorf("%d append: %v", id, err)
						return
					}
				case 1, 2:
					fs, err := st.Open(ctx, src)
					if err != nil {
						t.Errorf("%d open %s: %v", id, src, err)
						return
					}
					if len(fs.UIDs) == 0 {
						continue
					}
					uid := fs.UIDs[rnd.Intn(len(fs.UIDs))]
					if err := st.Move(ctx, src, []mail.UID{uid}, mine); err != nil && !isGone(err) {
						t.Errorf("%d move %s: %v", id, src, err)
						return
					}
				case 3:
					fs, err := st.Open(ctx, src)
					if err != nil {
						t.Errorf("%d open %s: %v", id, src, err)
						return
					}
					if len(fs.UIDs) == 0 {
						continue
					}
					uids := fs.UIDs[:rnd.Intn(len(fs.UIDs))+1]
					if err := st.SetFlags(ctx, src, uids, []mail.Flag{mail.FlagSeen}, rnd.Intn(2) == 0); err != nil && !isGone(err) {
						t.Errorf("%d flags %s: %v", id, src, err)
						return
					}
				case 4:
					if _, err := st.Search(ctx, src, mail.Query{Text: "number"}); err != nil && !isGone(err) {
						t.Errorf("%d search %s: %v", id, src, err)
						return
					}
				case 5:
					if rnd.Intn(4) == 0 {
						if err := st.Close(); err != nil {
							t.Errorf("%d close: %v", id, err)
							return
						}
						st = open()
					}
				}
			}
		}(id)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(d)
		close(stop)
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d + 60*time.Second):
		buf := make([]byte, 1<<20)
		t.Fatalf("deadlock:\n%s", buf[:runtime.Stack(buf, true)])
	}
	if t.Failed() {
		return
	}
	// Count every number in every folder.
	st := open()
	defer st.Close()
	where := map[int][]string{}
	for _, f := range []string{"INBOX", "shared", "saved-0", "saved-1"} {
		fs, err := st.Open(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, uid := range fs.UIDs {
			m, err := st.Fetch(ctx, f, uid)
			if err != nil {
				t.Fatal(err)
			}
			sub := numRE.FindSubmatch(m.Raw)
			if sub == nil {
				t.Fatalf("%s: a message without its number:\n%q", f, m.Raw)
			}
			n, _ := strconv.Atoi(string(sub[1]))
			if !regexp.MustCompile(regexp.QuoteMeta(bodyOf(n)) + `\r?\n$`).Match(m.Raw) {
				t.Fatalf("%s: message %d is not whole:\n%q", f, n, m.Raw)
			}
			for _, w := range where[n] {
				if w == f {
					t.Errorf("message %d twice in %s (uid %d)", n, f, uid)
				}
			}
			where[n] = append(where[n], f)
		}
	}
	for n := 1; n <= made; n++ {
		if len(where[n]) == 0 {
			t.Errorf("message %d lost", n)
		}
	}
	t.Logf("%s: %d messages", format, made)
}

func bodyOf(n int) string { return fmt.Sprintf("end of %d", n) }

// quoteFrom quotes body From lines, as a mail server does.
func quoteFrom(raw []byte) string {
	return regexp.MustCompile(`(?m)^From `).ReplaceAllString(string(raw), ">From ")
}

// isGone: the message went away meanwhile (the other process moved it).
func isGone(err error) bool {
	return errors.Is(err, mail.ErrNotFound)
}
