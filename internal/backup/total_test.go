package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// totalCheck reads the events of a run and holds the rules of Total:
// the run counts first, then reads; what is read never goes down and is
// never more than the work; the last event has all the work done.
type totalCheck struct {
	bad     string
	n       int
	reading bool // an event of the second pass came
	last    Event
	counted Total // the total when the count pass ended
	lines   []string
}

func (c *totalCheck) event(e Event) {
	c.n++
	if e.Text != "" {
		c.lines = append(c.lines, e.Text)
	}
	t, p := e.Total, c.last.Total
	fail := func(why string) {
		if c.bad == "" {
			c.bad = fmt.Sprintf("event %d: %s: %+v after %+v", c.n, why, e, c.last)
		}
	}
	switch {
	case e.Counting && c.reading:
		fail("counting after the reading began")
	case e.Counting && (t.Done != 0 || t.Elapsed != 0):
		fail("read while counting")
	case e.Counting && (t.Folders < p.Folders || t.Messages < p.Messages || t.Todo < p.Todo):
		fail("the count went down")
	case !e.Counting && (t.Folders != p.Folders || t.Messages != p.Messages):
		fail("the count changed while reading")
	case t.Done < p.Done:
		fail("done went down")
	case t.Todo < 0 || t.Done > t.Todo:
		fail("done is more than the work")
	}
	if !e.Counting && !c.reading {
		c.reading, c.counted = true, p
	}
	c.last = e
}

// end gives what was wrong, or "".
func (c *totalCheck) end() string {
	if c.bad != "" {
		return c.bad
	}
	if t := c.last.Total; c.n > 0 && (c.last.Counting || t.Done != t.Todo) {
		return fmt.Sprintf("the last event has work left: %+v", c.last)
	}
	return ""
}

func (c *totalCheck) must(t *testing.T, what string) Total {
	t.Helper()
	if bad := c.end(); bad != "" {
		t.Fatalf("%s: %s", what, bad)
	}
	return c.last.Total
}

// TestTotal: the count pass finds the work of the whole run before a
// message is read, and uses one listing of each folder for both passes.
func TestTotal(t *testing.T) {
	dir := t.TempDir()
	a, b := newFake("a"), newFake("b")
	for i := 1; i <= 5; i++ {
		a.add("INBOX", msgText(i, "x"))
	}
	a.add("Sent", msgText(6, "s"))
	a.folder("Empty")
	b.add("INBOX", msgText(7, "y"))
	b.add("INBOX", msgText(8, "y"))
	run := func(what string, full bool) (*totalCheck, *Result) {
		t.Helper()
		c := &totalCheck{}
		// No fetch before the count of all accounts is done.
		for _, s := range []*fakeStore{a, b} {
			s.onFetch = func(int, string, mail.UID) error {
				if !c.reading && c.last.Total.Folders != 4 {
					t.Errorf("%s: a fetch before the count ended: %+v", what, c.last)
				}
				return nil
			}
		}
		res := mustRun(t, Options{Dir: dir, Full: full, Sources: []Source{a.source(), b.source()}, Progress: c.event})
		c.must(t, what)
		return c, res
	}

	c, res := run("first", false)
	if c.counted != (Total{Folders: 4, Messages: 8, Todo: 8}) {
		t.Errorf("first: counted %+v", c.counted)
	}
	if c.last.Total.Done != 8 || res.New != 8 {
		t.Errorf("first: %+v, %s", c.last.Total, resText(res))
	}
	if len(c.lines) == 0 || c.lines[0] != "Counted 8 messages in 4 folders: 8 to read" {
		t.Errorf("first: lines %q", c.lines)
	}
	if a.opens != 3 || b.opens != 1 || a.connects != 1 || a.closes != 1 || b.closes != 1 {
		t.Errorf("first: opens %d %d, connects %d, closes %d %d", a.opens, b.opens, a.connects, a.closes, b.closes)
	}

	c, res = run("nothing new", false)
	if c.counted != (Total{Folders: 4, Messages: 8}) || res.New != 0 || a.fetches+b.fetches != 8 {
		t.Errorf("nothing new: counted %+v, %s, %d fetches", c.counted, resText(res), a.fetches+b.fetches)
	}
	if len(c.lines) != 1 || c.lines[0] != "Counted 8 messages in 4 folders: nothing to read" {
		t.Errorf("nothing new: lines %q", c.lines)
	}

	a.add("INBOX", msgText(9, "new"))
	a.add("INBOX", msgText(10, "new"))
	a.remove("INBOX", 1)
	b.add("Lists", msgText(11, "new"))
	c, res = run("new mail", false)
	if c.counted != (Total{Folders: 5, Messages: 10, Todo: 3}) || res.New != 3 {
		t.Errorf("new mail: counted %+v, %s", c.counted, resText(res))
	}

	// A full run reads every message again.
	c, res = run("full", true)
	if c.counted != (Total{Folders: 5, Messages: 10, Todo: 10}) || res.New != 0 || c.last.Total.Done != 10 {
		t.Errorf("full: counted %+v, last %+v, %s", c.counted, c.last.Total, resText(res))
	}
}

