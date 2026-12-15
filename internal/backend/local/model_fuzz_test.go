package local_test

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// The model test runs random operations through the Store and checks
// every folder against a model after each one: the same messages (by
// text), in the same order where the format keeps one, with the right
// flags, none lost, none twice.

var modelFormats = []string{"mbox", "mmdf", "mbx", "tenex", "mtx", "mix", "mx", "mh", "maildir"}

// modelFolders are the names the operations use. "Trash" is the
// account's: Move and Copy make it when it is missing.
var modelFolders = []string{"INBOX", "a", "b", "c d", "dir/e", "日本", "Trash", "missing"}

// bodyLines attack the formats: From lines, MMDF and record lines.
var bodyLines = []string{
	"From me Mon Dec 14 10:00:00 2026", ">From quoted", ">>From twice", "From here, no date",
	"\x01\x01\x01\x01", "1-Jan-2026 00:00:00 +0000,5;000000000000", "*mbx*",
	":msg:00000001:20261214100000+0000:00000005:", "", ".", "nul\x00byte", "8bit \xe9\xff\xfe",
	"lone\rcr", "Status: RO", "X-Status: D", "S00000001",
}

// canon is the text of a message as every format keeps it: LF line ends,
// From lines without their ">", MMDF lines without ^A, a last line end.
func canon(raw []byte) string {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	var b strings.Builder
	for _, l := range strings.SplitAfter(string(raw), "\n") {
		if l == "" {
			continue
		}
		if t := strings.TrimLeft(l, ">"); strings.HasPrefix(t, "From ") {
			l = t
		}
		l = strings.TrimLeft(l, "\x01")
		b.WriteString(l)
	}
	s := b.String()
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

type mmsg struct {
	text  string // canon
	token string // in the body, for Search
	flags mail.Flags
	date  time.Time
}

type model struct {
	t       *testing.T
	format  string
	ctx     context.Context
	acct    *config.Account
	st      mail.Store
	folders map[string][]mmsg
	pool    []mail.Flag // flags both mbox (INBOX) and format keep
	n       int         // messages made
	log     []string
}

func (m *model) formatOf(folder string) string {
	if strings.EqualFold(folder, "INBOX") {
		return "mbox"
	}
	return m.format
}

func (m *model) keep(folder string, fs mail.Flags) mail.Flags {
	return keptFlags(m.formatOf(folder), fs)
}

func newModel(t *testing.T, format string) *model {
	dir := t.TempDir()
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("NEOPINE_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("MH", filepath.Join(dir, "home", ".mh_profile"))
	spool := filepath.Join(dir, "spool", "you")
	if err := os.MkdirAll(filepath.Dir(spool), 0o700); err != nil {
		t.Fatal(err)
	}
	m := &model{t: t, format: format, ctx: context.Background(),
		acct: &config.Account{Name: "local", Type: "local", InboxPath: spool, Path: filepath.Join(dir, "mail"),
			FolderFormat: format, Trash: "Trash"},
		folders: map[string][]mmsg{"INBOX": nil}}
	for _, f := range fuzzFlags {
		if keptFlags("mbox", mail.Flags{f: true}).Has(f) && keptFlags(format, mail.Flags{f: true}).Has(f) {
			m.pool = append(m.pool, f)
		}
	}
	m.connect()
	return m
}

func (m *model) connect() {
	st, err := backend.NewStore(m.acct, backend.Env{})
	if err != nil {
		m.t.Fatal(err)
	}
	if err := st.Connect(m.ctx); err != nil {
		m.t.Fatal(err)
	}
	m.st = st
}

func (m *model) fail(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("%s: %s\nsteps:\n  %s", m.format, fmt.Sprintf(format, args...), strings.Join(m.log, "\n  "))
}

// newMsg makes a message from the next bytes.
func (m *model) newMsg(r *byteReader) ([]byte, string) {
	m.n++
	tok := fmt.Sprintf("tok%dz", m.n)
	var b strings.Builder
	fmt.Fprintf(&b, "From: a%d@example.com\nSubject: model %d\nMessage-ID: <%d@model>\n\n", m.n, m.n, m.n)
	for i, k := 0, int(r.next()%6); i < k; i++ {
		b.WriteString(bodyLines[int(r.next())%len(bodyLines)] + "\n")
	}
	b.WriteString(tok + "\n")
	s := b.String()
	opt := r.next()
	if opt&1 != 0 {
		s = strings.TrimSuffix(s, "\n") // no last line end
	}
	if opt&2 != 0 {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	if opt&4 != 0 && r.next()%8 == 0 {
		s += strings.Repeat("big line of text\n", 20000) // 340 KB
	}
	return []byte(s), tok
}

func (m *model) flagsFrom(bits byte) mail.Flags {
	fs := mail.Flags{}
	for i, f := range m.pool {
		if bits&(1<<i) != 0 {
			fs[f] = true
		}
	}
	return fs
}

// real reads a folder: its UIDs and messages in order.
func (m *model) real(folder string) ([]mail.UID, []mmsg) {
	m.t.Helper()
	st, err := m.st.Open(m.ctx, folder)
	if err != nil {
		m.fail("open %s: %v", folder, err)
	}
	var out []mmsg
	for _, uid := range st.UIDs {
		msg, err := m.st.Fetch(m.ctx, folder, uid)
		if err != nil {
			m.fail("fetch %s %d: %v", folder, uid, err)
		}
		out = append(out, mmsg{text: canon(msg.Raw), flags: st.Flags[uid]})
	}
	return st.UIDs, out
}

func key(x mmsg) string {
	fl := make([]string, 0, len(x.flags))
	for f, on := range x.flags {
		if on {
			fl = append(fl, string(f))
		}
	}
	sort.Strings(fl)
	return x.text + "\x00" + strings.Join(fl, " ")
}

// uids maps the model messages of a folder to their UIDs. In the formats
// with an order the places match; maildir has none, so the texts do.
func (m *model) uids(folder string) []mail.UID {
	m.t.Helper()
	uids, got := m.real(folder)
	want := m.folders[folder]
	if len(got) != len(want) {
		m.fail("%s: %d messages, model has %d", folder, len(got), len(want))
	}
	if m.formatOf(folder) != "maildir" {
		for i := range got {
			if got[i].text != want[i].text {
				m.fail("%s: message %d:\n got %q\nwant %q", folder, i, short(got[i].text), short(want[i].text))
			}
			if !sameFlags(got[i].flags, want[i].flags) {
				m.fail("%s: message %d flags %v, want %v", folder, i, got[i].flags, want[i].flags)
			}
		}
		return uids
	}
	free := map[string][]mail.UID{}
	for i, g := range got {
		free[key(g)] = append(free[key(g)], uids[i])
	}
	out := make([]mail.UID, len(want))
	for i, w := range want {
		list := free[key(w)]
		if len(list) == 0 {
			m.fail("%s: message %d (%q %v) not found", folder, i, short(w.text), w.flags)
		}
		out[i], free[key(w)] = list[0], list[1:]
	}
	return out
}

func short(s string) string {
	if len(s) > 300 {
		return s[:300] + fmt.Sprintf("...(%d bytes)", len(s))
	}
	return s
}

// check compares every folder and the folder list with the model.
func (m *model) check() {
	m.t.Helper()
	list, err := m.st.Folders(m.ctx)
	if err != nil {
		m.fail("folders: %v", err)
	}
	var got, want []string
	for _, f := range list {
		if !f.NoSelect {
			got = append(got, f.Name)
		}
	}
	for name := range m.folders {
		want = append(want, name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		m.fail("folders %q, model %q", got, want)
	}
	for name := range m.folders {
		m.uids(name)
	}
}

type byteReader struct {
	b []byte
	i int
}

func (r *byteReader) next() byte {
	if r.i >= len(r.b) {
		return 0
	}
	r.i++
	return r.b[r.i-1]
}

func (r *byteReader) done() bool { return r.i >= len(r.b) }

func (m *model) folder(r *byteReader) string { return modelFolders[int(r.next())%len(modelFolders)] }

// pick chooses some messages of a folder (by place) from a bit mask.
func pick(n int, mask byte) []int {
	var out []int
	for i := 0; i < n; i++ {
		if mask&(1<<(i%8)) != 0 {
			out = append(out, i)
		}
	}
	return out
}

func (m *model) step(r *byteReader) {
	m.t.Helper()
	op := r.next() % 11
	switch op {
	case 0, 1: // append
		f := m.folder(r)
		raw, tok := m.newMsg(r)
		fl := m.flagsFrom(r.next())
		date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local).Add(time.Duration(m.n) * time.Minute)
		m.log = append(m.log, fmt.Sprintf("append %s %d bytes %v", f, len(raw), fl))
		err := m.st.Append(m.ctx, f, raw, fl.List(), date)
		_, exists := m.folders[f]
		if !exists && f != "Trash" {
			if err == nil {
				m.fail("append to missing %s worked", f)
			}
			return
		}
		if err != nil {
			m.fail("append %s: %v", f, err)
		}
		m.folders[f] = append(m.folders[f], mmsg{text: canon(raw), token: tok, flags: m.keep(f, fl), date: date})
	case 2, 3: // copy or move
		src, dst := m.folder(r), m.folder(r)
		if _, ok := m.folders[src]; !ok {
			return
		}
		uids := m.uids(src)
		idx := pick(len(uids), r.next())
		var sel []mail.UID
		for _, i := range idx {
			sel = append(sel, uids[i])
		}
		move := op == 3
		m.log = append(m.log, fmt.Sprintf("move=%v %s %v -> %s", move, src, idx, dst))
		var err error
		if move {
			err = m.st.Move(m.ctx, src, sel, dst)
		} else {
			err = m.st.Copy(m.ctx, src, sel, dst)
		}
		_, exists := m.folders[dst]
		if src == dst || (!exists && dst != "Trash") {
			if err == nil && len(sel) > 0 {
				m.fail("copy or move %s -> %s worked", src, dst)
			}
			if !exists && dst == "Trash" && err == nil {
				m.folders[dst] = nil
			}
			return
		}
		if err != nil {
			m.fail("move=%v %s -> %s: %v", move, src, dst, err)
		}
		if !exists {
			m.folders[dst] = nil
		}
		for _, i := range idx {
			c := m.folders[src][i]
			c.flags = m.keep(dst, c.flags)
			m.folders[dst] = append(m.folders[dst], c)
		}
		if move {
			gone := map[int]bool{}
			for _, i := range idx {
				gone[i] = true
			}
			var keep []mmsg
			for i, x := range m.folders[src] {
				if !gone[i] {
					keep = append(keep, x)
				}
			}
			m.folders[src] = keep
		}
	case 4, 5: // flags
		f := m.folder(r)
		if _, ok := m.folders[f]; !ok {
			return
		}
		uids := m.uids(f)
		idx := pick(len(uids), r.next())
		fl := m.flagsFrom(r.next())
		add := r.next()%2 == 0
		var sel []mail.UID
		for _, i := range idx {
			sel = append(sel, uids[i])
		}
		m.log = append(m.log, fmt.Sprintf("flags %s %v add=%v %v", f, idx, add, fl))
		if err := m.st.SetFlags(m.ctx, f, sel, fl.List(), add); err != nil {
			m.fail("flags %s: %v", f, err)
		}
		for _, i := range idx {
			x := m.folders[f][i].flags.Clone()
			for k := range fl {
				if add {
					x[k] = true
				} else {
					delete(x, k)
				}
			}
			m.folders[f][i].flags = m.keep(f, x)
		}
	case 6: // expunge
		f := m.folder(r)
		if _, ok := m.folders[f]; !ok {
			return
		}
		uids := m.uids(f)
		mask := r.next()
		var sel []mail.UID
		in := map[int]bool{}
		if mask != 0 {
			for _, i := range pick(len(uids), mask) {
				sel = append(sel, uids[i])
				in[i] = true
			}
			if sel == nil {
				sel = []mail.UID{}
			}
		}
		m.log = append(m.log, fmt.Sprintf("expunge %s mask=%x", f, mask))
		if err := m.st.Expunge(m.ctx, f, sel); err != nil {
			m.fail("expunge %s: %v", f, err)
		}
		var keep []mmsg
		for i, x := range m.folders[f] {
			if x.flags.Has(mail.FlagDeleted) && (mask == 0 || in[i]) {
				continue
			}
			keep = append(keep, x)
		}
		m.folders[f] = keep
	case 7: // search
		f := m.folder(r)
		if _, ok := m.folders[f]; !ok || len(m.folders[f]) == 0 {
			return
		}
		uids := m.uids(f)
		tok := m.folders[f][int(r.next())%len(uids)].token
		got, err := m.st.Search(m.ctx, f, mail.Query{Text: strings.ToUpper(tok)})
		if err != nil {
			m.fail("search %s: %v", f, err)
		}
		var want []mail.UID
		for i, x := range m.folders[f] {
			if x.token == tok {
				want = append(want, uids[i])
			}
		}
		sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
		sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
		if fmt.Sprint(got) != fmt.Sprint(want) {
			m.fail("search %s %s: %v, want %v", f, tok, got, want)
		}
	case 8: // create, rename, delete a folder
		a, b := m.folder(r), m.folder(r)
		_, aok := m.folders[a]
		_, bok := m.folders[b]
		switch r.next() % 3 {
		case 0:
			m.log = append(m.log, "create "+a)
			err := m.st.CreateFolder(m.ctx, a)
			if aok || a == "INBOX" {
				if err == nil {
					m.fail("created %s twice", a)
				}
				return
			}
			if err != nil {
				m.fail("create %s: %v", a, err)
			}
			m.folders[a] = nil
		case 1:
			m.log = append(m.log, "rename "+a+" -> "+b)
			err := m.st.RenameFolder(m.ctx, a, b)
			if !aok || bok || a == "INBOX" || b == "INBOX" || a == b {
				if err == nil {
					m.fail("rename %s -> %s worked", a, b)
				}
				return
			}
			if err != nil {
				m.fail("rename %s -> %s: %v", a, b, err)
			}
			m.folders[b] = m.folders[a]
			delete(m.folders, a)
		case 2:
			m.log = append(m.log, "delete "+a)
			err := m.st.DeleteFolder(m.ctx, a)
			if !aok || a == "INBOX" {
				if err == nil {
					m.fail("deleted %s", a)
				}
				return
			}
			if err != nil {
				m.fail("delete %s: %v", a, err)
			}
			delete(m.folders, a)
		}
	case 9: // close and open the store again
		m.log = append(m.log, "reopen")
		if err := m.st.Close(); err != nil {
			m.fail("close: %v", err)
		}
		m.connect()
	case 10: // a Watch tick, as the UI's
		m.log = append(m.log, "status")
		for f := range m.folders {
			if st, err := m.st.Status(m.ctx, f); err != nil || st.Messages != len(m.folders[f]) {
				m.fail("status %s: %+v %v", f, st, err)
			}
		}
	}
}

func runModel(t *testing.T, format string, ops []byte) {
	old := local.SyncDelay
	local.SyncDelay = time.Hour // Close writes: no timer in the middle
	defer func() { local.SyncDelay = old }()
	m := newModel(t, format)
	r := &byteReader{b: ops}
	for steps := 0; !r.done() && steps < 200; steps++ {
		m.step(r)
		m.check()
	}
	if err := m.st.Close(); err != nil {
		m.fail("close: %v", err)
	}
	m.connect()
	m.check()
	m.st.Close()
	if testing.Verbose() {
		total := 0
		for _, f := range m.folders {
			total += len(f)
		}
		t.Logf("%s: %d steps, %d messages made, %d in %d folders", format, len(m.log), m.n, total, len(m.folders))
	}
}

// FuzzStoreModel runs random operations on a store with one format.
func FuzzStoreModel(f *testing.F) {
	seeds := [][]byte{
		// append to INBOX and a, move to Trash, flags, expunge, reopen
		{0, 0, 3, 0, 0, 1, 7, 2, 1, 0, 1, 4, 0, 0, 3, 2, 0, 6, 0xff, 4, 1, 0xff, 0x02, 0, 6, 1, 0, 9},
		// copy between folders, rename, delete, search
		{8, 1, 0, 0, 0, 1, 5, 2, 0, 0xff, 2, 1, 2, 0xff, 7, 2, 0, 8, 2, 3, 1, 8, 3, 0, 2, 9, 10},
		// big message and From lines
		{0, 0, 5, 0, 4, 5, 6, 7, 4, 0, 0, 0, 3, 0, 6, 0x01, 9, 7, 0, 0},
	}
	for i, s := range seeds {
		f.Add(uint8(i*4), s)
	}
	f.Fuzz(func(t *testing.T, which uint8, ops []byte) {
		if len(ops) > 400 {
			return
		}
		runModel(t, modelFormats[int(which)%len(modelFormats)], ops)
	})
}

// TestStoreModelLong runs long random operation lists on every format.
// It is slow: set NEOPINE_FUZZ_LONG=N (the number of runs per format).
func TestStoreModelLong(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("NEOPINE_FUZZ_LONG"))
	if n == 0 {
		t.Skip("set NEOPINE_FUZZ_LONG")
	}
	for _, format := range modelFormats {
		t.Run(format, func(t *testing.T) {
			for i := 0; i < n; i++ {
				seed := time.Now().UnixNano()
				ops := make([]byte, 300)
				rand.New(rand.NewSource(seed)).Read(ops)
				ok := t.Run(fmt.Sprint(seed), func(t *testing.T) { runModel(t, format, ops) })
				if !ok {
					t.Logf("ops: %q", ops)
					return
				}
			}
		})
	}
}
