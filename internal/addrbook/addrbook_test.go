package addrbook

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// The tests use files in t.TempDir() only, never ~/.addressbook.

func saveLoad(t *testing.T, path string, es ...*Entry) *Book {
	t.Helper()
	b, _ := Load(path)
	for _, e := range es {
		b.Add(e)
	}
	if err := b.Save(); err != nil {
		t.Fatal(err)
	}
	b2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return b2
}

// A nickname with a leading space was saved as a continuation line: the
// entry merged into the one before. A list member with a comma in its
// quoted name split in two.
func TestSaveLoadKeepsEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "addressbook")
	a := &Entry{Nick: "ann", FullName: "Ann", Addrs: []string{"a@x"}}
	b := &Entry{Nick: " bob", FullName: "Bob", Addrs: []string{"b@x"}}
	l := &Entry{Nick: "team", FullName: "Team", Addrs: []string{`"Doe, J" <j@x>`, "c@x"}}
	got := saveLoad(t, path, a, b, l)
	if len(got.Entries) != 3 || got.Lookup("bob") == nil {
		t.Fatalf("entries %+v", got.Entries)
	}
	if e := got.Lookup("team"); e == nil || !reflect.DeepEqual(e.Addrs, l.Addrs) {
		t.Errorf("list %+v, want %q", e, l.Addrs)
	}
}

// A line over 1 MB stopped NeoPine from starting.
func TestLoadLongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "addressbook")
	long := strings.Repeat("x", 2<<20)
	if err := os.WriteFile(path, []byte("n\tN\tn@x\t\t"+long+"\nm\tM\tm@x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Load(path)
	if err != nil || len(b.Entries) != 2 || b.Lookup("n").Comment != long {
		t.Fatalf("Load: %v, %d entries", err, len(b.Entries))
	}
}

// A backslash in the name was not escaped: the To line did not parse.
func TestAddressEscapes(t *testing.T) {
	e := &Entry{Nick: "x", FullName: `Doe \ "J", Jr.`, Addrs: []string{"j@x"}}
	got, err := mail.ParseList(e.Address())
	if err != nil || len(got) != 1 || got[0].Email != "j@x" || got[0].Name != `Jr. Doe \ "J"` {
		t.Errorf("Address %q: %q, %v", e.Address(), got, err)
	}
}

// Save replaced a symlinked ~/.addressbook (dotfiles) with a file.
func TestSaveKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "addressbook")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "addressbook")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	saveLoad(t, link, &Entry{Nick: "a", Addrs: []string{"a@x"}})
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink is gone: %v", err)
	}
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), "a@x") {
		t.Errorf("the real file was not written: %q", data)
	}
}