// TestTotalNoUIDs: an account whose UIDs do not last reads all its mail
// in every run, and the count says so.
func TestTotalNoUIDs(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	for i := 1; i <= 3; i++ {
		s.add("INBOX", msgText(i, "x"))
	}
	src := s.source()
	src.NoUIDs = true
	for run := 1; run <= 2; run++ {
		c := &totalCheck{}
		res := mustRun(t, Options{Dir: dir, Sources: []Source{src}, Progress: c.event})
		c.must(t, "run")
		if c.counted.Todo != 3 || c.last.Total.Done != 3 || res.New != 3*(2-run) {
			t.Errorf("run %d: counted %+v, last %+v, %s", run, c.counted, c.last.Total, resText(res))
		}
	}
}

// TestTotalListedAgain: a list of the count pass that is old, or too
// long to keep, is not used: the folder is listed again, and the total
// follows what the folder holds then.
func TestTotalListedAgain(t *testing.T) {
	newStore := func() *fakeStore {
		s := newFake("a")
		for i := 1; i <= 5; i++ {
			s.add("INBOX", msgText(i, "x"))
		}
		s.add("Sent", msgText(6, "s"))
		s.folder("Empty")
		return s
	}
	t.Run("old", func(t *testing.T) {
		s := newStore()
		opens := 0
		s.onOpen = func(name string) error {
			if opens++; opens == 4 && name != "Empty" {
				t.Errorf("open 4 is %s", name)
			}
			if opens == 5 { // INBOX, in the second pass
				s.mu.Lock()
				f := s.folders["INBOX"]
				f.msgs = append(f.msgs, &fakeMsg{uid: f.next, raw: []byte(msgText(7, "late"))})
				f.next++
				s.mu.Unlock()
			}
			return nil
		}
		c := &totalCheck{}
		res := mustRun(t, Options{Dir: t.TempDir(), Sources: []Source{s.source()}, Progress: c.event, keepLists: -1})
		got := c.must(t, "old")
		if s.opens != 6 || c.counted.Todo != 6 || got.Todo != 7 || got.Done != 7 || res.New != 7 {
			t.Errorf("%d opens, counted %+v, last %+v, %s", s.opens, c.counted, got, resText(res))
		}
		// An old count: the account connects again, as a run with no
		// count pass does.
		if s.connects != 2 || s.closes != 2 {
			t.Errorf("%d connects, %d closes", s.connects, s.closes)
		}
	})
	t.Run("fresh", func(t *testing.T) {
		s := newStore()
		c := &totalCheck{}
		mustRun(t, Options{Dir: t.TempDir(), Sources: []Source{s.source()}, Progress: c.event, keepLists: time.Hour})
		if c.must(t, "fresh"); s.opens != 3 {
			t.Errorf("%d opens", s.opens)
		}
	})
	t.Run("too long", func(t *testing.T) {
		// Empty (0) and Sent (1) are kept; INBOX (5) is over the limit.
		s := newStore()
		c := &totalCheck{}
		res := mustRun(t, Options{Dir: t.TempDir(), Sources: []Source{s.source()}, Progress: c.event, keepUIDs: 3})
		if got := c.must(t, "too long"); s.opens != 4 || got.Done != 6 || res.New != 6 {
			t.Errorf("%d opens, last %+v, %s", s.opens, got, resText(res))
		}
	})
	t.Run("removed between the passes", func(t *testing.T) {
		// The list is kept, and a message goes away before it is read:
		// it counts as done, and nothing is an error.
		s := newStore()
		s.onFetch = func(n int, _ string, _ mail.UID) error {
			if n == 1 {
				s.mu.Lock()
				f := s.folders["INBOX"]
				f.msgs = f.msgs[:3]
				s.mu.Unlock()
			}
			return nil
		}
		c := &totalCheck{}
		res := mustRun(t, Options{Dir: t.TempDir(), Sources: []Source{s.source()}, Progress: c.event})
		if got := c.must(t, "removed"); got.Todo != 6 || got.Done != 6 || res.New != 4 {
			t.Errorf("last %+v, %s", got, resText(res))
		}
	})
}

