package ui

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/webimage"
)

// recSender keeps the mail the App sends, and sends nothing.
type recSender struct {
	mu    sync.Mutex
	from  string
	rcpts []string
	raw   []byte
	n     int
	err   error
}

func (r *recSender) Send(_ context.Context, from string, rcpts []string, raw []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.from, r.rcpts, r.raw, r.n = from, rcpts, raw, r.n+1
	return nil
}

const (
	unsubNoteZ    = "[ Mailing list: Z unsubscribes ]"
	unsubNoteSent = "[ Mailing list: unsubscribe request sent ]"
)

// unsubViewer opens a message with the given header lines more in the
// folder, in the message text screen. The account sends into a recSender.
func unsubViewer(t *testing.T, folder, headers string) (*testApp, *ViewerScreen, *recSender) {
	t.Helper()
	ta := newTestApp(t, "")
	rec := &recSender{}
	ta.ac.Sender = rec
	raw := "From: News <news@example.org>\r\nTo: you@neopine.example\r\nSubject: list mail\r\n" +
		"Message-ID: <list@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\n" + headers +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nThe news of this week.\r\n"
	if err := ta.ac.Store.Append(context.Background(), folder, []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, folder, folder == "INBOX", false)) // INBOX is open: read it again
	f := ta.a.folder
	if f.name != folder {
		t.Fatalf("the folder %q is open, not %q", f.name, folder)
	}
	f.cur = -1
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && e.Subject == "list mail" {
			f.cur = i
		}
	}
	if f.cur < 0 {
		t.Fatal("the test message is not in the index")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	return ta, v, rec
}

// unsubLine gives the mailing list line of the message text, and its row.
func unsubLine(ta *testApp, v *ViewerScreen) (string, int) {
	ta.a.View()
	for i, l := range v.lines {
		if l.kind == lkUnsub {
			return strings.TrimSpace(l.text), i
		}
	}
	return "", -1
}

