package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// sizeStore is a store for the tests of the folder sizes: the demo
// store, with a switch for "the sizes are at hand" and a record of what
// each store of the account was asked. Store 1 is the one the App shows
// mail with; the others are those the Z key makes for itself.
type sizeStore struct {
	mail.Store
	rec *sizeRec
	n   int
}

type sizeRec struct {
	mu        sync.Mutex
	stores    int
	connects  map[int]int
	closes    map[int]int
	asked     map[int][]string
	quick     bool
	noConnect bool   // a store the Z key makes cannot connect
	bad       string // a folder that gives no size
	noCounts  bool   // the list of folders has no counts (a server with no LIST-STATUS)
	status    map[int][]string
	gate      chan struct{} // when set: a count waits for it, or for its end
	waiting   chan struct{} // gets a value when a count waits
}

var sizeRecs sync.Map // account name -> *sizeRec

func sizeRecOf(name string) *sizeRec {
	r, _ := sizeRecs.LoadOrStore(name, &sizeRec{connects: map[int]int{}, closes: map[int]int{},
		asked: map[int][]string{}, status: map[int][]string{}, waiting: make(chan struct{}, 100)})
	return r.(*sizeRec)
}

func init() {
	backend.RegisterStore("sizetest", func(acct *config.Account, env backend.Env) (mail.Store, error) {
		demo := *acct
		demo.Type = "demo"
		st, err := backend.NewStore(&demo, env)
		if err != nil {
			return nil, err
		}
		r := sizeRecOf(acct.Name)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stores++
		return &sizeStore{Store: st, rec: r, n: r.stores}, nil
	})
}

func (s *sizeStore) QuickSize() bool {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	return s.rec.quick
}

func (s *sizeStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	list, err := s.Store.Folders(ctx)
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	for i := range list {
		if s.rec.noCounts {
			list[i].Messages, list[i].Unseen = -1, -1
		}
	}
	return list, err
}

func (s *sizeStore) Status(ctx context.Context, name string) (mail.Folder, error) {
	s.rec.mu.Lock()
	s.rec.status[s.n] = append(s.rec.status[s.n], name)
	s.rec.mu.Unlock()
	return s.Store.Status(ctx, name)
}

func (s *sizeStore) Connect(ctx context.Context) error {
	r := s.rec
	r.mu.Lock()
	r.connects[s.n]++
	fail := r.noConnect && s.n > 1
	r.mu.Unlock()
	if fail {
		return errors.New("the server is away")
	}
	return s.Store.Connect(ctx)
}

func (s *sizeStore) Close() error {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	s.rec.closes[s.n]++
	return nil // the demo store is shared: it stays
}

