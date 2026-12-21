package backup

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// The model test runs random steps on mail servers in memory and on a
// backup of them: mail comes and goes, folders get new UIDs, backups run,
// fail, are killed, and the backup's files are damaged. After each run it
// checks what must always hold:
//
//   complete   after a run without errors, the backup holds every message
//              the servers have
//   grows      a run never removes or changes a copy
//   no doubles the backup has no more copies of a message than the server
//              had at one time (also after kills and errors)
//   settled    a second run right after writes nothing
//   verified   the check of the backup finds no fault
//   safe       every path is inside the backup folder and safe on every
//              file system; half-written files never get a real name

// modelFolders are folder names of the servers: plain ones, ones that
// collide on a file system, and hostile ones.
var modelFolders = []string{
	"INBOX", "Sent", "Lists/go", "Lists", "inbox", "Trash",
	"a/b/c/d", "../up", "/abs", "..", ".", "", "CON", "nul.txt", "x.eml", "Lists/go.eml", "x.mbox", "x.maildir/cur",
	"é", "é", " lead", "trail ", "dot.", ".hidden", "a\\b", `a:b*c?"d<e>f|g`, "\x00\x01\x1f", "\xff\xfe",
	strings.Repeat("L", 300), strings.Repeat("d/", 90) + "deep", "per%cent", "tilde~2", "INBOX~2",
}

var modelAccounts = []string{"Work", "work", "../evil"}

type model struct {
	t       testing.TB
	format  string
	dir     string
	mem     *memFS // nil: the backup is on disk
	stores  []*fakeStore
	id      func([]byte) string
	bodies  []string
	n       int
	log     []string
	clean   bool // nothing damaged the backup so far
	damaged bool // damaged so that only a full run repairs it
	// noVerify: a mail file was damaged. A folder that is not on the
	// server any more cannot be repaired, so the check may find faults
	// for the rest of the test.
	noVerify bool
	// A state file of a folder that is not on the server any more cannot
	// be made again: the check then tells about it for ever.
	stateHurt, folderGone bool
	// boxHurt: a mailbox file was changed (not eml). What it holds can
	// change when mail is added to it, until a full run read it again.
	boxHurt bool
	most    map[mostKey]int // most copies of a message the server had when a run started
	runs    int
}

type mostKey struct{ acct, folder, id string }

func newModel(t testing.TB, format string, mem bool) *model {
	m := &model{t: t, format: format, dir: filepath.Join(t.TempDir(), "bk"), id: idFunc(format), clean: true, most: map[mostKey]int{}}
	if mem {
		m.mem = newMemFS()
	}
	for _, name := range modelAccounts {
		m.stores = append(m.stores, newFake(name))
	}
	m.bodies = append(m.bodies, hostileMessages[:12]...)
	return m
}

func (m *model) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *model) fail(format string, args ...any) {
	m.t.Helper()
	files := ""
	if m.mem != nil && os.Getenv("NEOPINE_BACKUP_MODEL_FILES") != "" {
		for _, k := range m.mem.keys(func(string) bool { return true }) {
			files += "\n  " + k
			if strings.HasSuffix(k, ".json") || strings.HasSuffix(k, stateSuffix) {
				files += "\n      " + strings.ReplaceAll(strings.TrimSpace(string(m.mem.data(k))), "\n", "\n      ")
			}
		}
		files = "\nfiles:" + files
	}
	if m.mem == nil && os.Getenv("NEOPINE_BACKUP_MODEL_FILES") != "" {
		var names []string
		sizes := tree(m.t, m.dir)
		for name := range sizes {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			files += fmt.Sprintf("\n  %s (%d)", name, sizes[name])
			if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, stateSuffix) {
				files += "\n      " + strings.ReplaceAll(strings.TrimSpace(string(m.read(name))), "\n", "\n      ")
			}
		}
		files = "\nfiles:" + files
	}
	m.t.Fatalf("%s: %s\nsteps:\n  %s%s", m.format, fmt.Sprintf(format, args...), strings.Join(m.log, "\n  "), files)
}

func (m *model) opts(full bool) Options {
	o := Options{Dir: m.dir, Format: m.format, Full: full, syncEvery: 2}
	for _, s := range m.stores {
		o.Sources = append(o.Sources, s.source())
	}
	if m.mem != nil {
		o.wrapFS = func(fsys) fsys { return m.mem }
	}
	return o
}