func folderCount(t *testing.T, ta *testApp, name string) int {
	t.Helper()
	st, err := ta.ac.Store.Status(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return st.Messages
}

// TestUnsubscribeMail: a message of a mailing list has a line that says
// so. Z asks, and then sends the mail the list asks for.
func TestUnsubscribeMail(t *testing.T) {
	ta, v, rec := unsubViewer(t, "INBOX", "List-Unsubscribe: <mailto:leave@example.org?subject=unsubscribe%20news>\r\n")
	a := ta.a
	note, row := unsubLine(ta, v)
	if note != unsubNoteZ {
		t.Fatalf("the mailing list line: %q", note)
	}
	// The line is under the header, before the text.
	if row < 1 || v.lines[row-1].kind != lkBody || v.lines[row-2].kind != lkHeader {
		t.Fatalf("the line is at row %d, after %+v", row, v.lines[row-1])
	}
	if screen := ansi.Strip(strings.Join(v.View(a, a.w, a.h-4), "\n")); !strings.Contains(screen, unsubNoteZ) {
		t.Fatalf("the screen does not show the line:\n%s", screen)
	}
	sent := folderCount(t, ta, "Sent")

	// Z asks first, and tells what goes where. No is the default.
	ta.key("z")
	if a.prompt == nil || a.prompt.Default != "n" ||
		!strings.Contains(a.prompt.Label, "A mail goes from you@neopine.example to leave@example.org") {
		t.Fatalf("the question: %+v", a.prompt)
	}
	if a.prompt.Note != "" {
		t.Fatalf("a note in the INBOX: %q", a.prompt.Note)
	}
	ta.key("enter")
	if rec.n != 0 || a.prompt != nil || a.status != "Cancelled" {
		t.Fatalf("after Return: %d mails sent, prompt %v, status %q", rec.n, a.prompt, a.status)
	}
	ta.key("z")
	ta.key("n")
	if rec.n != 0 || folderCount(t, ta, "Sent") != sent {
		t.Fatalf("after n: %d mails sent", rec.n)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteZ {
		t.Fatalf("the line after n: %q", note)
	}

	ta.key("z")
	ta.key("y")
	if rec.n != 1 || rec.from != "you@neopine.example" || len(rec.rcpts) != 1 || rec.rcpts[0] != "leave@example.org" {
		t.Fatalf("the mail: %d sent, from %q to %q", rec.n, rec.from, rec.rcpts)
	}
	p, _ := msg.Parse(rec.raw, msg.Options{})
	if p.Subject != "unsubscribe news" || strings.TrimSpace(p.Text) != "unsubscribe" {
		t.Errorf("the mail: subject %q, text %q", p.Subject, p.Text)
	}
	// The From line has the address alone: the list needs no name.
	if len(p.From) != 1 || p.From[0].Email != "you@neopine.example" || p.From[0].Name != "" {
		t.Errorf("From: %+v", p.From)
	}
	if len(p.To) != 1 || p.To[0].Email != "leave@example.org" || len(p.Cc) != 0 {
		t.Errorf("To %+v, Cc %+v", p.To, p.Cc)
	}
	if a.status != "Unsubscribe mail sent to leave@example.org" || a.statusErr {
		t.Errorf("status %q", a.status)
	}
	if n := folderCount(t, ta, "Sent"); n != sent+1 {
		t.Errorf("Sent has %d messages, want %d: no copy of the mail", n, sent+1)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteSent {
		t.Errorf("the line after the mail: %q", note)
	}

	// Z again sends nothing more.
	ta.key("z")
	if rec.n != 1 || a.prompt != nil || !strings.Contains(a.status, "sent already") {
		t.Errorf("Z again: %d mails, prompt %v, status %q", rec.n, a.prompt, a.status)
	}
	// The message opened again in this session still says so.
	ta.key("<")
	ta.key("enter")
	v2, ok := a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the screen is %T", a.top())
	}
	if note, _ := unsubLine(ta, v2); note != unsubNoteSent {
		t.Errorf("the line of the message opened again: %q", note)
	}
}

// TestUnsubscribeMailDefaults: a mailto: with no subject and no body
// gets "unsubscribe" as both. A click on the line is the Z key.
func TestUnsubscribeMailDefaults(t *testing.T) {
	ta, v, rec := unsubViewer(t, "INBOX", "List-Unsubscribe: <mailto:leave-abc123@example.org>, <https://example.org/u/abc123>\r\n")
	a := ta.a
	_, row := unsubLine(ta, v)
	if cmd := v.Mouse(a, MouseEvent{X: 10, Y: row - v.top, Kind: MouseClick}); cmd != nil || a.prompt == nil ||
		!strings.Contains(a.prompt.Label, "A mail goes from you@neopine.example to leave-abc123@example.org") {
		t.Fatalf("a click on the line: prompt %+v", a.prompt)
	}
	ta.key("y")
	p, _ := msg.Parse(rec.raw, msg.Options{})
	if rec.n != 1 || p.Subject != "unsubscribe" || strings.TrimSpace(p.Text) != "unsubscribe" {
		t.Fatalf("%d mails; subject %q, text %q", rec.n, p.Subject, p.Text)
	}
	if got := ta.opens(); len(got) != 0 {
		t.Fatalf("the browser was asked for %q", got)
	}
}

// TestUnsubscribeNone: a message that is from no list has no line, and
// Z says so.
func TestUnsubscribeNone(t *testing.T) {
	ta, v, rec := unsubViewer(t, "INBOX", "")
	a := ta.a
	if note, row := unsubLine(ta, v); row >= 0 {
		t.Fatalf("a mailing list line: %q", note)
	}
	ta.key("z")
	if a.prompt != nil || rec.n != 0 || !strings.Contains(a.status, "names no way to unsubscribe") {
		t.Fatalf("Z: prompt %v, %d mails, status %q", a.prompt, rec.n, a.status)
	}
}

// TestUnsubscribeJunk: in the Junk folder the question says what an
// unsubscribe tells a spammer.
func TestUnsubscribeJunk(t *testing.T) {
	ta, _, rec := unsubViewer(t, "Junk", "List-Unsubscribe: <mailto:leave@example.org>\r\n")
	a := ta.a
	if a.folder.role != mail.RoleJunk {
		t.Fatalf("the folder has the role %q", a.folder.role)
	}
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Note, "Junk") || !strings.Contains(a.prompt.Note, "your address works") {
		t.Fatalf("the question in Junk: %+v", a.prompt)
	}
	ta.key("enter")
	if rec.n != 0 {
		t.Fatal("Return sent a mail")
	}
}

// unsubServer is a local https server for the one-click request, and a
// web client that connects to it.
type unsubServer struct {
	*httptest.Server
	mu     sync.Mutex
	status int // the answer; 0 = 200
	posts  []string
	hdr    http.Header
}

func newUnsubServer(t *testing.T, ta *testApp) *unsubServer {
	t.Helper()
	us := &unsubServer{}
	us.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		us.mu.Lock()
		us.posts = append(us.posts, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		us.hdr = r.Header.Clone()
		st := us.status
		us.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
		}
	}))
	t.Cleanup(us.Close)
	c := webimage.New()
	c.AllowLocal = true // the test server is on this computer
	pool := x509.NewCertPool()
	pool.AddCert(us.Certificate())
	c.TrustForTest(pool)
	ta.a.webimg = c
	return us
}