// TestTotalIdleStore: an account that waits long for its turn does not
// keep an idle connection: its store is closed while the account before
// it is read, and it connects again at its turn.
func TestTotalIdleStore(t *testing.T) {
	a, b := newFake("a"), newFake("b")
	for i := 1; i <= 8; i++ {
		a.add("INBOX", msgText(i, "x"))
	}
	b.add("INBOX", msgText(20, "y"))
	b.add("Sent", msgText(21, "y"))
	closedAt := 0
	a.onFetch = func(n int, _ string, _ mail.UID) error {
		if n == 1 {
			time.Sleep(60 * time.Millisecond) // b waits longer than a list is good
		}
		b.mu.Lock()
		if b.closes == 1 && closedAt == 0 {
			closedAt = n
		}
		b.mu.Unlock()
		return nil
	}
	c := &totalCheck{}
	res := mustRun(t, Options{Dir: t.TempDir(), Sources: []Source{a.source(), b.source()}, Progress: c.event,
		keepLists: 30 * time.Millisecond, syncEvery: 2})
	got := c.must(t, "idle")
	if closedAt == 0 || closedAt > 5 {
		t.Errorf("the store of b was closed at fetch %d of a", closedAt)
	}
	if b.connects != 2 || b.closes != 2 || a.connects != a.closes {
		t.Errorf("b: %d connects, %d closes; a: %d connects, %d closes", b.connects, b.closes, a.connects, a.closes)
	}
	if res.New != 10 || got.Done != 10 || c.counted.Todo != 10 || res.Folders != 3 {
		t.Errorf("counted %+v, last %+v, %s", c.counted, got, resText(res))
	}
	// The account that connects again cannot: told once, as before.
	a, b = newFake("a"), newFake("b")
	a.add("INBOX", msgText(1, "x"))
	b.add("INBOX", msgText(2, "y"))
	a.onFetch = func(int, string, mail.UID) error {
		time.Sleep(60 * time.Millisecond)
		b.mu.Lock()
		b.errConnect = errors.New("no route to host")
		b.mu.Unlock()
		return nil
	}
	c = &totalCheck{}
	res, err := Run(context.Background(), Options{Dir: t.TempDir(), Sources: []Source{a.source(), b.source()}, Progress: c.event, keepLists: 30 * time.Millisecond})
	if bad := c.end(); bad != "" {
		t.Fatal(bad)
	}
	if err != nil || res.New != 1 || len(res.Problems) != 1 || res.Problems[0] != "b: cannot connect: no route to host" || b.connects != b.closes {
		t.Errorf("%v %s; b: %d connects, %d closes", err, resText(res), b.connects, b.closes)
	}
}