// contents reads what the backup holds: account name -> folder -> IDs.
func (m *model) contents() map[string]map[string][]string {
	if _, err := os.Stat(filepath.Join(m.dir, stateDir)); err != nil {
		return nil
	}
	byDir, err := readBackup(m.opts(false))
	if err != nil && (strings.Contains(err.Error(), "no backup here") || strings.Contains(err.Error(), "is damaged")) {
		return nil // the test removed or damaged the format file
	}
	if err != nil {
		m.fail("read the backup: %v", err)
	}
	out := map[string]map[string][]string{}
	for _, s := range m.stores {
		// The directory of an account, as the backup finds it: the
		// first one with its name.
		for n := 1; n < 20; n++ {
			d := encodeComponent(s.name)
			if n > 1 {
				d = fmt.Sprintf("%s~%d", d, n)
			}
			if m.owner(d) == strings.ToValidUTF8(s.name, badRune) {
				for dir, folders := range byDir {
					if foldKey(dir) == foldKey(d) {
						out[s.name] = folders
					}
				}
				break
			}
		}
	}
	return out
}

// owner reads which account a directory of the backup belongs to.
func (m *model) owner(dir string) string {
	var data []byte
	name := stateDir + "/" + dir + "/account.json"
	if m.mem != nil {
		data = m.mem.data(m.mem.key(name))
	} else {
		data, _ = os.ReadFile(filepath.Join(m.dir, filepath.FromSlash(name)))
	}
	var a acctMeta
	if !unsealJSON(data, &a) {
		return ""
	}
	return a.Account
}

func counts(ids []string) map[string]int {
	c := map[string]int{}
	for _, id := range ids {
		c[id]++
	}
	return c
}

// mailFiles is every mail file of a backup in memory, with a hash.
func (m *model) memMail() map[string][32]byte {
	out := map[string][32]byte{}
	if m.mem == nil {
		return out
	}
	for _, k := range m.mem.keys(func(k string) bool { return !strings.HasPrefix(k, foldKey(stateDir)+"/") }) {
		if isTemp(path.Base(k)) {
			continue // half a file from a run that was killed: the next run removes it
		}
		out[k] = sha256.Sum256(m.mem.data(k))
	}
	return out
}

// noteServer remembers how many copies of each message the servers have.
func (m *model) noteServer() {
	for _, s := range m.stores {
		for folder, ids := range s.ids(m.format) {
			for id, c := range counts(ids) {
				k := mostKey{s.name, folder, id}
				m.most[k] = max(m.most[k], c)
			}
		}
	}
}

