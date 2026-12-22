// Package local is the store for local mail as Pine and Alpine read it:
// the system mailbox (/var/mail/USER or $MAIL) as INBOX, and a folder
// collection (~/mail) whose files and directories are folders. Each
// folder can be in any format a format package registered: mbox, MMDF,
// MBX, Tenex, MTX, MH, MX, MIX, maildir.
package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	backend.RegisterStore("local", New)
}

// Delim separates folder levels: they are directories.
const Delim = "/"

// SyncDelay: changes held in memory (mbox flags) are written this long
// after the last one, and when NeoPine quits.
var SyncDelay = 3 * time.Second

// pollEvery is how often Watch looks at the mailbox for new mail.
var pollEvery = 3 * time.Second

// Store is a set of local mailboxes.
type Store struct {
	acct     *config.Account
	inbox    string // the system mailbox
	root     string // the folder collection
	format   string // format of new folders
	tempDir  string
	validity uint32
	debug    func(string, ...any)

	mu    sync.Mutex
	boxes map[string]*box // folder name -> open mailbox
}

type box struct {
	name    string
	path    string
	format  Format
	mb      Mailbox
	msgs    []Msg
	index   map[mail.UID]int // UID -> place in msgs
	next    mail.UID         // one more than the highest UID seen
	timer   *time.Timer
	syncErr error // from a background Sync, told at the next change
}

var _ mail.Store = (*Store)(nil)
var _ mail.Watcher = (*Store)(nil)
var _ mail.FolderSizer = (*Store)(nil)

// New makes the store of a local account.
func New(acct *config.Account, env backend.Env) (mail.Store, error) {
	s := &Store{
		acct:     acct,
		inbox:    config.Expand(acct.InboxPath),
		root:     config.Expand(acct.Path),
		format:   strings.ToLower(acct.FolderFormat),
		tempDir:  filepath.Join(config.CacheDir(), "local"),
		validity: uint32(time.Now().Unix()),
		debug:    env.Debug,
		boxes:    map[string]*box{},
	}
	if s.inbox == "" {
		s.inbox = SystemMailbox()
	}
	if s.root == "" {
		s.root = config.Expand("~/mail")
	}
	if s.format == "" {
		s.format = "mbox"
	}
	if Lookup(s.format) == nil {
		return nil, fmt.Errorf("account %q: unknown folder_format %q (have %v)", acct.Name, s.format, Formats())
	}
	return s, nil
}

// SystemMailbox is the user's system mailbox: $MAIL, else
// /var/mail/USER or /var/spool/mail/USER.
func SystemMailbox() string {
	if m := os.Getenv("MAIL"); m != "" {
		return m
	}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if runtime.GOOS == "windows" {
		return config.Expand("~/mail/INBOX")
	}
	for _, d := range []string{"/var/mail", "/var/spool/mail"} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return filepath.Join(d, name)
		}
	}
	return filepath.Join("/var/mail", name)
}

func (s *Store) debugf(format string, args ...any) {
	if s.debug != nil {
		s.debug(format, args...)
	}
}

// Connect makes the folder collection when missing.
func (s *Store) Connect(context.Context) error {
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return err
	}
	return nil
}

// Close writes what waits in memory and closes every mailbox.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for name, b := range s.boxes {
		if err := s.closeBox(b); err != nil && first == nil {
			first = fmt.Errorf("%s: %w", name, err)
		}
		delete(s.boxes, name)
	}
	return first
}

func (s *Store) closeBox(b *box) error {
	if b.timer != nil {
		b.timer.Stop()
	}
	err := b.mb.Close()
	if err == nil {
		err = b.syncErr
	}
	return err
}

// isInbox tells whether a folder name means the system mailbox.
func isInbox(name string) bool { return strings.EqualFold(name, "INBOX") }

// path maps a folder name to its file: INBOX is the system mailbox, a
// name that starts with / or ~ is that path (Pine lets you open any
// file), and the rest is inside the folder collection.
func (s *Store) path(name string) (string, error) {
	switch {
	case isInbox(name):
		return s.inbox, nil
	case strings.HasPrefix(name, "/"), name == "~", strings.HasPrefix(name, "~/"):
		return filepath.Clean(config.ExpandHome(name)), nil
	case name == "" || strings.Contains(name, "\\"):
		return "", fmt.Errorf("bad folder name %q", name)
	}
	for _, part := range strings.Split(name, Delim) {
		if part == "" || part == "." || part == ".." || hidden(part) {
			return "", fmt.Errorf("bad folder name %q", name)
		}
	}
	return filepath.Join(s.root, filepath.FromSlash(name)), nil
}