func (s *sizeStore) FolderSize(ctx context.Context, name string) (int64, error) {
	r := s.rec
	r.mu.Lock()
	r.asked[s.n] = append(r.asked[s.n], name)
	gate, bad := r.gate, r.bad
	r.mu.Unlock()
	if bad == name {
		return 0, errors.New("no size for this one")
	}
	if gate != nil {
		r.waiting <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return s.Store.(mail.FolderSizer).FolderSize(ctx, name)
}

func (r *sizeRec) get(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// askedOf gives what store n was asked.
func (r *sizeRec) askedOf(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked[n])
}

// sizeApp starts the App with an account whose sizes are at hand, or
// not, and shows the folder list.
func sizeApp(t *testing.T, quick bool, general string) (*testApp, *sizeRec) {
	t.Helper()
	return sizeAppAt(t, quick, general, 30, nil)
}

// sizeAppAt is sizeApp on a screen of some lines; set changes the test
// store before the App starts.
func sizeAppAt(t *testing.T, quick bool, general string, lines int, set func(r *sizeRec)) (*testApp, *sizeRec) {
	t.Helper()
	sizeRecs.Delete(t.Name()) // of an earlier run of the test (-count)
	rec := sizeRecOf(t.Name())
	rec.get(func() {
		if rec.quick = quick; set != nil {
			set(rec)
		}
	})
	ta := newTestAppWith(t, general, "type = \"sizetest\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: lines})
	rec.get(func() { rec.status = map[int][]string{} }) // the tests look at what the folder list asks
	ta.key("l")
	if _, ok := ta.a.top().(*FolderList); !ok {
		t.Fatalf("the top screen is %T, not the folder list", ta.a.top())
	}
	return ta, rec
}

// folderNames gives the folders of the test account in the order of the list.
func (ta *testApp) folderNames() []string {
	var out []string
	for _, f := range sortFolders(ta.ac.Folders) {
		if !f.NoSelect {
			out = append(out, f.Name)
		}
	}
	return out
}

// sizeColumn gives the size the folder list shows for each folder ("" =
// none), by the last part of the folder name.
func (ta *testApp) sizeColumn() map[string]string {
	out := map[string]string{}
	for _, line := range ta.screen() {
		f := strings.Fields(line)
		if len(f) < 2 || strings.Contains(line, "Folder-collection") {
			continue
		}
		name := f[1] // after the icon
		out[name] = ""
		if n := len(f); n >= 3 && slices.Contains([]string{"KB", "MB", "GB", "TB"}, f[n-1]) {
			out[name] = f[n-2] + " " + f[n-1]
		} else if f[n-1] == "..." {
			out[name] = "..."
		}
	}
	return out
}

// trueSize asks the demo store under the test account for the size of
// a folder: a question the record of the test store does not see.
func (ta *testApp) trueSize(name string) int64 {
	ta.t.Helper()
	demo := *ta.ac.Cfg
	demo.Type = "demo"
	st, err := backend.NewStore(&demo, backend.Env{})
	if err != nil {
		ta.t.Fatal(err)
	}
	n, err := st.(mail.FolderSizer).FolderSize(context.Background(), name)
	if err != nil {
		ta.t.Fatal(err)
	}
	return n
}

// wantSizes checks that the list shows the true size of every folder.
func (ta *testApp) wantSizes() {
	ta.t.Helper()
	col := ta.sizeColumn()
	for _, name := range ta.folderNames() {
		n := ta.trueSize(name)
		leaf := name[strings.LastIndex(name, "/")+1:]
		if got := col[leaf]; got != sizeText(n) {
			ta.t.Errorf("%s: the list shows %q, the folder has %q\n%s", name, got, sizeText(n), strings.Join(ta.screen(), "\n"))
		}
	}
}

func TestSizeText(t *testing.T) {
	for n, want := range map[int64]string{
		-1: "0 KB", 0: "0 KB", 1: "1 KB", 1023: "1 KB", 1024: "1 KB", 1536: "2 KB", 12 << 10: "12 KB",
		999 << 10: "999 KB", 1023 << 10: "1.0 MB", 1 << 20: "1.0 MB", 4404019: "4.2 MB",
		9 << 20: "9.0 MB", 10380902: "9.9 MB", 10485760 - 1: "10 MB", 42 << 20: "42 MB", 999 << 20: "999 MB",
		1023 << 20: "1.0 GB", 1395864371: "1.3 GB", 13 << 30: "13 GB", 999 << 30: "999 GB",
		1 << 40: "1.0 TB", 500 << 40: "500 TB",
	} {
		got := sizeText(n)
		if got != want {
			t.Errorf("sizeText(%d) = %q, want %q", n, got, want)
		}
		if len(got) > sizeCols {
			t.Errorf("sizeText(%d) = %q: wider than the column (%d)", n, got, sizeCols)
		}
	}
}

// TestFolderSizesShown: an account that has the sizes at hand shows them
// in the folder list with no key. The store is asked once for a folder,
// not at every event; ^R and time ask again.
func TestFolderSizesShown(t *testing.T) {
	ta, rec := sizeApp(t, true, "")
	ta.wantSizes()
	names := ta.folderNames()
	if got := rec.askedOf(1); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(names))) {
		t.Fatalf("asked %q, want each folder once: %q", got, names)
	}
	rec.get(func() {
		if rec.stores != 1 {
			t.Errorf("%d stores were made: the sizes at hand need no store of their own", rec.stores)
		}
	})
	for range 5 {
		ta.msg(nil)
		ta.a.View()
	}
	ta.key("down")
	if got := rec.askedOf(1); len(got) != len(names) {
		t.Fatalf("asked again with no reason: %q", got)
	}
	// The header of the account has no size, the counts are still there.
	text := strings.Join(ta.screen(), "\n")
	if !strings.Contains(text, " new / ") {
		t.Errorf("the counts are gone:\n%s", text)
	}
	for _, line := range ta.screen() {
		if strings.Contains(line, "Folder-collection") && strings.Contains(line, "KB") {
			t.Errorf("the header has a size: %q", line)
		}
		if w := len([]rune(line)); w > ta.a.w {
			t.Errorf("a line of %d columns on a screen of %d: %q", w, ta.a.w, line)
		}
	}
	// ^R asks again.
	ta.key("ctrl+r")
	if got := rec.askedOf(1); len(got) != 2*len(names) {
		t.Fatalf("after ^R: asked %d times, want %d", len(got), 2*len(names))
	}
	// An old size is asked for again, a new one is not.
	fs := ta.ac.sizes["INBOX"]
	fs.at = time.Now().Add(-2 * sizeFresh)
	ta.ac.sizes["INBOX"] = fs
	ta.msg(nil)
	if got := rec.askedOf(1); len(got) != 2*len(names)+1 || got[len(got)-1] != "INBOX" {
		t.Fatalf("an old size: asked %q", got[2*len(names):])
	}
	ta.wantSizes()

	// A size changes: new mail.
	before := ta.ac.sizes["INBOX"].bytes
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte("Subject: big\r\n\r\n"+strings.Repeat("x", 3<<20)), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.key("ctrl+r")
	if after := ta.ac.sizes["INBOX"].bytes; after < before+3<<20 {
		t.Fatalf("INBOX had %d bytes, has %d after 3 MB of new mail", before, after)
	}
	ta.wantSizes()
	if got := ta.sizeColumn()["INBOX"]; !strings.HasSuffix(got, " MB") {
		t.Errorf("INBOX with 3 MB shows %q", got)
	}

	// A folder that is gone loses its size: a new one with its name
	// must not show it.
	var left []mail.Folder
	for _, f := range ta.ac.Folders {
		if f.Name != "Archive" {
			left = append(left, f)
		}
	}
	ta.msg(foldersMsg{acct: ta.ac, folders: left})
	if _, ok := ta.ac.sizes["Archive"]; ok {
		t.Error("the size of a folder that is gone stays")
	}

	// A narrow screen has no room for the sizes.
	ta.msg(tea.WindowSizeMsg{Width: 45, Height: 30})
	ta.a.View()
	for name, size := range ta.sizeColumn() {
		if size != "" {
			t.Errorf("45 columns: %s shows %q", name, size)
		}
	}
}