// run makes one backup run and checks it. setup changes the options and
// the stores for this run (faults); it returns what undoes it.
func (m *model) run(what string, full bool, ctx context.Context, setup func(o *Options)) {
	m.t.Helper()
	m.noteServer()
	files := m.memMail()
	before := m.contents()
	o := m.opts(full)
	// The rules of the run's total hold in every run. Every third run
	// does not use the lists of the count pass.
	tot := &totalCheck{}
	o.Progress = tot.event
	if m.runs++; m.runs%3 == 0 {
		o.keepLists = -1
	}
	if setup != nil {
		setup(&o)
	}
	res, err := Run(ctx, o)
	if bad := tot.end(); bad != "" {
		m.fail("%s: the total of the run: %s", what, bad)
	}
	for _, s := range m.stores {
		// Every store that was made is closed, also one that connected
		// a second time (an old count).
		if s.connects != s.closes {
			m.fail("%s: store %s: %d connects, %d closes", what, s.name, s.connects, s.closes)
		}
	}
	for _, s := range m.stores {
		s.onFetch, s.onOpen, s.errConnect, s.errFolders = nil, nil, nil, nil
	}
	if m.mem != nil {
		m.mem.revive()
		if len(m.mem.faults) > 0 {
			m.fail("%s: the backup broke a rule of the file system:\n   %s", what, strings.Join(m.mem.faults, "\n   "))
		}
	}
	ok := err == nil && res != nil && len(res.Problems) == 0
	m.logf("%s: ok=%v err=%v %s", what, ok, err, resText(res))

	// grows: no mail file went away or changed.
	now := m.memMail()
	for k, sum := range files {
		if got, there := now[k]; !there || got != sum {
			m.fail("%s: the mail file %s went away or changed", what, k)
		}
	}
	after := m.contents()
	if full && ok {
		defer func() { m.boxHurt = false }()
	}
	for acct, folders := range before {
		for folder, ids := range folders {
			// A folder is not in the list when its state or its mailbox
			// cannot be read (the test damaged it, or the run was killed).
			if got, known := after[acct][folder]; known && !contains(got, ids) && !m.boxHurt {
				m.fail("%s: %s/%q lost copies:\n before %v\n after  %v", what, acct, folder, ids, after[acct][folder])
			}
		}
	}
	// no doubles.
	if m.clean {
		for _, s := range m.stores {
			for folder, ids := range after[s.name] {
				for id, c := range counts(ids) {
					if most := m.mostOf(s.name, folder, id); c > most {
						m.fail("%s: %s/%q has %d copies of %s, the server had %d at most", what, s.name, folder, c, id, most)
					}
				}
			}
		}
	}
	if !ok {
		return
	}
	// complete.
	if full {
		m.damaged = false
	}
	if !m.damaged {
		for _, s := range m.stores {
			for folder, ids := range s.ids(m.format) {
				if !contains(after[s.name][strings.ToValidUTF8(folder, badRune)], ids) && !m.sameText(s, folder, after[s.name]) {
					m.fail("%s: %s/%q: the backup lacks mail\n server %v\n backup %v", what, s.name, folder, ids, after[s.name][strings.ToValidUTF8(folder, badRune)])
				}
			}
		}
	}
	// verified.
	if !m.damaged && !m.noVerify && !(m.stateHurt && m.folderGone) {
		c, err := Verify(context.Background(), m.opts(false))
		if err != nil || !c.OK() {
			m.fail("%s: verify: %+v %v", what, c, err)
		}
	}
	// settled.
	names := m.memMail()
	res2, err := Run(context.Background(), m.opts(false))
	if err != nil || len(res2.Problems) > 0 || res2.New != 0 {
		m.fail("%s: a second run: err=%v %s", what, err, resText(res2))
	}
	if m.mem != nil {
		if len(m.mem.faults) > 0 {
			m.fail("%s: second run: %s", what, strings.Join(m.mem.faults, "; "))
		}
		if got := m.memMail(); len(got) != len(names) {
			m.fail("%s: a second run made %d files", what, len(got)-len(names))
		}
	}
}

// sameText: two folder names that are one name once the bytes that are no
// UTF-8 are replaced share a state file name only by accident; the model
// has one such pair at most and skips it.
func (m *model) sameText(s *fakeStore, folder string, _ map[string][]string) bool {
	want := strings.ToValidUTF8(folder, badRune)
	n := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.folders {
		if strings.ToValidUTF8(name, badRune) == want {
			n++
		}
	}
	return n > 1
}

func (m *model) mostOf(acct, folder, id string) int {
	most := 0
	s := m.store(acct)
	if s == nil {
		return 0
	}
	// The backup knows a folder by its name as text.
	for k, c := range m.most {
		if k.acct == acct && strings.ToValidUTF8(k.folder, badRune) == folder && k.id == id {
			most += c
		}
	}
	return most
}

func (m *model) store(name string) *fakeStore {
	for _, s := range m.stores {
		if s.name == name {
			return s
		}
	}
	return nil
}