func (us *unsubServer) got() []string {
	us.mu.Lock()
	defer us.mu.Unlock()
	return append([]string(nil), us.posts...)
}

// TestUnsubscribeOneClick: a mail that offers the one-click request: Z
// asks, then sends the request.
func TestUnsubscribeOneClick(t *testing.T) {
	// The address of the server is not known before the message is
	// made: the message names a fixed one, and the test changes it.
	ta, v, rec := unsubViewer(t, "INBOX",
		"List-Unsubscribe: <mailto:leave@example.org>, <https://lists.example.org/u/abc123?x=1>\r\n"+
			"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n")
	a := ta.a
	us := newUnsubServer(t, ta)
	su, _ := url.Parse(us.URL)
	st, _ := v.unsubOf(a)
	if st == nil || !st.info.OneClick || st.info.Web != "https://lists.example.org/u/abc123?x=1" {
		t.Fatalf("the message: %+v", st)
	}
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "A web request goes to lists.example.org") {
		t.Fatalf("the question: %+v", a.prompt)
	}
	ta.key("n")
	if len(us.got()) != 0 {
		t.Fatal("a request went out after n")
	}

	// Now to the test server.
	v.c.parsed.Header.Set("List-Unsubscribe", "<mailto:leave@example.org>, <"+us.URL+"/u/abc123?x=1>")
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "A web request goes to "+su.Host) {
		t.Fatalf("the question: %+v", a.prompt)
	}
	ta.key("y")
	got := us.got()
	if len(got) != 1 || got[0] != "POST /u/abc123?x=1 List-Unsubscribe=One-Click" {
		t.Fatalf("the requests: %q", got)
	}
	for _, h := range []string{"Cookie", "Authorization", "Referer"} {
		if x := us.hdr.Get(h); x != "" {
			t.Errorf("the request has %s: %q", h, x)
		}
	}
	if ua := us.hdr.Get("User-Agent"); ua != "NeoPine" {
		t.Errorf("User-Agent %q", ua)
	}
	if rec.n != 0 {
		t.Errorf("%d mails were sent too", rec.n)
	}
	if !strings.HasPrefix(a.status, "Unsubscribe request sent: "+su.Host+" said OK") || a.statusErr {
		t.Errorf("status %q", a.status)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteSent {
		t.Errorf("the line: %q", note)
	}
	ta.key("z")
	if len(us.got()) != 1 || a.prompt != nil {
		t.Errorf("Z again: %d requests, prompt %v", len(us.got()), a.prompt)
	}
}