// TestFolderSizesDemo: the demo account shows its sizes, and the folder
// pane of the index and its keys stay as they were.
func TestFolderSizesDemo(t *testing.T) {
	ta := newTestAppWith(t, "folder_pane = true\n", demoAccount, 5*time.Second)
	ta.a.View()
	pane := strings.Join(ta.screen(), "\n")
	if strings.Contains(pane, " KB") {
		t.Errorf("the folder pane shows sizes:\n%s", pane)
	}
	if ta.ac.sizes != nil || ta.ac.sizeAsked != nil {
		t.Errorf("the folder pane asked for sizes: %v %v", ta.ac.sizes, ta.ac.sizeAsked)
	}
	ta.key("l")
	ta.wantSizes()
	if got := ta.sizeColumn()["INBOX"]; !strings.HasSuffix(got, " KB") {
		t.Errorf("INBOX: %q", got)
	}
	// Z asks for all again, with no store of its own.
	ta.key("z")
	if ta.a.sizing != nil || ta.a.statusErr || !strings.HasPrefix(ta.a.status, "Folder sizes: ") || !strings.HasSuffix(ta.a.status, " in 9 folders") {
		t.Fatalf("Z: %q (error %v, running %v)", ta.a.status, ta.a.statusErr, ta.a.sizing != nil)
	}
	ta.wantSizes()
}

