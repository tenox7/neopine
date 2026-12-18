package ui

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/backend/storefuzz"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveChaosUI drives the real App on a real IMAP server (the variables
// of TestLive) through a proxy that breaks the connection at random points
// of the commands, with random delete, undelete, expunge, save, answer and
// quit keys in each delete model. The rule after every key: each message of
// the start is still on the server, or DataDir()/removed has a copy.
//
//	NEOPINE_CHAOS_KEYS  keys for each model (default 120)
func TestLiveChaosUI(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	keys := 120
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_CHAOS_KEYS")); err == nil {
		keys = n
	}
	for _, tc := range []struct{ name, general string }{
		{"trash", "delete_model = \"trash\"\nexpunge_on_quit = \"yes\"\nempty_trash_on_quit = \"ask\"\nconfirm_count = 3\n"},
		{"mark", "delete_model = \"mark\"\nexpunge_on_quit = \"ask\"\nconfirm_count = 3\n"},
		{"remove", "delete_model = \"remove\"\nexpunge_on_quit = \"yes\"\nempty_trash_on_quit = \"yes\"\nconfirm_count = 3\n"},
		{"mark-nocopy", "delete_model = \"mark\"\nexpunge_on_quit = \"yes\"\nkeep_removed = false\n"},
		// D and V wait (undo_seconds); the "wait" key ends the wait.
		{"trash-undo", "delete_model = \"trash\"\nundo_seconds = 60\nexpunge_on_quit = \"yes\"\nempty_trash_on_quit = \"ask\"\nconfirm_count = 3\n"},
	} {
		t.Run(tc.name, func(t *testing.T) { liveChaos(t, addr, tc.general, keys) })
	}
}

