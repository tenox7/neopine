package ui

import (
	"slices"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// A folder name typed in another case is the folder that is there.
func TestFolderNameCase(t *testing.T) {
	ac := &Account{Folders: []mail.Folder{
		{Name: "INBOX"}, {Name: "Archive"}, {Name: "Lists/Go"},
		{Name: "work"}, {Name: "Work"}, {Name: "Top", NoSelect: true},
	}}
	for typed, want := range map[string]string{
		"archive": "Archive", "ARCHIVE": "Archive", "Archive": "Archive",
		"inbox": "INBOX", "lists/go": "Lists/Go",
		"work": "work", "Work": "Work", "WORK": "WORK", // two folders: as typed
		"top": "top", // not a folder for mail
		"New": "New", "": "",
	} {
		if got := ac.folderName(typed); got != want {
			t.Errorf("folderName(%q) = %q, want %q", typed, got, want)
		}
	}
}

// Tab completes a name in any case and gives the field the folder's case.
func TestCompleteFolderCase(t *testing.T) {
	ac := &Account{Folders: []mail.Folder{
		{Name: "INBOX"}, {Name: "Archive"}, {Name: "Lists/Go"}, {Name: "Lists/Golang"},
		{Name: "Żółw"}, {Name: "Żółty"}, {Name: "Top", NoSelect: true},
		{Name: "work"}, {Name: "Work"},
	}}
	for typed, want := range map[string]string{
		"arch": "Archive", "ARCH": "Archive", "archive": "Archive", "Archive": "Archive",
		"in": "INBOX", "lists/": "Lists/Go", "LISTS/GOL": "Lists/Golang",
		"żół": "Żół", "żółw": "Żółw",
		"work": "work", "Work": "Work", // a whole name stays
		"to": "to", "x": "x", "": "",
	} {
		e := NewLineEdit(typed)
		completeFolder(ac, e)
		if got := e.Value(); got != want {
			t.Errorf("Tab on %q gave %q, want %q", typed, got, want)
		}
	}
}

// V with "archive" moves to Archive: no second folder is made. G opens it.
func TestMoveFolderCase(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	names := func() []string {
		fs, err := ta.ac.Store.Folders(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range fs {
			out = append(out, f.Name)
		}
		slices.Sort(out)
		return out
	}
	before, archive := names(), len(ta.uids("Archive"))
	ta.key("home")
	uid := ta.cur()
	ta.key("v")
	ta.typeText("archive")
	if slices.Contains(ta.uids("INBOX"), uid) || len(ta.uids("Archive")) != archive+1 {
		t.Fatalf("V archive: INBOX has it %v, Archive %d, want %d", slices.Contains(ta.uids("INBOX"), uid), len(ta.uids("Archive")), archive+1)
	}
	if after := names(); !slices.Equal(before, after) {
		t.Fatalf("folders changed: %q, was %q", after, before)
	}
	// Tab in the question gives the folder's own case.
	ta.key("v")
	for _, k := range []string{"a", "r", "c", "tab"} {
		ta.key(k)
	}
	if got := a.prompt.Input.Value(); got != "Archive" {
		t.Fatalf("Tab gave %q", got)
	}
	ta.key("esc")
	// The folder the message is in, in another case: refused as before.
	ta.key("v")
	ta.typeText("inbox")
	if !a.statusErr || !slices.Equal(before, names()) {
		t.Fatalf("V inbox: status %q, folders %q", a.status, names())
	}
	// G opens the folder.
	ta.key("g")
	ta.typeText("ARCHIVE")
	if a.folder == nil || a.folder.name != "Archive" {
		t.Fatalf("G ARCHIVE opened %v", a.folder)
	}
	// A new name still makes a folder, as it is typed.
	ta.key("g")
	ta.typeText("inbox")
	if a.folder.name != "INBOX" {
		t.Fatalf("G inbox opened %q", a.folder.name)
	}
	ta.key("home")
	ta.key("v")
	ta.typeText("Receipts")
	if !slices.Contains(names(), "Receipts") {
		t.Fatalf("no new folder: %q", names())
	}
}