// TestFolderSizesKey: an account that must count (an IMAP server with no
// STATUS=SIZE) shows no size before Z. Z counts every folder on a store
// of its own, one connection for all, and closes it. The store that
// shows the mail is not asked.
func TestFolderSizesKey(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	for name, size := range ta.sizeColumn() {
		if size != "" {
			t.Fatalf("%s shows %q before Z", name, size)
		}
	}
	rec.get(func() {
		if len(rec.asked) != 0 || rec.stores != 1 {
			t.Fatalf("before Z: asked %v, %d stores", rec.asked, rec.stores)
		}
	})
	wide := ta.screen()
	ta.key("z")
	if ta.a.sizing != nil {
		t.Fatal("the count still runs")
	}
	names := ta.folderNames()
	if ta.a.statusErr || !strings.HasPrefix(ta.a.status, "Folder sizes: ") || !strings.HasSuffix(ta.a.status, " in 9 folders") {
		t.Fatalf("status %q", ta.a.status)
	}
	rec.get(func() {
		if rec.stores != 2 || rec.connects[2] != 1 || rec.closes[2] != 1 {
			t.Errorf("%d stores, the second: %d connects, %d closes; want 2, 1, 1", rec.stores, rec.connects[2], rec.closes[2])
		}
		if len(rec.asked[1]) != 0 {
			t.Errorf("the store that shows the mail was asked: %q", rec.asked[1])
		}
		if !slices.Equal(rec.asked[2], names) {
			t.Errorf("asked %q, want %q", rec.asked[2], names)
		}
	})
	// The sizes of the list are the true ones (asked of the demo store).
	col := ta.sizeColumn()
	var sum int64
	for _, name := range names {
		n := ta.trueSize(name)
		sum += n
		if got := col[name[strings.LastIndex(name, "/")+1:]]; got != sizeText(n) {
			t.Errorf("%s: %q, want %q", name, got, sizeText(n))
		}
	}
	if want := "Folder sizes: " + sizeText(sum) + " in 9 folders"; ta.a.status != want {
		t.Errorf("status %q, want %q", ta.a.status, want)
	}
	// The names and the counts did not move away.
	for i, line := range ta.screen() {
		if i >= len(wide) || strings.Contains(line, "Folder-collection") {
			continue
		}
		was := strings.Fields(wide[i])
		if len(was) < 2 {
			continue
		}
		start := wide[i][:strings.Index(wide[i], was[1])+len(was[1])] // the icon and the name
		if !strings.HasPrefix(line, start) {
			t.Errorf("line %d changed its start: %q, was %q", i, line, wide[i])
		}
	}
	// No event asks again: the sizes of Z stay until the next Z.
	asked := len(rec.askedOf(2))
	for range 3 {
		ta.msg(nil)
	}
	ta.key("ctrl+r")
	rec.get(func() {
		if len(rec.asked[1]) != 0 || len(rec.asked[2]) != asked || rec.stores != 2 {
			t.Errorf("asked with no Z: %v", rec.asked)
		}
	})
	ta.wantSizes()
	// Z again: a new store, closed again.
	ta.key("z")
	rec.get(func() {
		if rec.stores != 3 || rec.connects[3] != 1 || rec.closes[3] != 1 || !slices.Equal(rec.asked[3], names) {
			t.Errorf("the second Z: %d stores, %d connects, %d closes, asked %q", rec.stores, rec.connects[3], rec.closes[3], rec.asked[3])
		}
	})
}

// TestFolderSizesStop: Z while the count runs stops it: the connection
// of the count ends, no late answer changes a thing, and the next Z
// starts from the first folder.
func TestFolderSizesStop(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	gate := make(chan struct{})
	rec.get(func() { rec.gate = gate })
	cmd := ta.a.countSizes()
	r := ta.a.sizing
	if cmd == nil || r == nil || r.total != 9 {
		t.Fatalf("Z did not start: %v", ta.a.status)
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case <-rec.waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the count did not start")
	}
	// While it runs: the folder it is at shows so, the status says how to stop.
	if got := ta.sizeColumn()["INBOX"]; got != "..." {
		t.Errorf("the folder that is counted shows %q, want ...", got)
	}
	if !strings.Contains(ta.a.status, "Z stops") {
		t.Errorf("status while it runs: %q", ta.a.status)
	}
	ta.key("z")
	if ta.a.sizing != nil || !strings.HasPrefix(ta.a.status, "Stopped: 0 of 9 folders") {
		t.Fatalf("after the second Z: %q, running %v", ta.a.status, ta.a.sizing != nil)
	}
	var m tea.Msg
	select {
	case m = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the count did not end when it was stopped")
	}
	if sm := m.(folderSizeMsg); !errors.Is(sm.err, context.Canceled) {
		t.Fatalf("the stopped count gave %+v", sm)
	}
	rec.get(func() {
		if rec.connects[2] != 1 || rec.closes[2] != 1 {
			t.Errorf("the store of the stopped count: %d connects, %d closes", rec.connects[2], rec.closes[2])
		}
	})
	// Late answers of the stopped count.
	status := ta.a.status
	ta.msg(m)
	ta.msg(folderSizeMsg{run: r.seq, acct: ta.ac, name: "INBOX", bytes: 5 << 30})
	if len(ta.ac.sizes) != 0 || ta.a.sizing != nil || ta.a.status != status {
		t.Fatalf("a late answer changed the list: %v, status %q", ta.ac.sizes, ta.a.status)
	}
	for name, size := range ta.sizeColumn() {
		if size != "" {
			t.Errorf("%s shows %q after a stopped count", name, size)
		}
	}
	// The next Z counts all.
	close(gate)
	ta.key("z")
	ta.wantSizes()
	if !strings.HasSuffix(ta.a.status, " in 9 folders") {
		t.Errorf("status %q", ta.a.status)
	}
	rec.get(func() {
		if rec.closes[3] != 1 || len(rec.asked[3]) != 9 {
			t.Errorf("the next Z: %d closes, asked %q", rec.closes[3], rec.asked[3])
		}
	})
}