func liveChaos(t *testing.T, addr, general string, keys int) {
	sandbox(t)
	keyring.MockInit()
	lv := &live{t: t, addr: addr, tls: os.Getenv("NEOPINE_TEST_IMAP_TLS"),
		user: os.Getenv("NEOPINE_TEST_USER"), pass: os.Getenv("NEOPINE_TEST_PASS")}
	if lv.tls == "" {
		lv.tls = "tls"
	}
	lv.other = lv.store("other")
	// D, y in the folder list may delete any folder (Drafts too; the mail
	// has copies). Make the account's folders again at the end.
	if had, err := lv.other.Folders(context.Background()); err == nil {
		t.Cleanup(func() {
			now, err := lv.other.Folders(context.Background())
			if err != nil {
				return
			}
			have := map[string]bool{}
			for _, f := range now {
				have[f.Name] = true
			}
			for _, f := range had {
				if !have[f.Name] && !strings.HasPrefix(f.Name, "nptest-") {
					t.Logf("folder %q was deleted: making it again", f.Name)
					lv.other.CreateFolder(context.Background(), f.Name)
				}
			}
		})
	}
	p, err := storefuzz.NewProxy(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	f := lv.folders(t, 14, 5)
	save := f.src + "-save"
	if err := lv.other.CreateFolder(context.Background(), save); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lv.other.DeleteFolder(context.Background(), save) })
	folders := []string{f.src, f.trash, save}
	start := lv.ids(t, folders)
	keep := !strings.Contains(general, "keep_removed = false")

	seed := rand.Uint64()
	if v, err := strconv.ParseUint(os.Getenv("NEOPINE_CHAOS_SEED"), 10, 64); err == nil {
		seed = v
	}
	rnd := rand.New(rand.NewPCG(seed, seed|1))
	t.Logf("seed %d, %d messages", seed, len(start))
	via := *lv
	via.addr = p.Addr()
	ta := via.app(t, general, f)
	var log []string
	logf := func(format string, args ...any) {
		log = append(log, fmt.Sprintf(format, args...))
		if len(log) > 50 {
			log = log[1:]
		}
	}
	type key struct {
		w int
		k string
	}
	alphabet := []key{{10, "d"}, {5, "u"}, {6, "x"}, {10, "y"}, {6, "n"}, {6, "enter"}, {3, "esc"},
		{5, "down"}, {3, "up"}, {2, "home"}, {4, ":"}, {3, "v"}, {2, "q"}, {2, "tick"}, {3, "wait"}, {1, "<"}, {1, ">"}, {1, "i"}}
	total := 0
	for _, k := range alphabet {
		total += k.w
	}
	cuts := 0
	var dirs []string // config folders of earlier Apps
	for i := 0; i < keys; i++ {
		n := rnd.IntN(total)
		var k string
		for _, x := range alphabet {
			if n < x.w {
				k = x.k
				break
			}
			n -= x.w
		}
		if rnd.IntN(10) < 5 {
			up, down := int64(-1), int64(-1)
			if rnd.IntN(2) == 0 {
				up = rnd.Int64N(1200)
			} else {
				down = rnd.Int64N(1200)
			}
			p.Arm(up, down)
		}
		before := p.Cuts()
		switch k {
		case "tick": // the check timer: reconnects after a break
			ta.msg(checkTickMsg{})
		case "wait": // the wait of D and V is over (undo_seconds)
			ta.tick()
		case "v": // move to the save folder
			ta.key("v")
			if ta.a.prompt != nil && ta.a.prompt.Input != nil {
				ta.a.prompt.Input.Set(save)
				ta.msg(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
		case "esc":
			ta.msg(tea.KeyPressMsg{Code: tea.KeyEscape})
		case "down":
			ta.msg(tea.KeyPressMsg{Code: tea.KeyDown})
		case "up":
			ta.msg(tea.KeyPressMsg{Code: tea.KeyUp})
		default:
			ta.key(k)
		}
		p.Calm()
		if p.Cuts() > before {
			cuts++
		}
		logf("%d: %s (cut %v) screen %T prompt %v status %q", i, k, p.Cuts() > before, ta.a.top(), ta.a.prompt != nil, short(ta.a.status))
		if ta.a.quitting {
			logf("   quit: start again")
			ta.a.WaitClosed(30 * time.Second)
			dirs = append(dirs, config.DataDir()) // the new App gets a new one
			for _, name := range folders {        // a folder deleted in the folder list
				lv.other.CreateFolder(context.Background(), name) // fails when it exists
			}
			ta = via.app(t, general, f)
		}
		now := lv.ids(t, folders)
		saved := removedIDs()
		for _, d := range dirs {
			removedIDsIn(d, saved)
		}
		for id := range start {
			if now[id] == 0 && (!keep || !saved[id]) {
				if !keep {
					// keep_removed = false: only a confirmed removal may
					// take mail, never a break. Count what went.
					continue
				}
				t.Fatalf("message %s is gone from the server and has no copy in removed/\nlast keys:\n  %s", id, strings.Join(log, "\n  "))
			}
		}
	}
	gone := 0
	now := lv.ids(t, folders)
	for id := range start {
		if now[id] == 0 {
			gone++
		}
	}
	t.Logf("%d keys, %d broken by the proxy, %d of %d messages removed for good", keys, cuts, gone, len(start))
}

// ids counts the Message-IDs in the folders, from the clean connection.
// It waits out a server's rate limit (Stalwart: this check after every key
// is most of the commands).
func (lv *live) ids(t *testing.T, folders []string) map[string]int {
	t.Helper()
	for try := 0; ; try++ {
		out, err := lv.idsOnce(folders)
		if err == nil {
			return out
		}
		if d, ok := storefuzz.RateLimited(err); ok && try < 5 {
			time.Sleep(d)
			continue
		}
		t.Fatal(err)
	}
}

func (lv *live) idsOnce(folders []string) (map[string]int, error) {
	ctx := context.Background()
	out := map[string]int{}
	list, err := lv.other.Folders(ctx)
	if err != nil {
		return nil, fmt.Errorf("folders: %w", err)
	}
	exists := map[string]bool{}
	for _, f := range list {
		exists[f.Name] = true
	}
	for _, f := range folders {
		if !exists[f] {
			// Deleted in the folder list (D, y): its mail must be in the
			// copies, which the caller checks.
			continue
		}
		st, err := lv.other.Open(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", f, err)
		}
		if len(st.UIDs) == 0 {
			continue
		}
		envs, err := lv.other.Envelopes(ctx, f, st.UIDs)
		if err != nil {
			return nil, fmt.Errorf("envelopes %q: %w", f, err)
		}
		for _, e := range envs {
			out[e.MessageID]++
		}
	}
	return out, nil
}

var _ = mail.FlagSeen
