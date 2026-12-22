package demo

import (
	"context"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// TestFolderSize: the size of a folder is the sum of its messages.
func TestFolderSize(t *testing.T) {
	ctx := context.Background()
	s := New("you@neopine.example")
	var fs mail.FolderSizer = s
	if !fs.QuickSize() {
		t.Fatal("no quick sizes")
	}
	list, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		st, err := s.Open(ctx, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		var want int64
		for _, u := range st.UIDs {
			m, err := s.Fetch(ctx, f.Name, u)
			if err != nil {
				t.Fatal(err)
			}
			want += int64(len(m.Raw))
		}
		if n, err := fs.FolderSize(ctx, f.Name); err != nil || n != want {
			t.Errorf("%s: %d %v, want %d", f.Name, n, err, want)
		}
	}
	if _, err := fs.FolderSize(ctx, "NoSuch"); err == nil {
		t.Error("a folder that is not there has a size")
	}
}