// TestFolderSizesLeave: the user leaves the folder list while the count
// runs. It goes on, it says nothing on the other screen, and the sizes
// are in the list when the user comes back. Quit stops it.
func TestFolderSizesLeave(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	gate := make(chan struct{})
	rec.get(func() { rec.gate = gate })
	cmd := ta.a.countSizes()
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-rec.waiting
	ta.key("i")
	if _, ok := ta.a.top().(*IndexScreen); !ok {
		t.Fatalf("top screen %T", ta.a.top())
	}
	ta.a.Status("something else")
	close(gate)
	ta.msg(<-done) // the rest of the count runs from here
	if ta.a.sizing != nil {
		t.Fatal("the count did not end")
	}
	if ta.a.status != "something else" {
		t.Errorf("the count wrote on another screen: %q", ta.a.status)
	}
	rec.get(func() {
		if len(rec.asked[2]) != 9 || rec.closes[2] != 1 {
			t.Errorf("asked %q, %d closes", rec.asked[2], rec.closes[2])
		}
	})
	ta.key("l")
	ta.wantSizes()

	// Quit stops a count.
	gate = make(chan struct{})
	rec.get(func() { rec.gate = gate })
	cmd = ta.a.countSizes()
	go func() { done <- cmd() }()
	<-rec.waiting
	ta.key("q")
	if !ta.a.quitting || ta.a.sizing != nil {
		t.Fatalf("quit: quitting %v, count runs %v", ta.a.quitting, ta.a.sizing != nil)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the count did not end at quit")
	}
	rec.get(func() {
		if rec.closes[3] != 1 {
			t.Errorf("the store of the count was not closed at quit: %d", rec.closes[3])
		}
	})
}

// TestFolderSizesNoConnection: the count cannot connect. One try, one
// message, no size, and nothing hangs.
func TestFolderSizesNoConnection(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	rec.get(func() { rec.noConnect = true })
	ta.key("z")
	if ta.a.sizing != nil || !ta.a.statusErr || !strings.Contains(ta.a.status, "No folder sizes") || !strings.Contains(ta.a.status, "the server is away") {
		t.Fatalf("status %q (error %v)", ta.a.status, ta.a.statusErr)
	}
	rec.get(func() {
		if rec.connects[2] != 1 || len(rec.asked) != 0 {
			t.Errorf("%d connects, asked %v; want one try and no question", rec.connects[2], rec.asked)
		}
	})
	for name, size := range ta.sizeColumn() {
		if size != "" {
			t.Errorf("%s shows %q", name, size)
		}
	}
	// An account that is offline is not asked at all.
	rec.get(func() { rec.noConnect = false })
	ta.ac.Offline = true
	ta.key("z")
	if ta.a.sizing != nil || !ta.a.statusErr || !strings.Contains(ta.a.status, "no account is online") {
		t.Fatalf("offline: %q", ta.a.status)
	}
	rec.get(func() {
		if rec.stores != 2 {
			t.Errorf("a store was made for an account that is offline")
		}
	})
}

// TestFolderSizesAccountGone: the account is taken away while its
// folders are counted. The count ends, and no store of the account is
// asked again.
func TestFolderSizesAccountGone(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	gate := make(chan struct{})
	rec.get(func() { rec.gate = gate })
	cmd := ta.a.countSizes()
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-rec.waiting
	ta.ac.Connected = false
	close(gate)
	ta.msg(<-done)
	if ta.a.sizing != nil {
		t.Fatal("the count did not end")
	}
	rec.get(func() {
		if len(rec.asked[1]) != 0 || len(rec.asked[2]) != 1 {
			t.Errorf("asked after the account was gone: %v", rec.asked)
		}
	})
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "8 gave no size") {
		t.Errorf("status %q", ta.a.status)
	}
}

