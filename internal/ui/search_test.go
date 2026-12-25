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

// Tests of the search of all folders: F (search.go).

// searchRec records what the stores of a "searchtest" account were asked.
// The type is a demo account that is searched on a store of its own, as
// an IMAP account is.
type searchRec struct {
	mu        sync.Mutex
	stores    int
	connects  map[int]int
	closes    map[int]int
	searched  map[int][]string
	examined  map[int]bool  // Examine was called before Connect
	noConnect bool          // a store of the search cannot connect
	fail      string        // a folder whose search fails
	gate      chan struct{} // when set: a search waits for it, or for its end
}

var searchRecs sync.Map // account name -> *searchRec

func searchRecOf(name string) *searchRec {
	r, _ := searchRecs.LoadOrStore(name, &searchRec{connects: map[int]int{}, closes: map[int]int{}, searched: map[int][]string{}, examined: map[int]bool{}})
	return r.(*searchRec)
}

type searchStore struct {
	mail.Store
	rec *searchRec
	n   int // 1: the account's store; more: one the search made
}

func init() {
	searchOwnKinds["searchtest"] = true
	backend.RegisterStore("searchtest", func(acct *config.Account, env backend.Env) (mail.Store, error) {
		demo := *acct
		demo.Type = "demo"
		st, err := backend.NewStore(&demo, env)
		if err != nil {
			return nil, err
		}
		r := searchRecOf(acct.Name)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stores++
		return &searchStore{Store: st, rec: r, n: r.stores}, nil
	})
}

// Examine records the call (mail.Examiner): the search opens folders
// read-only.
func (s *searchStore) Examine() {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	if s.rec.connects[s.n] == 0 {
		s.rec.examined[s.n] = true
	}
}