// inRoot tells whether path p is inside the folder collection. A folder
// named by its path (/ or ~) may be anywhere: it may be opened and
// written, but not renamed or deleted.
func (s *Store) inRoot(p string) bool {
	root, err := filepath.Abs(s.root)
	if err != nil {
		return false
	}
	p, err = filepath.Abs(p)
	return err == nil && strings.HasPrefix(p, root+string(filepath.Separator))
}

// open returns the open mailbox of a folder, opening it when needed.
func (s *Store) open(name string) (*box, error) {
	if isInbox(name) {
		name = "INBOX"
	}
	if b := s.boxes[name]; b != nil {
		if _, err := os.Stat(b.path); err == nil || isInbox(name) {
			return b, nil
		}
		_ = s.closeBox(b) // deleted or renamed by another program
		delete(s.boxes, name)
	}
	p, err := s.path(name)
	if err != nil {
		return nil, err
	}
	opt := Options{TempDir: s.tempDir}
	f, err := Detect(p)
	switch {
	case errors.Is(err, fs.ErrNotExist) && name == "INBOX":
		// No mail yet: the spool file comes with the first mail.
		f, opt.Missing = Lookup("mbox"), true
		if f == nil {
			return nil, fmt.Errorf("INBOX: no mbox format built in")
		}
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%s: %w", name, mail.ErrNoFolder)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", name, err)
	case f == nil:
		return nil, fmt.Errorf("%s: a directory of folders, not a folder", name)
	}
	if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Size() == 0 && name != "INBOX" {
		// An empty file is in the default format, as in Pine: a new
		// Tenex or MTX folder is an empty file too. Not INBOX: the mail
		// server writes the spool, in mbox.
		if d := Lookup(s.format); d != nil && !d.Dir() {
			f = d
		}
	}
	mb, err := f.Open(p, opt)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	b := &box{name: name, path: p, format: f, mb: mb, next: 1}
	s.boxes[name] = b
	return b, nil
}

// scan rereads a mailbox and keeps its message list.
func (s *Store) scan(b *box) error {
	msgs, err := b.mb.Scan()
	if err != nil {
		return err
	}
	b.setMsgs(msgs)
	return nil
}

func (b *box) setMsgs(msgs []Msg) {
	b.msgs = msgs
	b.index = make(map[mail.UID]int, len(msgs))
	for i, m := range msgs {
		b.index[m.UID] = i
		if m.UID >= b.next {
			b.next = m.UID + 1
		}
	}
}

func (b *box) find(uid mail.UID) (Msg, bool) {
	i, ok := b.index[uid]
	if !ok {
		return Msg{}, false
	}
	return b.msgs[i], true
}

// changed is called after a change that may wait in memory: Sync runs
// a little later, so a run of changes is one write.
func (s *Store) changed(b *box) error {
	err := b.syncErr
	b.syncErr = nil
	if b.timer != nil {
		b.timer.Stop()
	}
	b.timer = time.AfterFunc(SyncDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.boxes[b.name] != b {
			return
		}
		if err := b.mb.Sync(); err != nil {
			s.debugf("sync %s: %v", b.name, err)
			b.syncErr = err
		}
	})
	return err
}

// syncNow writes the changes of a mailbox at once.
func (s *Store) syncNow(b *box) error {
	if b.timer != nil {
		b.timer.Stop()
	}
	err := b.mb.Sync()
	if err == nil {
		err, b.syncErr = b.syncErr, nil
	}
	return err
}

// --- folders ---

// role guesses a folder's use from its name, with Pine's names.
func role(name string) mail.Role {
	if isInbox(name) {
		return mail.RoleInbox
	}
	leaf := name[strings.LastIndex(name, Delim)+1:]
	switch strings.ToLower(leaf) {
	case "sent", "sent-mail", "sent mail", "sent items", "sent messages":
		return mail.RoleSent
	case "drafts", "draft", "postponed-msgs":
		return mail.RoleDrafts
	case "trash", "deleted items", "deleted messages":
		return mail.RoleTrash
	case "junk", "spam":
		return mail.RoleJunk
	case "archive", "archives":
		return mail.RoleArchive
	}
	return mail.RoleNone
}