// TestFolderSizesMenu: Z is in the key menu and the help of the folder
// list, and not a key of the screen that only chooses a folder.
func TestFolderSizesMenu(t *testing.T) {
	ta, rec := sizeApp(t, false, "")
	has := func(keys []Key) bool {
		return slices.ContainsFunc(keys, func(k Key) bool { return k.bind() == "z" })
	}
	if !has(ta.a.top().Keys(ta.a)) {
		t.Error("the menu of the folder list has no Z")
	}
	if !strings.Contains(helpFolders, "  Z  ") {
		t.Error("the help of the folder list has no Z")
	}
	ta.key("i")
	ta.key("v")      // Move asks for a folder
	ta.key("ctrl+t") // its list that chooses one
	fl, ok := ta.a.top().(*FolderList)
	if !ok || fl.pick == nil {
		t.Fatalf("no folder picker: %T", ta.a.top())
	}
	if has(fl.Keys(ta.a)) {
		t.Error("the folder picker has Z in its menu")
	}
	ta.key("z")
	rec.get(func() {
		if rec.stores != 1 {
			t.Error("Z in the folder picker started a count")
		}
	})
}

// totalRows gives the rows of sums on the screen, with one space
// between their parts.
func (ta *testApp) totalRows() []string {
	var out []string
	for _, line := range ta.screen() {
		if strings.Contains(line, "Total: ") {
			out = append(out, strings.Join(strings.Fields(line), " "))
		}
	}
	return out
}

// trueTotal asks the store of an account for the counts and the sizes
// of its folders.
func (ta *testApp) trueTotal(ac *Account) (folders, messages, unseen int, bytes int64) {
	ta.t.Helper()
	demo := *ac.Cfg
	demo.Type = "demo"
	st, err := backend.NewStore(&demo, backend.Env{})
	if err != nil {
		ta.t.Fatal(err)
	}
	for _, f := range ac.Folders {
		if f.NoSelect {
			continue
		}
		got, err := st.Status(context.Background(), f.Name)
		if err != nil {
			ta.t.Fatal(err)
		}
		n, err := st.(mail.FolderSizer).FolderSize(context.Background(), f.Name)
		if err != nil {
			ta.t.Fatal(err)
		}
		folders++
		messages += got.Messages
		unseen += got.Unseen
		bytes += n
	}
	return
}

// TestFolderTotals: the folder list ends with a row of sums: the
// folders, the messages, the size. No key and no click selects it.
func TestFolderTotals(t *testing.T) {
	ta, _ := sizeApp(t, true, "")
	n, messages, unseen, bytes := ta.trueTotal(ta.ac)
	if n != 9 || messages != 42 || bytes < 100<<10 {
		t.Fatalf("the demo account: %d folders, %d messages, %d bytes", n, messages, bytes)
	}
	want := fmt.Sprintf("Total: 9 folders %s %s", countsText(messages, unseen), sizeText(bytes))
	if got := ta.totalRows(); len(got) != 1 || got[0] != want {
		t.Fatalf("the rows of sums: %q, want %q\n%s", got, want, strings.Join(ta.screen(), "\n"))
	}
	fl := ta.a.top().(*FolderList)
	last := len(fl.rows) - 1
	if !fl.rows[last].total || !fl.rows[last-1].isFolder() {
		t.Fatalf("the last rows: %+v", fl.rows[last-1:])
	}
	for _, k := range []string{"end", "down", "n", "space", "tab"} {
		ta.key(k)
		if fl.sel != last-1 || fl.current() == nil {
			t.Fatalf("%s: the bar is on row %d, want the last folder (%d)", k, fl.sel, last-1)
		}
	}
	for _, kind := range []MouseKind{MouseClick, MouseDouble} {
		if cmd := fl.Mouse(ta.a, MouseEvent{X: 10, Y: last - fl.top + 1, Kind: kind}); cmd != nil || fl.sel != last-1 {
			t.Fatalf("a click on the row of sums: command %v, the bar on row %d", cmd != nil, fl.sel)
		}
	}
	ta.key("w")
	ta.typeText("Total") // with Return
	if fl.sel != last-1 || !strings.Contains(ta.a.status, "No folder matches") {
		t.Errorf("a search for the row of sums: row %d, status %q", fl.sel, ta.a.status)
	}
}