func (s *searchStore) Connect(ctx context.Context) error {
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

func (s *searchStore) Close() error {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	s.rec.closes[s.n]++
	return nil // the demo store is shared: it stays
}

func (s *searchStore) Search(ctx context.Context, folder string, q mail.Query) ([]mail.UID, error) {
	r := s.rec
	r.mu.Lock()
	r.searched[s.n] = append(r.searched[s.n], folder)
	gate, fail := r.gate, r.fail
	r.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if folder == fail {
		return nil, errors.New("SEARCH refused")
	}
	return s.Store.Search(ctx, folder, q)
}

// searchFor presses F on the screen that is on top, types the text and
// Return.
func (ta *testApp) searchFor(text string) *SearchScreen {
	ta.t.Helper()
	ta.key("f")
	if ta.a.prompt == nil || ta.a.prompt.Label != "Search all folders for: " {
		ta.t.Fatalf("no search prompt on %T (status %q)", ta.a.top(), ta.a.status)
	}
	ta.a.prompt.Input.Set("")
	ta.typeKeys(text)
	ta.key("enter")
	s, ok := ta.a.top().(*SearchScreen)
	if !ok {
		ta.t.Fatalf("the top screen is %T (status %q)", ta.a.top(), ta.a.status)
	}
	return s
}

// hitKey names a found message.
func hitKey(ac *Account, folder string, uid mail.UID) string {
	return fmt.Sprintf("%s/%s/%d", ac.Name(), folder, uid)
}

// trueHits asks every folder of every account itself.
func (ta *testApp) trueHits(text string) []string {
	ta.t.Helper()
	var out []string
	for _, ac := range ta.a.accounts {
		for _, f := range ac.Folders {
			if f.NoSelect {
				continue
			}
			uids, err := ac.Store.Search(context.Background(), f.Name, mail.Query{Text: text})
			if err != nil {
				ta.t.Fatal(err)
			}
			for _, u := range uids {
				out = append(out, hitKey(ac, f.Name, u))
			}
		}
	}
	slices.Sort(out)
	return out
}

func (s *SearchScreen) keys() []string {
	var out []string
	for _, h := range s.r.hits {
		out = append(out, hitKey(h.acct, h.folder, h.env.UID))
	}
	slices.Sort(out)
	return out
}

// pick puts the cursor on the found message of a folder.
func (s *SearchScreen) pick(t *testing.T, folder string) searchHit {
	t.Helper()
	for i, h := range s.r.hits {
		if h.folder == folder {
			s.sel = i
			return h
		}
	}
	t.Fatalf("nothing found in %s: %q", folder, s.keys())
	return searchHit{}
}

// F in the main menu searches every folder; the list has what each folder
// has, the newest first.
func TestSearchAllFolders(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("m")
	if !slices.ContainsFunc(mainItems, func(it menuItem) bool { return it.key == "F" && it.name == "SEARCH" }) {
		t.Fatal("the main menu has no F SEARCH")
	}
	s := ta.searchFor("coast")
	if !s.r.finished || ta.a.search != nil {
		t.Fatalf("the search did not end: %d of %d folders", s.r.done, s.r.folders)
	}
	want := ta.trueHits("coast")
	if got := s.keys(); !slices.Equal(got, want) || len(got) < 2 {
		t.Fatalf("found %q, want %q", got, want)
	}
	for i := 1; i < len(s.r.hits); i++ {
		if s.r.hits[i].env.Date.After(s.r.hits[i-1].env.Date) {
			t.Fatalf("not the newest first: %v before %v", s.r.hits[i-1].env.Date, s.r.hits[i].env.Date)
		}
	}
	// The cursor stays at the top while the list grows (the newest
	// message is in Sent, which answers after INBOX).
	if s.sel != 0 || s.r.hits[0].folder != "Sent" {
		t.Fatalf("the cursor is on %d, the first is in %s", s.sel, s.r.hits[0].folder)
	}
	screen := strings.Join(ta.screen(), "\n")
	if s.Title() != "SEARCH" {
		t.Errorf("title %q", s.Title())
	}
	for _, w := range []string{fmt.Sprintf("%s with \"coast\"", count(len(want))), "INBOX", "Sent", "Photo from the coast"} {
		if !strings.Contains(screen, w) {
			t.Errorf("the screen lacks %q:\n%s", w, screen)
		}
	}
	for _, k := range []string{"F", "<", "P", "N"} {
		if !slices.ContainsFunc(s.Keys(ta.a), func(x Key) bool { return x.Label == k }) {
			t.Errorf("the key menu lacks %s", k)
		}
	}
	// < goes back to the main menu.
	ta.key("<")
	if _, ok := ta.a.top().(*MainMenu); !ok {
		t.Fatalf("< went to %T", ta.a.top())
	}
}

// Return opens a found message in its folder; < there comes back to the
// list, I goes to the index of the folder.
func TestSearchOpen(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("m")
	s := ta.searchFor("coast")
	h := s.pick(t, "Sent")
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || ta.a.folder.name != "Sent" || v.uid != h.env.UID {
		t.Fatalf("top %T, folder %q (status %q)", ta.a.top(), ta.a.folder.name, ta.a.status)
	}
	if !hasKey(v.Keys(ta.a), "<", "Search") {
		t.Error("the message text has no < Search")
	}
	ta.key("<")
	if ta.a.top() != Screen(s) {
		t.Fatalf("< went to %T", ta.a.top())
	}
	// A message of another folder; then I.
	h = s.pick(t, "INBOX")
	ta.key("enter")
	if v, ok := ta.a.top().(*ViewerScreen); !ok || ta.a.folder.name != "INBOX" || v.uid != h.env.UID {
		t.Fatalf("top %T, folder %q (status %q)", ta.a.top(), ta.a.folder.name, ta.a.status)
	}
	ta.key("i")
	if _, ok := ta.a.top().(*IndexScreen); !ok || ta.cur() != h.env.UID {
		t.Fatalf("I went to %T", ta.a.top())
	}
}

// The open folder is not opened again: its filter goes when it hides the
// message, and its marks show in the list.
func TestSearchOpenFolder(t *testing.T) {
	ta := newTestApp(t, "")
	f := ta.a.folder
	lunch, coast := ta.subjectAt("lunch?"), ta.subjectAt("Photo from the coast")
	ta.key("/")
	ta.typeKeys("lunch")
	ta.key("enter")
	if f.filter == nil || f.passes(coast) {
		t.Fatal("no filter, or it shows the coast")
	}
	if f.Flags(lunch).Has(mail.FlagSeen) {
		t.Fatal("the lunch message is read")
	}
	ta.key("m")
	s := ta.searchFor("coast")
	h := s.pick(t, "INBOX")
	ta.key("enter")
	if _, ok := ta.a.top().(*ViewerScreen); !ok || ta.a.folder != f || f.filter != nil {
		t.Fatalf("top %T, same folder %v, filter %v (status %q)", ta.a.top(), ta.a.folder == f, f.filter, ta.a.status)
	}
	ta.key("<")

	// The marks of the open folder are the newer ones.
	s = ta.searchFor("lunch")
	for i, x := range s.r.hits {
		if x.folder == "INBOX" && x.env.UID == lunch {
			s.sel, h = i, x
		}
	}
	if h.env.UID != lunch {
		t.Fatalf("the lunch message is not found: %q", s.keys())
	}
	if !strings.Contains(s.line(ta.a, h, false, 100, 10, 20, false), ta.a.th.Icons.New) {
		t.Fatal("the unread message has no New mark")
	}
	ta.key("enter")
	ta.key("<")
	if strings.Contains(s.line(ta.a, h, false, 100, 10, 20, false), ta.a.th.Icons.New) {
		t.Fatal("the message that was read has the New mark")
	}
}

// F in the folder list; < there goes back to the folder list.
func TestSearchFolderList(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("l")
	if !hasKey(ta.a.top().Keys(ta.a), "F", "Search") {
		t.Error("the folder list has no F Search")
	}
	s := ta.searchFor("generics")
	if want := ta.trueHits("generics"); !slices.Equal(s.keys(), want) || len(want) == 0 {
		t.Fatalf("found %q, want %q", s.keys(), want)
	}
	if !hasKey(s.Keys(ta.a), "<", "FldrList") {
		t.Error("the list has no < FldrList")
	}
	// F again: another text, in the same list.
	ta.key("f")
	if ta.a.prompt == nil || ta.a.prompt.Input.Value() != "generics" {
		t.Fatalf("the prompt does not have the last text")
	}
	ta.key("esc")
	s2 := ta.searchFor("coast")
	if s2 != s || !slices.Equal(s.keys(), ta.trueHits("coast")) {
		t.Fatalf("the second search: %q", s.keys())
	}
	ta.key("<")
	if _, ok := ta.a.top().(*FolderList); !ok {
		t.Fatalf("< went to %T", ta.a.top())
	}
}

// Nothing found; no text: no search.
func TestSearchNothing(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("m")
	s := ta.searchFor("zzqqxxnothing")
	if len(s.r.hits) != 0 || !strings.Contains(ta.screen()[0], "No message has") {
		t.Fatalf("hits %q, screen %q", s.keys(), ta.screen())
	}
	ta.key("enter")
	if _, ok := ta.a.top().(*SearchScreen); !ok || !strings.Contains(ta.a.status, "No message") {
		t.Fatalf("Return: %T %q", ta.a.top(), ta.a.status)
	}
	ta.key("<")
	ta.key("f")
	ta.a.prompt.Input.Set("")
	ta.key("enter")
	if _, ok := ta.a.top().(*MainMenu); !ok {
		t.Fatalf("an empty text opened %T", ta.a.top())
	}
}

// Two accounts: both are searched, and the list names the account.
func TestSearchTwoAccounts(t *testing.T) {
	two := t.Name() + " two"
	second := "\n[[account]]\nname = \"" + two + "\"\ntype = \"demo\"\nemail = \"you@neopine.example\"\n"
	ta := newTestAppWith(t, "", demoAccount+second, 5*time.Second)
	if len(ta.a.accounts) != 2 {
		t.Fatalf("%d accounts", len(ta.a.accounts))
	}
	ta.key("m")
	s := ta.searchFor("coast")
	if want := ta.trueHits("coast"); !slices.Equal(s.keys(), want) {
		t.Fatalf("found %q, want %q", s.keys(), want)
	}
	if !s.r.multi() || !slices.ContainsFunc(s.r.hits, func(h searchHit) bool { return h.place(true) == two+": Sent" }) {
		t.Fatal("the list does not name the account")
	}
	// A message of the second account opens in it.
	for i, h := range s.r.hits {
		if h.acct.Name() == two && h.folder == "Sent" {
			s.sel = i
		}
	}
	ta.key("enter")
	if _, ok := ta.a.top().(*ViewerScreen); !ok || ta.a.folder.acct.Name() != two {
		t.Fatalf("top %T, account %q (status %q)", ta.a.top(), ta.a.folder.acct.Name(), ta.a.status)
	}
}

func TestCutLeft(t *testing.T) {
	for _, c := range []struct {
		in   string
		w    int
		want string
	}{{"INBOX", 8, "INBOX"}, {"Lists/golang-nuts", 12, "…golang-nuts"}, {"Lists/golang-nuts", 17, "Lists/golang-nuts"}, {"a/漢字漢字", 5, "…漢字"}} {
		if got := cutLeft(c.in, c.w, "…"); got != c.want {
			t.Errorf("cutLeft(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
		}
	}
}

// Gmail's All Mail has the mail of the other folders again: a message
// there is listed only when no other folder has it, in either order.
func TestSearchAllMail(t *testing.T) {
	all := "[Gmail]/All Mail"
	ac := &Account{Cfg: &config.Account{Name: "g"}, Folders: []mail.Folder{
		{Name: "INBOX", Role: mail.RoleInbox}, {Name: all, Role: mail.RoleAll}, {Name: "Lists"}}}
	sa := &searchAcct{acct: ac, virtual: map[string]bool{all: true}}
	r := &searchRun{}
	env := func(uid mail.UID, id string) *mail.Envelope {
		return &mail.Envelope{UID: uid, MessageID: id, Date: time.Unix(int64(uid), 0)}
	}
	r.add(sa, "INBOX", []*mail.Envelope{env(1, "<a>")})
	r.add(sa, all, []*mail.Envelope{env(10, "<a>"), env(11, "<b>"), env(12, "")})
	r.add(sa, "Lists", []*mail.Envelope{env(5, "<b>")})
	var got []string
	for _, h := range r.hits {
		got = append(got, hitKey(ac, h.folder, h.env.UID))
	}
	want := []string{"g/" + all + "/12", "g/Lists/5", "g/INBOX/1"}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}

// A message that is gone, or a UID that names another message now (the
// folder was made again): nothing opens.
func TestSearchChanged(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("m")
	s := ta.searchFor("coast")
	h := s.pick(t, "INBOX")
	e := *h.env
	e.MessageID = "<another@example.com>"
	s.r.hits[s.sel].env = &e
	ta.key("enter")
	if _, ok := ta.a.top().(*SearchScreen); !ok || !strings.Contains(ta.a.status, "changed since the search") {
		t.Fatalf("top %T, status %q", ta.a.top(), ta.a.status)
	}
	h = s.pick(t, "Sent")
	if err := ta.ac.Store.Move(context.Background(), "Sent", []mail.UID{h.env.UID}, "Archive"); err != nil {
		t.Fatal(err)
	}
	ta.key("enter")
	if _, ok := ta.a.top().(*SearchScreen); !ok || !strings.Contains(ta.a.status, "not in \"Sent\" any more") {
		t.Fatalf("top %T, status %q", ta.a.top(), ta.a.status)
	}
}

// An account of the IMAP kind is searched on a store of its own, which
// is closed at the end. The account's store is not asked.
func TestSearchOwnStore(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"searchtest\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	rec := searchRecOf(ta.ac.Name())
	ta.key("m")
	s := ta.searchFor("coast")
	rec.mu.Lock()
	stores, connects, closes, own, asked := rec.stores, rec.connects[2], rec.closes[2], len(rec.searched[2]), len(rec.searched[1])
	examined, accountExamined := rec.examined[2], rec.examined[1]
	rec.mu.Unlock()
	if stores != 2 || connects != 1 || closes != 1 || own != s.r.folders || asked != 0 {
		t.Fatalf("%d stores; the second: %d connects, %d closes, %d of %d folders; the account's store: %d", stores, connects, closes, own, s.r.folders, asked)
	}
	// The search's own store reads only: EXAMINE. The account's is not.
	if !examined || accountExamined {
		t.Fatalf("examine: the search's store %v, the account's %v", examined, accountExamined)
	}
	if want := ta.trueHits("coast"); !slices.Equal(s.keys(), want) {
		t.Fatalf("found %q, want %q", s.keys(), want)
	}
}

// A store that cannot connect, and a folder that fails: told at the top
// of the list; the store is closed.
func TestSearchErrors(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"searchtest\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	rec := searchRecOf(ta.ac.Name())
	rec.mu.Lock()
	rec.fail = "Sent"
	rec.mu.Unlock()
	ta.key("m")
	s := ta.searchFor("coast")
	if !s.r.finished || s.r.failed != 1 || !strings.Contains(strings.Join(ta.screen(), "\n"), "1 folder not searched") {
		t.Fatalf("failed %d:\n%s", s.r.failed, strings.Join(ta.screen(), "\n"))
	}
	for _, h := range s.r.hits {
		if h.folder == "Sent" {
			t.Fatal("a hit in the folder that failed")
		}
	}
	rec.mu.Lock()
	rec.noConnect = true
	rec.mu.Unlock()
	s = ta.searchFor("coast")
	screen := strings.Join(ta.screen(), "\n")
	if !s.r.finished || s.r.failed != s.r.folders || len(s.r.hits) != 0 || !strings.Contains(screen, "the server is away") {
		t.Fatalf("failed %d of %d:\n%s", s.r.failed, s.r.folders, screen)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.stores != 3 || rec.closes[2] != 1 || rec.closes[3] != 1 {
		t.Fatalf("%d stores, closes %v", rec.stores, rec.closes)
	}
}

// < while a search runs stops it, and its store is closed. A list that
// was left another way (M) stops at the next answer.
func TestSearchStop(t *testing.T) {
	ta := newTestAppWith(t, "", "type = \"searchtest\"\nemail = \"you@neopine.example\"\n", 300*time.Millisecond)
	rec := searchRecOf(ta.ac.Name())
	gate := make(chan struct{})
	rec.mu.Lock()
	rec.gate = gate
	rec.mu.Unlock()
	ta.key("m")
	s := ta.searchFor("coast")
	if s.r.finished || ta.a.search == nil {
		t.Fatal("the search ended")
	}
	ta.key("<")
	if ta.a.search != nil {
		t.Fatal("< did not stop the search")
	}
	closed := func(n int) bool {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			rec.mu.Lock()
			c := rec.closes[n]
			rec.mu.Unlock()
			if c == 1 {
				return true
			}
		}
		return false
	}
	if !closed(2) {
		t.Fatal("the store of the search was not closed")
	}

	// M: the list goes; the next answer stops the search.
	cmd := ta.a.startSearch("coast")
	r := ta.a.search
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }() // one account: the command of its first folder
	ta.key("m")
	close(gate)
	ta.msg(<-ch)
	if ta.a.search != nil || r.ctx.Err() == nil {
		t.Fatal("the search goes on with no list")
	}
	if !closed(3) {
		t.Fatal("the store of the second search was not closed")
	}
}