func resText(res *Result) string {
	if res == nil {
		return "no result"
	}
	p := ""
	if len(res.Problems) > 0 {
		p = " problems: " + strings.Join(res.Problems[:min(3, len(res.Problems))], "; ")
	}
	return fmt.Sprintf("new=%d messages=%d folders=%d errors=%d%s", res.New, res.Messages, res.Folders, res.Errors, p)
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

func (m *model) pickStore(r *byteReader) *fakeStore { return m.stores[int(r.next())%len(m.stores)] }

func (m *model) pickFolder(r *byteReader) string {
	// Plain names more often than hostile ones.
	b := int(r.next())
	if b < 128 {
		return modelFolders[b%6]
	}
	return modelFolders[b%len(modelFolders)]
}

// existing picks a folder of s that has mail.
func (m *model) existing(s *fakeStore, r *byteReader) (*fakeFolder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for name, f := range s.folders {
		if len(f.msgs) > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, false
	}
	sort.Strings(names)
	return s.folders[names[int(r.next())%len(names)]], true
}

func (m *model) newBody(r *byteReader) string {
	b := int(r.next())
	if b < 64 && len(m.bodies) > 0 {
		return m.bodies[b%len(m.bodies)]
	}
	m.n++
	body := msgText(m.n, "model "+strconv.Itoa(m.n))
	if b%7 == 0 {
		body = strings.ReplaceAll(body, "\r\n", "\n")
	}
	if b%11 == 0 {
		body += "From here\n>From there\n"
	}
	if b%13 == 0 {
		body = ""
	}
	m.bodies = append(m.bodies, body)
	return body
}

// stateFiles lists the state files of the backup.
func (m *model) stateFiles() []string {
	if m.mem != nil {
		return m.mem.keys(func(k string) bool { return strings.HasPrefix(k, foldKey(stateDir)+"/") })
	}
	if _, err := os.Stat(m.dir); err != nil {
		return nil
	}
	var out []string
	for name := range tree(m.t, m.dir) {
		if strings.HasPrefix(name, stateDir+"/") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (m *model) mailFileList() []string {
	if m.mem != nil {
		return m.mem.keys(func(k string) bool { return !strings.HasPrefix(k, foldKey(stateDir)+"/") })
	}
	if _, err := os.Stat(m.dir); err != nil {
		return nil
	}
	return mailFiles(m.t, m.dir)
}

func (m *model) read(name string) []byte {
	if m.mem != nil {
		return m.mem.data(name)
	}
	data, _ := os.ReadFile(filepath.Join(m.dir, filepath.FromSlash(name)))
	return data
}

func (m *model) write(name string, data []byte) {
	if m.mem != nil {
		m.mem.setData(name, data)
		return
	}
	_ = os.WriteFile(filepath.Join(m.dir, filepath.FromSlash(name)), data, 0o600)
}

func (m *model) remove(name string) {
	if m.mem != nil {
		m.mem.delete(name)
		return
	}
	_ = os.Remove(filepath.Join(m.dir, filepath.FromSlash(name)))
}

// step does one random thing.
func (m *model) step(r *byteReader) {
	op := r.next() % 32
	switch op {
	case 0, 1, 2, 3, 4:
		s, f := m.pickStore(r), m.pickFolder(r)
		body := m.newBody(r)
		fl := []mail.Flag{}
		if b := r.next(); b&1 != 0 {
			fl = append(fl, mail.FlagSeen)
		} else if b&2 != 0 {
			fl = append(fl, mail.FlagDeleted, mail.FlagFlagged)
		}
		uid := s.add(f, body, fl...)
		m.logf("add %s/%q uid %d (%d bytes)", s.name, f, uid, len(body))
	case 5:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			raw := string(f.msgs[int(r.next())%len(f.msgs)].raw)
			uid := s.add(f.name, raw)
			m.logf("add the same message again: %s/%q uid %d", s.name, f.name, uid)
		}
	case 6:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			raw := string(f.msgs[int(r.next())%len(f.msgs)].raw)
			to := m.pickFolder(r)
			s.add(to, raw)
			m.logf("copy a message: %s/%q -> %q", s.name, f.name, to)
		}
	case 7, 8:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			uid := f.msgs[int(r.next())%len(f.msgs)].uid
			s.remove(f.name, uid)
			m.logf("remove %s/%q uid %d", s.name, f.name, uid)
		}
	case 9:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			s.renumber(f.name)
			m.logf("new UIDs: %s/%q", s.name, f.name)
		}
	case 10:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			s.mu.Lock()
			if f.uv == 0 {
				s.lastUV++
				f.uv = s.lastUV
			} else {
				f.uv = 0
			}
			s.mu.Unlock()
			m.logf("UIDVALIDITY of %s/%q is %d now", s.name, f.name, f.uv)
		}
	case 11:
		s := m.pickStore(r)
		if f, ok := m.existing(s, r); ok {
			s.deleteFolder(f.name)
			m.folderGone = true
			m.logf("delete the folder %s/%q", s.name, f.name)
		}
	case 12:
		s, name := m.pickStore(r), m.pickFolder(r)
		f := s.folder(name)
		s.mu.Lock()
		switch r.next() % 4 {
		case 0:
			f.delim = "."
		case 1:
			f.delim = ""
		case 2:
			f.noSelect = len(f.msgs) == 0
			m.folderGone = m.folderGone || f.noSelect
		}
		s.mu.Unlock()
		m.logf("folder %s/%q: delim %q, noselect %v", s.name, name, f.delim, f.noSelect)
	case 13, 14, 15, 16:
		m.run("run", false, context.Background(), nil)
	case 17:
		m.run("full run", true, context.Background(), nil)
	case 18:
		// One fetch fails.
		k := int(r.next()%8) + 1
		m.run(fmt.Sprintf("run, fetch %d fails", k), false, context.Background(), func(*Options) {
			for _, s := range m.stores {
				s.onFetch = func(n int, _ string, _ mail.UID) error {
					if n == s.fetches0+k {
						return errors.New("server error")
					}
					return nil
				}
				s.fetches0 = s.fetches
			}
		})
	case 19:
		// The server goes away: every fetch fails from the k-th on.
		k := int(r.next()%8) + 1
		m.run(fmt.Sprintf("run, the server is gone at fetch %d", k), false, context.Background(), func(*Options) {
			for _, s := range m.stores {
				s.fetches0 = s.fetches
				s.onFetch = func(n int, _ string, _ mail.UID) error {
					if n >= s.fetches0+k {
						return errors.New("connection lost")
					}
					return nil
				}
			}
		})
	case 20:
		// The user stops the backup.
		k := int(r.next()%8) + 1
		ctx, cancel := context.WithCancel(context.Background())
		m.run(fmt.Sprintf("run, stopped at fetch %d", k), r.next()%4 == 0, ctx, func(*Options) {
			total := 0
			for _, s := range m.stores {
				s.onFetch = func(int, string, mail.UID) error {
					total++
					if total >= k {
						cancel()
					}
					return nil
				}
			}
		})
		cancel()
	case 21:
		s := m.pickStore(r)
		which := r.next() % 3
		m.run(fmt.Sprintf("run, %s fails (%d)", s.name, which), false, context.Background(), func(*Options) {
			switch which {
			case 0:
				s.errConnect = errors.New("no route to host")
			case 1:
				s.errFolders = errors.New("LIST failed")
			default:
				n := 0
				s.onOpen = func(string) error {
					if n++; n%2 == 1 {
						return errors.New("SELECT failed")
					}
					return nil
				}
			}
		})
	case 22, 23:
		if m.mem == nil {
			return
		}
		// A file operation fails (disk full), or the program is killed.
		k := int(r.next()) + int(r.next()%4)*256 + 1
		kill := op == 23
		m.run(fmt.Sprintf("run, file operation %d fails (kill=%v)", k, kill), r.next()%4 == 0, context.Background(), func(*Options) {
			m.mem.mu.Lock()
			defer m.mem.mu.Unlock()
			m.mem.ops = 0
			if kill {
				m.mem.dieAt = k
			} else {
				m.mem.failAt = k
			}
		})
	case 24:
		if m.mem != nil {
			m.mem.noLinks = !m.mem.noLinks
			m.logf("file system without links: %v", m.mem.noLinks)
		}
	case 25, 26, 27:
		// Damage to the state: a file is gone, cut, or has a wrong byte.
		files := m.stateFiles()
		if len(files) == 0 {
			return
		}
		name := files[int(r.next())%len(files)]
		data := m.read(name)
		m.clean, m.stateHurt = false, true
		switch {
		case op == 25:
			m.remove(name)
			m.logf("state file %s removed", name)
		case op == 26 && len(data) > 0:
			m.write(name, data[:int(r.next())*len(data)/256])
			m.logf("state file %s cut", name)
		case len(data) > 0:
			i := (int(r.next())<<8 | int(r.next())) % len(data)
			data[i] ^= 1 << (r.next() % 8)
			m.write(name, data)
			m.logf("state file %s: byte %d changed", name, i)
		}
	case 28:
		// All state is gone.
		for _, name := range m.stateFiles() {
			m.remove(name)
		}
		m.clean, m.stateHurt = false, true
		m.logf("all state removed")
	case 29, 30:
		// Damage to the mail: a file is gone, or its content changed.
		files := m.mailFileList()
		if len(files) == 0 {
			return
		}
		name := files[int(r.next())%len(files)]
		m.clean, m.noVerify = false, true
		if op == 29 {
			m.remove(name)
			m.logf("mail file %s removed", name)
			// eml: every run sees it. The other formats: a full run.
			if m.format != FormatEML {
				m.damaged = true
			}
			return
		}
		data := m.read(name)
		if len(data) == 0 {
			return
		}
		data = data[:len(data)-int(r.next())%len(data)-1]
		m.write(name, append(data, "X"...))
		m.damaged, m.boxHurt = true, m.format != FormatEML
		m.logf("mail file %s changed", name)
	case 31:
		if _, err := os.Stat(filepath.Join(m.dir, stateDir)); err != nil {
			return
		}
		c, err := Verify(context.Background(), m.opts(false))
		if err != nil {
			// The test removed or damaged the format file.
			m.logf("verify: %v", err)
			return
		}
		m.logf("verify: ok=%v copies=%d missing=%d changed=%d extra=%d", c.OK(), c.Copies, c.Missing, c.Changed, c.Extra)
	}
}