// TestUnsubscribeFallback: the one-click request fails: the next Z takes
// the mail, and when that fails too, the page in the browser.
func TestUnsubscribeFallback(t *testing.T) {
	ta, v, rec := unsubViewer(t, "INBOX",
		"List-Unsubscribe: <mailto:leave@example.org>, <https://lists.example.org/u>\r\n"+
			"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n")
	a := ta.a
	us := newUnsubServer(t, ta)
	us.status = http.StatusInternalServerError
	v.c.parsed.Header.Set("List-Unsubscribe", "<mailto:leave@example.org>, <"+us.URL+"/u>")

	ta.key("z")
	ta.key("y")
	if len(us.got()) != 1 || !a.statusErr || !strings.Contains(a.status, "Unsubscribe failed: the server answered 500") ||
		!strings.Contains(a.status, "Z again: a mail to the list") {
		t.Fatalf("after the failed request: %d requests, status %q", len(us.got()), a.status)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteZ {
		t.Fatalf("the line after the failed request: %q", note)
	}

	// The mail fails too.
	rec.err = errors.New("the mail server said no")
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "A mail goes from") {
		t.Fatalf("the second question: %+v", a.prompt)
	}
	ta.key("y")
	if len(us.got()) != 1 || !a.statusErr || !strings.Contains(a.status, "the mail server said no") ||
		!strings.Contains(a.status, "Z again: the page of the list in the browser") {
		t.Fatalf("after the failed mail: %d requests, status %q", len(us.got()), a.status)
	}

	// The browser. NeoPine does not know what the user does there: the
	// line stays.
	ta.key("z")
	su, _ := url.Parse(us.URL)
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "The browser opens a page of "+su.Host) {
		t.Fatalf("the third question: %+v", a.prompt)
	}
	ta.key("y")
	if got := ta.opens(); len(got) != 1 || got[0] != us.URL+"/u" {
		t.Fatalf("the browser was asked for %q", got)
	}
	if len(us.got()) != 1 || rec.n != 0 {
		t.Fatalf("%d requests, %d mails", len(us.got()), rec.n)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteZ {
		t.Fatalf("the line after the browser: %q", note)
	}
}

// TestUnsubscribeNoDKIM: the one-click request does not wait for a DKIM
// result of the mail server. Many servers write none where NeoPine can
// trust it, and the address of such a mail answers a POST only: in the
// browser it gives an error. So the mail offers it, the user says yes,
// and it goes, also before the mail of the list.
func TestUnsubscribeNoDKIM(t *testing.T) {
	const post = "List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n"
	for name, headers := range map[string]string{
		"no result":      "List-Unsubscribe: <https://lists.example.org/u>\r\n" + post,
		"with a mailto":  "List-Unsubscribe: <https://lists.example.org/u>, <mailto:leave@example.org>\r\n" + post,
		"dkim=fail":      "Authentication-Results: mx.neopine.example; dkim=fail\r\nList-Unsubscribe: <https://lists.example.org/u>\r\n" + post,
		"a later result": "Authentication-Results: bimi.neopine.example; bimi=skipped\r\nAuthentication-Results: dkim.neopine.example; dkim=pass\r\nList-Unsubscribe: <https://lists.example.org/u>\r\n" + post,
	} {
		t.Run(name, func(t *testing.T) {
			ta, v, rec := unsubViewer(t, "INBOX", headers)
			a := ta.a
			us := newUnsubServer(t, ta)
			if note, _ := unsubLine(ta, v); note != unsubNoteZ {
				t.Fatalf("the line: %q", note)
			}
			ta.key("z")
			if a.prompt == nil || !strings.Contains(a.prompt.Label, "A web request goes to lists.example.org") {
				t.Fatalf("the question: %+v", a.prompt)
			}
			ta.key("n")
			list := strings.Replace(v.c.parsed.Header.Get("List-Unsubscribe"), "https://lists.example.org", us.URL, 1)
			v.c.parsed.Header.Set("List-Unsubscribe", list)
			ta.key("z")
			ta.key("y")
			if got := us.got(); len(got) != 1 || got[0] != "POST /u List-Unsubscribe=One-Click" {
				t.Fatalf("the requests: %q", got)
			}
			if rec.n != 0 || len(ta.opens()) != 0 {
				t.Errorf("%d mails were sent, the browser was asked for %q", rec.n, ta.opens())
			}
			if note, _ := unsubLine(ta, v); note != unsubNoteSent {
				t.Errorf("the line: %q", note)
			}
		})
	}
}