// TestFolderTotalsKey: an account that must count shows the sum of its
// counts, and no size before Z. A size of only some folders says so.
func TestFolderTotalsKey(t *testing.T) {
	ta, _ := sizeApp(t, false, "")
	_, messages, unseen, bytes := ta.trueTotal(ta.ac)
	counts := countsText(messages, unseen)
	check := func(when, want string) {
		t.Helper()
		if got := ta.totalRows(); len(got) != 1 || got[0] != want {
			t.Fatalf("%s: %q, want %q\n%s", when, got, want, strings.Join(ta.screen(), "\n"))
		}
	}
	check("before Z", "Total: 9 folders "+counts)
	inbox := ta.trueSize("INBOX")
	ta.ac.setSize("INBOX", inbox, nil)
	check("one folder has a size", "Total: 9 folders, 1 with a size "+counts+" "+sizeText(inbox))
	ta.key("z")
	check("after Z", "Total: 9 folders "+counts+" "+sizeText(bytes))
}

// TestFolderTotalsOffScreen: the sums are of all folders, also of the
// ones the screen has no room for: each one is asked for once, for its
// count (the server gave none with the list) and for its size. A folder
// that gives no size is not asked for again and again.
func TestFolderTotalsOffScreen(t *testing.T) {
	ta, rec := sizeAppAt(t, true, "", 12, func(r *sizeRec) { r.bad, r.noCounts = "Sent", true })
	fl := ta.a.top().(*FolderList)
	names := ta.folderNames()
	if fl.h >= len(names) {
		t.Fatalf("the screen has room for all %d folders (%d rows)", len(names), fl.h)
	}
	if got := ta.totalRows(); len(got) != 0 {
		t.Fatalf("the row of sums is on the first screen: %q", got)
	}
	once := func(when string) {
		t.Helper()
		sorted := slices.Sorted(slices.Values(names))
		rec.get(func() {
			if got := slices.Sorted(slices.Values(rec.asked[1])); !slices.Equal(got, sorted) {
				t.Fatalf("%s: asked for the sizes of %q, want each folder once", when, rec.asked[1])
			}
			if got := slices.Sorted(slices.Values(rec.status[1])); !slices.Equal(got, sorted) {
				t.Fatalf("%s: asked for the counts of %q, want each folder once", when, rec.status[1])
			}
			if rec.stores != 1 {
				t.Fatalf("%s: %d stores", when, rec.stores)
			}
		})
	}
	once("the list opened")
	for range 5 {
		ta.msg(nil)
		ta.a.View()
	}
	once("5 events later")
	_, messages, unseen, _ := ta.trueTotal(ta.ac)
	var bytes int64
	for _, name := range names {
		if name != "Sent" {
			bytes += ta.trueSize(name)
		}
	}
	ta.key("end")
	want := fmt.Sprintf("Total: 9 folders, 8 with a size %s %s", countsText(messages, unseen), sizeText(bytes))
	if got := ta.totalRows(); len(got) != 1 || got[0] != want {
		t.Fatalf("after End: %q, want %q\n%s", got, want, strings.Join(ta.screen(), "\n"))
	}
	if r := fl.current(); r == nil || fl.sel != len(fl.rows)-2 {
		t.Fatalf("End: the bar is on row %d of %d", fl.sel, len(fl.rows))
	}
	once("after End")
	// ^R asks again: once more for each folder.
	ta.key("ctrl+r")
	rec.get(func() {
		if len(rec.status[1]) != 2*len(names) || len(rec.asked[1]) != 2*len(names) {
			t.Fatalf("after ^R: %d counts and %d sizes asked for, want %d each", len(rec.status[1]), len(rec.asked[1]), 2*len(names))
		}
	})
}