func runModel(t testing.TB, format string, mem bool, ops []byte) {
	m := newModel(t, format, mem)
	r := &byteReader{b: ops}
	for steps := 0; !r.done() && steps < 300; steps++ {
		m.step(r)
	}
	// At the end the backup must be made whole by one full run.
	m.run("last full run", true, context.Background(), nil)
}

// FuzzModel: random steps, the backup in memory, eml format.
func FuzzModel(f *testing.F) {
	for _, seed := range modelSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 2000 {
			return
		}
		runModel(t, FormatEML, true, ops)
	})
}

// FuzzModelDisk: the same on a real disk, in every format.
func FuzzModelDisk(f *testing.F) {
	for i, seed := range modelSeeds {
		f.Add(byte(i), seed)
	}
	f.Fuzz(func(t *testing.T, which byte, ops []byte) {
		if len(ops) > 400 {
			return
		}
		formats := Formats()
		runModel(t, formats[int(which)%len(formats)], false, ops)
	})
}

var modelSeeds = [][]byte{
	{0, 0, 0, 200, 0, 13, 0, 1, 1, 201, 1, 13},
	{0, 0, 0, 200, 0, 5, 0, 0, 0, 13, 9, 0, 0, 13, 7, 0, 0, 0, 13},
	{0, 0, 130, 200, 0, 1, 1, 140, 201, 0, 2, 2, 150, 202, 0, 13, 28, 13, 17},
	{0, 0, 0, 200, 0, 0, 0, 0, 201, 0, 0, 0, 0, 202, 0, 23, 5, 0, 0, 13, 23, 9, 0, 0, 13},
	{0, 0, 0, 200, 0, 22, 3, 0, 0, 22, 7, 0, 1, 13, 24, 0, 0, 1, 203, 0, 13},
	{0, 0, 0, 200, 0, 13, 30, 0, 3, 13, 17, 29, 0, 13, 31},
	{0, 0, 0, 200, 0, 18, 1, 19, 1, 20, 1, 0, 21, 0, 0, 21, 0, 1, 21, 0, 2, 13},
	{0, 0, 0, 200, 0, 10, 0, 0, 13, 0, 0, 0, 201, 0, 13, 10, 0, 0, 13},
	{12, 0, 130, 0, 12, 0, 131, 1, 0, 0, 132, 200, 0, 0, 0, 133, 201, 0, 13, 11, 0, 0, 13, 6, 0, 0, 0, 140, 13},
	{0, 0, 0, 200, 0, 13, 25, 0, 13, 26, 1, 100, 13, 27, 2, 0, 9, 3, 13},
}