// TestUnsubscribeNoOneClick: a mail that does not offer the one-click
// request never gets one: its web address is a page for a person.
func TestUnsubscribeNoOneClick(t *testing.T) {
	for name, c := range map[string]struct{ headers, ask string }{
		"no List-Unsubscribe-Post": {"List-Unsubscribe: <https://lists.example.org/u>\r\n",
			"The browser opens a page of lists.example.org"},
		"another value": {"List-Unsubscribe: <https://lists.example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=Yes\r\n",
			"The browser opens a page of lists.example.org"},
		"http": {"List-Unsubscribe: <http://lists.example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
			"The browser opens a page of lists.example.org"},
		"a mailto first": {"List-Unsubscribe: <https://lists.example.org/u>, <mailto:leave@example.org>\r\n",
			"A mail goes from you@neopine.example to leave@example.org"},
	} {
		t.Run(name, func(t *testing.T) {
			ta, _, _ := unsubViewer(t, "INBOX", c.headers)
			a := ta.a
			us := newUnsubServer(t, ta)
			ta.key("z")
			if a.prompt == nil || !strings.Contains(a.prompt.Label, c.ask) {
				t.Fatalf("the question: %+v", a.prompt)
			}
			ta.key("y")
			if n := len(us.got()); n != 0 {
				t.Fatalf("%d web requests", n)
			}
		})
	}
}

// TestUnsubscribeNoWeb: with no web client (as in the tests) a
// one-click mail still has a way.
func TestUnsubscribeNoWeb(t *testing.T) {
	ta, _, _ := unsubViewer(t, "INBOX",
		"List-Unsubscribe: <https://lists.example.org/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n")
	a := ta.a
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "The browser opens a page of lists.example.org") {
		t.Fatalf("the question: %+v", a.prompt)
	}
	ta.key("y")
	if got := ta.opens(); len(got) != 1 || got[0] != "https://lists.example.org/u" {
		t.Fatalf("the browser was asked for %q", got)
	}
}

// TestUnsubscribePreview: the preview pane has no mailing list line (it
// has no header), and the demo newsletter has one in the message text.
func TestUnsubscribePreview(t *testing.T) {
	ta, s := panesApp(t, "preview = true\n")
	a := ta.a
	f := a.folder
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && strings.HasPrefix(e.Subject, "Terminal Times") {
			f.cur = i
		}
	}
	ta.run(s.Fetch(a))
	a.View()
	if s.pv == nil || s.pv.c == nil {
		t.Fatal("no preview of the newsletter")
	}
	for _, l := range s.pv.lines {
		if l.kind == lkUnsub {
			t.Fatalf("the preview has the line %q", l.text)
		}
	}
	ta.key("enter")
	v, ok := a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the screen is %T", a.top())
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteZ {
		t.Fatalf("the line of the newsletter: %q", note)
	}
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "to leave@terminal-times.example") {
		t.Fatalf("the question: %+v", a.prompt)
	}
}

// TestUnsubscribeAgain: the only way failed (the network was down): Z
// tries it again.
func TestUnsubscribeAgain(t *testing.T) {
	ta, v, rec := unsubViewer(t, "INBOX", "List-Unsubscribe: <mailto:leave@example.org>\r\n")
	a := ta.a
	rec.err = errors.New("no connection")
	ta.key("z")
	ta.key("y")
	if rec.n != 0 || !a.statusErr || !strings.Contains(a.status, "Unsubscribe failed: no connection. Z tries again") {
		t.Fatalf("after the failed mail: status %q", a.status)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteZ {
		t.Fatalf("the line after the failed mail: %q", note)
	}
	rec.err = nil
	ta.key("z")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "A mail goes from") {
		t.Fatalf("the question: %+v", a.prompt)
	}
	ta.key("y")
	if rec.n != 1 || a.statusErr {
		t.Fatalf("%d mails, status %q", rec.n, a.status)
	}
	if note, _ := unsubLine(ta, v); note != unsubNoteSent {
		t.Fatalf("the line: %q", note)
	}
}

// TestUnsubscribeCannotSend: the list takes a mail only, and the account
// cannot send: no line, and Z says why.
func TestUnsubscribeCannotSend(t *testing.T) {
	ta, v, _ := unsubViewer(t, "INBOX", "List-Unsubscribe: <mailto:leave@example.org>\r\n")
	a := ta.a
	ta.ac.Sender = nil
	v.rebuild()
	if note, row := unsubLine(ta, v); row >= 0 {
		t.Fatalf("a mailing list line: %q", note)
	}
	ta.key("z")
	if a.prompt != nil || !a.statusErr || !strings.Contains(a.status, "cannot send mail") {
		t.Fatalf("Z: prompt %v, status %q", a.prompt, a.status)
	}
}
