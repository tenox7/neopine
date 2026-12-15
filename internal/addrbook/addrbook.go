// Package addrbook reads and writes address books in Pine/Alpine's format
// (~/.addressbook): one entry per line, tab separated
//
//	nickname  fullname  address  fcc  comments
//
// where address may be a list "(a@x, b@y)". Lines that start with a space
// continue the previous line.
package addrbook

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/tenox7/neopine/internal/mail"
)

// Entry is one address book entry. A list has more than one address.
type Entry struct {
	Nick     string
	FullName string
	Addrs    []string
	Fcc      string
	Comment  string
}

// IsList reports whether the entry is a distribution list.
func (e *Entry) IsList() bool { return len(e.Addrs) > 1 }

// Address formats the entry for a To: line.
func (e *Entry) Address() string {
	if e.IsList() {
		return strings.Join(e.Addrs, ", ")
	}
	if len(e.Addrs) == 0 {
		return ""
	}
	a := e.Addrs[0]
	// Control characters cannot be in a name, quoted or not.
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, e.FullName)
	if strings.TrimSpace(name) != "" && !strings.Contains(a, "<") {
		// Alpine stores "Last, First"; show it as "First Last".
		if i := strings.Index(name, ", "); i > 0 && !strings.Contains(name[i+2:], ",") {
			name = name[i+2:] + " " + name[:i]
		}
		if strings.ContainsAny(name, `,."@<>()[]:;\`) || strings.Contains(name, "=?") {
			name = mail.QuoteName(name)
		}
		return name + " <" + a + ">"
	}
	return a
}

// Book is an address book file.
type Book struct {
	mu      sync.Mutex
	path    string
	Entries []*Entry
}

// Load reads a book; a missing file is an empty book.
func Load(path string) (*Book, error) {
	b := &Book{path: path}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	// A bufio.Reader, not a Scanner: a long line must not stop NeoPine.
	r := bufio.NewReader(f)
	var rerr error
	for rerr == nil {
		var l string
		l, rerr = r.ReadString('\n')
		if l == "" && rerr != nil {
			break
		}
		l = strings.TrimRight(l, "\r\n")
		if strings.HasPrefix(l, " ") {
			if len(lines) > 0 {
				lines[len(lines)-1] += " " + strings.TrimLeft(l, " ")
				continue
			}
			l = strings.TrimLeft(l, " ") // nothing to continue
		}
		lines = append(lines, l)
	}
	if rerr == io.EOF {
		rerr = nil
	}
	for _, l := range lines {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#DELETED") {
			continue
		}
		f := strings.Split(l, "\t")
		for len(f) < 5 {
			f = append(f, "")
		}
		e := &Entry{Nick: f[0], FullName: f[1], Fcc: f[3], Comment: f[4]}
		addr := strings.TrimSpace(f[2])
		if strings.HasPrefix(addr, "(") && strings.HasSuffix(addr, ")") {
			// SplitList: a comma in a quoted name does not split.
			e.Addrs = mail.SplitList(addr[1 : len(addr)-1])
		} else if addr != "" {
			e.Addrs = []string{addr}
		}
		if len(e.Addrs) == 0 && strings.TrimSpace(e.Nick+e.FullName+e.Fcc+e.Comment) == "" {
			continue // "\t\t( )": nothing, and Save would write a blank line
		}
		b.Entries = append(b.Entries, e)
	}
	b.sort()
	return b, rerr
}

func (b *Book) sort() {
	sort.SliceStable(b.Entries, func(i, j int) bool {
		return strings.ToLower(b.Entries[i].FullName+b.Entries[i].Nick) < strings.ToLower(b.Entries[j].FullName+b.Entries[j].Nick)
	})
}

// Save writes the book back.
func (b *Book) Save() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var sb strings.Builder
	for _, e := range b.Entries {
		addr := ""
		if e.IsList() {
			addr = "(" + strings.Join(e.Addrs, ",") + ")"
		} else if len(e.Addrs) == 1 {
			addr = e.Addrs[0]
		}
		clean := func(s string) string { return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s) }
		// A line that starts with a space continues the line before.
		nick := strings.TrimLeft(clean(e.Nick), " ")
		sb.WriteString(strings.Join([]string{nick, clean(e.FullName), clean(addr), clean(e.Fcc), clean(e.Comment)}, "\t"))
		sb.WriteByte('\n')
	}
	path := b.path
	// A symlink (dotfiles) stays: write the file it points to.
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Path is the file of the book.
func (b *Book) Path() string { return b.path }

// Add adds or replaces an entry by nickname.
func (b *Book) Add(e *Entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, old := range b.Entries {
		if e.Nick != "" && strings.EqualFold(old.Nick, e.Nick) {
			b.Entries[i] = e
			return
		}
	}
	b.Entries = append(b.Entries, e)
	b.sort()
}

// Remove deletes an entry.
func (b *Book) Remove(e *Entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, old := range b.Entries {
		if old == e {
			b.Entries = append(b.Entries[:i], b.Entries[i+1:]...)
			return
		}
	}
}

// Lookup finds an entry by nickname.
func (b *Book) Lookup(nick string) *Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.Entries {
		if strings.EqualFold(e.Nick, nick) {
			return e
		}
	}
	return nil
}

// Complete returns entries whose nickname, name or address starts with or
// contains prefix (nickname matches first).
func (b *Book) Complete(prefix string) []*Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		return nil
	}
	var first, rest []*Entry
	for _, e := range b.Entries {
		switch {
		case strings.HasPrefix(strings.ToLower(e.Nick), p):
			first = append(first, e)
		case strings.Contains(strings.ToLower(e.FullName), p) || strings.Contains(strings.ToLower(strings.Join(e.Addrs, " ")), p):
			rest = append(rest, e)
		}
	}
	return append(first, rest...)
}

// Expand replaces nicknames in a comma separated address list with their
// addresses. Unknown words are left as they are.
func (b *Book) Expand(list string) string {
	var out []string
	for _, part := range mail.SplitList(list) {
		if !strings.ContainsAny(part, "@<") {
			if e := b.Lookup(part); e != nil {
				out = append(out, e.Address())
				continue
			}
		}
		out = append(out, part)
	}
	return strings.Join(out, ", ")
}