// TestModel runs the seeds and random steps in every format.
func TestModel(t *testing.T) {
	steps := 60
	if testing.Short() {
		steps = 20
	}
	rounds := 1
	if long() {
		rounds = 3
	}
	if n, _ := strconv.Atoi(os.Getenv("NEOPINE_BACKUP_MODEL_ROUNDS")); n > 0 {
		rounds = n
	}
	seed := int64(1)
	if n, _ := strconv.ParseInt(os.Getenv("NEOPINE_BACKUP_MODEL_SEED"), 10, 64); n != 0 {
		seed = n
	}
	t.Run("memory", func(t *testing.T) {
		for _, ops := range modelSeeds {
			runModel(t, FormatEML, true, ops)
		}
		rng := rand.New(rand.NewSource(seed))
		for i := 0; i < 40*rounds; i++ {
			ops := make([]byte, 6*steps)
			rng.Read(ops)
			runModel(t, FormatEML, true, ops)
		}
	})
	allFormats(t, func(t *testing.T, format string) {
		for i, ops := range modelSeeds {
			// The plain run: each seed in 3 of the 10 formats.
			if !long() && (i+len(format))%3 != 0 {
				continue
			}
			runModel(t, format, false, ops)
		}
		rng := rand.New(rand.NewSource(seed))
		for i := 0; i < rounds; i++ {
			ops := make([]byte, 3*steps)
			rng.Read(ops)
			runModel(t, format, false, ops)
		}
	})
}
