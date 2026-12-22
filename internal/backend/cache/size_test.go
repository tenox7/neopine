package cache

import (
	"context"
	"errors"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

func (f *flaky) FolderSize(ctx context.Context, name string) (int64, error) {
	if err := f.err(); err != nil {
		return 0, err
	}
	return f.Store.FolderSize(ctx, name)
}

// plain is a store with no sizes.
type plain struct{ mail.Store }

// TestFolderSize: the cache gives the sizes of the server store, and
// none when it is offline (it has not every message).
func TestFolderSize(t *testing.T) {
	ctx := context.Background()
	f := newFlaky()
	s := wrap(t, f, t.TempDir())
	warm(t, s)
	want, err := f.Store.FolderSize(ctx, "INBOX")
	if err != nil || want == 0 {
		t.Fatalf("the demo store: %d %v", want, err)
	}
	if !s.QuickSize() {
		t.Fatal("QuickSize is false with a store that has the sizes")
	}
	if n, err := s.FolderSize(ctx, "INBOX"); err != nil || n != want {
		t.Fatalf("FolderSize: %d %v, want %d", n, err, want)
	}
	// The server goes away during the call: the store is offline after it.
	f.down.Store(true)
	if _, err := s.FolderSize(ctx, "INBOX"); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("FolderSize with the server down: %v", err)
	}
	if !s.Offline() || s.QuickSize() {
		t.Fatalf("offline %v, QuickSize %v", s.Offline(), s.QuickSize())
	}
	if _, err := s.FolderSize(ctx, "INBOX"); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("FolderSize offline: %v", err)
	}

	// A store with no sizes.
	p := wrap(t, plain{newFlaky()}, t.TempDir())
	if p.QuickSize() {
		t.Fatal("QuickSize with a store that has no sizes")
	}
	if _, err := p.FolderSize(ctx, "INBOX"); !errors.Is(err, mail.ErrNotSupported) {
		t.Fatalf("FolderSize with a store that has no sizes: %v", err)
	}
}
