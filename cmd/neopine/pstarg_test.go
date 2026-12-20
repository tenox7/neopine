package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Arguments that name an Outlook data file are files; the rest are
// addresses to write to.
func TestOutlookFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"old.pst", "Other.OST", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Mkdir(filepath.Join(dir, "folder.pst"), 0o755)
	t.Chdir(dir)
	files, rest := outlookFiles([]string{"old.pst", filepath.Join(dir, "Other.OST"), "notes.txt", "folder.pst", "missing.pst", "ann@example.org"})
	for i, f := range files {
		if !filepath.IsAbs(f) {
			t.Errorf("%q is not a full path", f)
		}
		files[i] = filepath.Base(f)
	}
	if got := strings.Join(files, " "); got != "old.pst Other.OST" {
		t.Errorf("files: %s", got)
	}
	if got := strings.Join(rest, " "); got != "notes.txt folder.pst missing.pst ann@example.org" {
		t.Errorf("the rest: %s", got)
	}
}
