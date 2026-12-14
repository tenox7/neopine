package ui

import (
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// wentOffline is a store whose cache took over during the session.
type wentOffline struct{ mail.Store }

func (wentOffline) Offline() bool { return true }

// A store that goes offline during the session is reconnected at the next
// check (it stayed offline until NeoPine was started again).
func TestOfflineStoreReconnects(t *testing.T) {
	ta := newTestApp(t, "")
	ta.ac.Store = wentOffline{ta.ac.Store}
	ta.msg(checkTickMsg{})
	if !strings.Contains(ta.a.status, "back online") {
		t.Fatalf("status %q: no reconnect", ta.a.status)
	}
}