// TestFolderTotalsAccounts: with two accounts each one has its row of
// sums, and the list ends with the sums of both. The rows that are no
// folder take no key, no click and no command, also not in the index.
func TestFolderTotalsAccounts(t *testing.T) {
	two := t.Name() + " two"
	second := "\n[[account]]\nname = \"" + two + "\"\ntype = \"demo\"\nemail = \"you@neopine.example\"\n"
	ta := newTestAppWith(t, "", demoAccount+second, 5*time.Second)
	if len(ta.a.accounts) != 2 {
		t.Fatalf("%d accounts", len(ta.a.accounts))
	}
	ta.key("l")
	fl, ok := ta.a.top().(*FolderList)
	if !ok {
		t.Fatalf("the top screen is %T", ta.a.top())
	}
	ta.a.View()
	ta.msg(nil)
	var want []string
	var folders, messages, unseen int
	var bytes int64
	for _, ac := range ta.a.accounts {
		n, m, u, b := ta.trueTotal(ac)
		want = append(want, fmt.Sprintf("Total: %d folders %s %s", n, countsText(m, u), sizeText(b)))
		folders, messages, unseen, bytes = folders+n, messages+m, unseen+u, bytes+b
	}
	want = append(want, fmt.Sprintf("Total: %d folders %s %s", folders, countsText(messages, unseen), sizeText(bytes)))
	screen := strings.Join(ta.screen(), "\n")
	if got := ta.totalRows(); !slices.Equal(got, want) {
		t.Fatalf("the rows of sums:\n%q, want\n%q\n%s", got, want, screen)
	}
	if strings.Count(screen, "All accounts") != 1 || strings.Index(screen, "All accounts") < strings.LastIndex(screen, "Folder-collection") {
		t.Fatalf("the title of the last row of sums:\n%s", screen)
	}

	// The keys go from folder to folder.
	var steps []string
	ta.key("home")
	for range len(fl.rows) + 2 {
		r := fl.current()
		if r == nil || r.acct == nil {
			t.Fatalf("the bar is on row %d: %+v", fl.sel, fl.rows[fl.sel])
		}
		steps = append(steps, r.acct.Name()+"/"+r.folder.Name)
		ta.key("down")
	}
	if n := len(slices.Compact(steps)); n != folders {
		t.Fatalf("Down went to %d folders of %d: %q", n, folders, steps)
	}
	// No click selects a title or a row of sums.
	sel := fl.sel
	for i, r := range fl.rows {
		if r.isFolder() || i < fl.top || i >= fl.top+fl.h {
			continue
		}
		for _, kind := range []MouseKind{MouseClick, MouseDouble} {
			if cmd := fl.Mouse(ta.a, MouseEvent{X: 10, Y: i - fl.top + 1, Kind: kind}); cmd != nil || fl.sel != sel {
				t.Fatalf("a click on row %d (%+v): command %v, the bar on row %d", i, r, cmd != nil, fl.sel)
			}
		}
	}
	// A small screen: at the end of the list the last rows of sums show.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 14})
	ta.key("home")
	if got := ta.totalRows(); len(got) != 0 {
		t.Fatalf("a row of sums at the top of a small screen: %q", got)
	}
	ta.key("end")
	if got := ta.totalRows(); !slices.Equal(got, want[1:]) {
		t.Fatalf("End on a small screen shows %q, want %q\n%s", got, want[1:], strings.Join(ta.screen(), "\n"))
	}
	if fl.sel < fl.top || fl.sel >= fl.top+fl.h {
		t.Fatalf("the bar (row %d) is not on the screen (rows %d to %d)", fl.sel, fl.top, fl.top+fl.h-1)
	}
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})

	// The index: ] stops at the last folder, the pane has no sums.
	lastName := fl.current().folder.Name
	ta.key("enter")
	if _, ok := ta.a.top().(*IndexScreen); !ok || ta.a.folder.acct.Name() != two || ta.a.folder.name != lastName {
		t.Fatalf("Return on the last folder: %T, %q", ta.a.top(), ta.a.folder.name)
	}
	ta.key("]")
	if ta.a.status != "Already on last folder" {
		t.Fatalf("] on the last folder: %q", ta.a.status)
	}
	ta.key("[")
	if ta.a.folder.name == lastName {
		t.Fatalf("[ did not open the folder before: %q", ta.a.status)
	}
	ta.key("\\")
	pane := strings.Join(ta.screen(), "\n")
	if !strings.Contains(ta.a.status, "Folder pane on") || strings.Contains(pane, "Total: ") || strings.Contains(pane, "All accounts") {
		t.Fatalf("the folder pane (%q):\n%s", ta.a.status, pane)
	}
	// The list that chooses a folder has none.
	ta.key("v")
	ta.key("ctrl+t")
	pick, ok := ta.a.top().(*FolderList)
	if !ok || pick.pick == nil {
		t.Fatalf("no folder picker: %T", ta.a.top())
	}
	if text := strings.Join(ta.screen(), "\n"); strings.Contains(text, "Total: ") || strings.Contains(text, "All accounts") {
		t.Fatalf("the folder picker has sums:\n%s", text)
	}
}