// folderInfo describes a folder; the counts only when it is open.
func (s *Store) folderInfo(name string) mail.Folder {
	f := mail.Folder{Name: name, Delim: Delim, Role: role(name), Messages: -1, Unseen: -1}
	for r, cfg := range map[mail.Role]string{
		mail.RoleSent: s.acct.Sent, mail.RoleDrafts: s.acct.Drafts, mail.RoleTrash: s.acct.Trash,
		mail.RoleArchive: s.acct.Archive, mail.RoleJunk: s.acct.Junk,
	} {
		if cfg != "" && cfg == name {
			f.Role, f.RoleSure = r, true
		}
	}
	if b := s.boxes[name]; b != nil && b.msgs != nil {
		f.Messages, f.Unseen = counts(b.msgs)
		f.UIDNext = uint32(b.next)
	}
	return f
}

func counts(msgs []Msg) (n, unseen int) {
	for _, m := range msgs {
		if !m.Flags.Has(mail.FlagSeen) {
			unseen++
		}
	}
	return len(msgs), unseen
}

// Folders lists INBOX and the folder collection. Counts come later, by
// Status, as reading a big mbox takes time.
func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []mail.Folder{s.folderInfo("INBOX")}
	inbox, _ := filepath.Abs(s.inbox)
	// walk lists dir. Inside a mailbox directory (in != nil) the files
	// are messages: only its subdirectories can be folders.
	var walk func(dir, prefix string, depth int, in Format)
	walk = func(dir, prefix string, depth int, in Format) {
		if depth > 16 {
			return // a symlink loop
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		for _, e := range ents {
			n := e.Name()
			if hidden(n) || strings.HasSuffix(n, ".lock") || skipChild(in, n) {
				continue
			}
			p := filepath.Join(dir, n)
			if abs, _ := filepath.Abs(p); abs == inbox {
				continue // listed as INBOX
			}
			fi, err := os.Stat(p)
			if err != nil || (in != nil && !fi.IsDir()) {
				continue
			}
			f, err := Detect(p)
			if err != nil {
				continue // not mail
			}
			info := s.folderInfo(prefix + n)
			if fi.IsDir() {
				info.NoSelect = f == nil
				out = append(out, info)
				walk(p, prefix+n+Delim, depth+1, f)
				continue
			}
			out = append(out, info)
		}
	}
	walk(s.root, "", 0, nil)
	return out, nil
}

// QuickSize: the size of a folder is the size of its files.
func (s *Store) QuickSize() bool { return true }

// FolderSize returns the bytes a folder has on the disk: its file, or the
// files of its directory. The folders inside a folder do not count.
func (s *Store) FolderSize(_ context.Context, name string) (int64, error) {
	p, err := s.path(name)
	if err != nil {
		return 0, err
	}
	fi, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist) && isInbox(name):
		return 0, nil // no mail yet: the spool file comes with the first mail
	case errors.Is(err, fs.ErrNotExist):
		return 0, fmt.Errorf("%s: %w", name, mail.ErrNoFolder)
	case err != nil:
		return 0, err
	case fi.Mode().IsRegular():
		return fi.Size(), nil
	case !fi.IsDir():
		return 0, errNotMailbox
	}
	f, err := Detect(p)
	if err != nil {
		return 0, err
	}
	if f == nil {
		return 0, nil // it holds only folders
	}
	n := filesSize(p)
	ents, _ := os.ReadDir(p)
	for _, e := range ents {
		if e.IsDir() && skipChild(f, e.Name()) {
			n += filesSize(filepath.Join(p, e.Name()))
		}
	}
	return n, nil
}

// filesSize adds up the files of one directory, not of those inside it.
func filesSize(dir string) int64 {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var n int64
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			n += fi.Size()
		}
	}
	return n
}

// Status counts the messages of a folder.
func (s *Store) Status(_ context.Context, name string) (mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.open(name)
	if err != nil {
		return mail.Folder{}, err
	}
	if err := s.scan(b); err != nil {
		return mail.Folder{}, err
	}
	return s.folderInfo(b.name), nil
}