// TestTotalFaults: what cannot be read leaves the total, so the bar
// ends at the end, and a fault is told once.
func TestTotalFaults(t *testing.T) {
	run := func(w *faultWorld, ctx context.Context) (*totalCheck, *Result, error) {
		c := &totalCheck{}
		o := w.opts()
		o.Progress = c.event
		res, err := Run(ctx, o)
		if bad := c.end(); bad != "" {
			t.Helper()
			t.Fatal(bad)
		}
		return c, res, err
	}
	t.Run("folder", func(t *testing.T) {
		w := newFaultWorld(t)
		w.stores[0].onOpen = func(name string) error {
			if name == "INBOX" {
				return errors.New("SELECT failed")
			}
			return nil
		}
		c, res, err := run(w, context.Background())
		// Work has 6 folders and 9 messages; INBOX (5) is not counted.
		if err != nil || res.Errors != 1 || c.counted != (Total{Folders: 8, Messages: 6, Todo: 6}) || c.last.Total.Done != 6 {
			t.Errorf("%v %s, counted %+v, last %+v", err, resText(res), c.counted, c.last.Total)
		}
		if w.stores[0].opens != 6 {
			t.Errorf("%d opens: the folder that failed was tried again", w.stores[0].opens)
		}
	})
	t.Run("account", func(t *testing.T) {
		w := newFaultWorld(t)
		w.stores[0].errConnect = errors.New("no route to host")
		c, res, err := run(w, context.Background())
		if err != nil || res.Errors != 1 || c.counted != (Total{Folders: 2, Messages: 2, Todo: 2}) {
			t.Errorf("%v %s, counted %+v", err, resText(res), c.counted)
		}
	})
	t.Run("server gone", func(t *testing.T) {
		w := newFaultWorld(t)
		w.stores[0].onFetch = func(n int, _ string, _ mail.UID) error {
			if n >= 2 {
				return errors.New("connection lost")
			}
			return nil
		}
		c, res, err := run(w, context.Background())
		// Work: 1 read, 5 failed, the rest given up. home: 2 read.
		if err != nil || c.counted.Todo != 11 || c.last.Total.Done != 8 || res.New != 3 {
			t.Errorf("%v %s, counted %+v, last %+v", err, resText(res), c.counted, c.last.Total)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		w := newFaultWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.stores[0].onFetch = func(n int, _ string, _ mail.UID) error {
			if n == 3 {
				cancel()
			}
			return nil
		}
		c, res, err := run(w, ctx)
		if !errors.Is(err, context.Canceled) || c.last.Total.Done != 3 || res.New > 3 {
			t.Errorf("%v %s, last %+v", err, resText(res), c.last.Total)
		}
		for _, s := range w.stores {
			if s.connects != s.closes {
				t.Errorf("%s: %d connects, %d closes", s.name, s.connects, s.closes)
			}
		}
	})
	t.Run("stopped while counting", func(t *testing.T) {
		w := newFaultWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		n := 0
		w.stores[0].onOpen = func(string) error {
			if n++; n == 2 {
				cancel()
			}
			return nil
		}
		c, res, err := run(w, ctx)
		if !errors.Is(err, context.Canceled) || res.New != 0 || len(res.Problems) != 0 || w.stores[0].fetches != 0 || w.stores[1].connects != 0 {
			t.Errorf("%v %s", err, resText(res))
		}
		if c.last.Total.Todo != 0 || w.stores[0].closes != 1 {
			t.Errorf("last %+v, %d closes", c.last.Total, w.stores[0].closes)
		}
		for _, l := range c.lines {
			if strings.HasPrefix(l, "Counted") {
				t.Errorf("a count that did not end was told: %q", l)
			}
		}
	})
}

// TestTotalText: the numbers of a run as people read them.
func TestTotalText(t *testing.T) {
	sec := time.Second
	for _, c := range []struct {
		t       Total
		percent int
		line    string
	}{
		{Total{}, 0, "0 of 0 messages"},
		{Total{Todo: 1}, 0, "0 of 1 message"},
		{Total{Todo: 200, Done: 1, Elapsed: sec}, 0, "1 of 200 messages"}, // too early for a speed
		{Total{Todo: 200, Done: 50, Elapsed: 10 * sec}, 25, "50 of 200 messages, 5.0 a second, about 30 s left"},
		{Total{Todo: 4000, Done: 1000, Elapsed: 20 * sec}, 25, "1000 of 4000 messages, 50 a second, about 1 min left"},
		{Total{Todo: 3, Done: 2, Elapsed: 60 * sec}, 66, "2 of 3 messages, 2.0 a minute, about 30 s left"},
		{Total{Todo: 1000, Done: 999, Elapsed: 100 * sec}, 99, "999 of 1000 messages, 10 a second, about 1 s left"},
		{Total{Todo: 100000, Done: 1000, Elapsed: 100 * sec}, 1, "1000 of 100000 messages, 10 a second, about 2 h 45 min left"},
		{Total{Todo: 7, Done: 7, Elapsed: 70 * sec}, 100, "7 of 7 messages, 6.0 a minute"},
		{Total{Todo: 1 << 30, Done: 1, Elapsed: 4000 * sec}, 0, "1 of 1073741824 messages, 0.0 a minute"},
	} {
		if got := c.t.Percent(); got != c.percent {
			t.Errorf("%+v: %d percent, want %d", c.t, got, c.percent)
		}
		if got := c.t.Line(); got != c.line {
			t.Errorf("%+v:\n got  %q\n want %q", c.t, got, c.line)
		}
	}
	for tot, want := range map[Total]string{
		{}:                                       "0/0",
		{Todo: 200, Done: 50, Elapsed: 10 * sec}: "50/200  5.0/s  30 s left",
		{Todo: 3, Done: 2, Elapsed: 60 * sec}:    "2/3  2.0/min  30 s left",
		{Todo: 49876, Done: 12345, Elapsed: 237 * sec}: "12345/49876  52/s  12 min left",
		{Todo: 7, Done: 7, Elapsed: 70 * sec}:          "7/7  6.0/min",
	} {
		if got := tot.Short(); got != want {
			t.Errorf("%+v: short %q, want %q", tot, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		0: "1 s", 59 * sec: "59 s", 60 * sec: "1 min", 89 * sec: "1 min", 90 * sec: "2 min",
		59 * time.Minute: "59 min", time.Hour: "1 h 00 min", 26*time.Hour + 5*time.Minute: "26 h 05 min",
	} {
		if got := Left(d); got != want {
			t.Errorf("Left(%v) = %q, want %q", d, got, want)
		}
	}
	for _, c := range []struct {
		t    Total
		want string
	}{
		{Total{}, "...."},
		{Total{Todo: 4}, "...."},
		{Total{Todo: 4, Done: 1}, "#..."},
		{Total{Todo: 3, Done: 2}, "##.."},
		{Total{Todo: 1000, Done: 999}, "###."},
		{Total{Todo: 4, Done: 4}, "####"},
		{Total{Todo: 4, Done: 9}, "####"},
	} {
		if got := c.t.Bar(4, "#", "."); got != c.want {
			t.Errorf("%+v: bar %q, want %q", c.t, got, c.want)
		}
	}
	if got := (Total{Todo: 4, Done: 1}).Bar(0, "#", "."); got != "" {
		t.Errorf("bar of no width: %q", got)
	}
	for tot, want := range map[Total]string{
		{Folders: 1, Messages: 1, Todo: 1}:  "Counted 1 message in 1 folder: 1 to read",
		{Folders: 79, Messages: 378}:        "Counted 378 messages in 79 folders: nothing to read",
		{Folders: 2, Messages: 10, Todo: 3}: "Counted 10 messages in 2 folders: 3 to read",
	} {
		if got := tot.Counted(); got != want {
			t.Errorf("%+v: %q", tot, got)
		}
	}
}
