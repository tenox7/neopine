package ui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/pgp"
)

// line kinds in the viewer
const (
	lkBody = iota
	lkHeader
	lkPart
	lkRule
	lkSig
	lkBoxTop  // box edges: text is the whole line
	lkBox     // a line inside a box: text is the content
	lkImage   // pre-rendered image cells (ANSI)
	lkUnsub   // the line of a mailing list: Z, or a click, unsubscribes (unsub.go)
	lkInvite  // the line under the box of an invitation: a click answers (calendar.go)
	lkPGP     // the PGP line: what the signature check or the decryption found (pgp.go)
	lkPGPWarn // the same, for a bad signature or a failure
)

type vline struct {
	text  string
	kind  int
	name  string // header name for lkHeader
	quote int
	width int      // inner width for lkBox
	links []vlink  // links in a text line: addresses the text shows
	hrefs []string // where the links of the line go that the text marks (msg.Run.Link)
	src   int      // a line of the text: the number of its line in the mail + 1; its pictures too
}

// vlink is a link in a line, or the part of a long link that the line
// shows. Each part opens the whole link.
type vlink struct {
	text string // as the line shows it
	url  string // the whole link
	id   string // the same for all parts of one link; "" = one part
}

// linkSpan is a link on the screen: the cells of a line that open it.
type linkSpan struct {
	x0, x1 int
	url    string
}

// standsForLine tells whether the pictures of a line are all of the line
// (msg.Image.Alone) and all shown.
func standsForLine(group []*vimage) bool {
	for _, im := range group {
		if !im.info.Alone || im.state != imgReady {
			return false
		}
	}
	return len(group) > 0
}

// ViewerScreen is Pine's MESSAGE TEXT screen.
type ViewerScreen struct {
	baseScreen
	f      *Folder
	uid    mail.UID
	c      *cachedMsg
	err    error
	lines  []vline
	width  int
	top    int
	height int
	full   bool // all headers
	// preview: this is the preview pane of the index (preview.go): no
	// header, and the message is not marked as read by the load. Its
	// pictures come only when the message has stayed there (pics): a
	// picture on the web tells its sender that the mail was read.
	preview bool
	pics    bool // preview: the pictures are on
	// picW, picH: the columns and text lines the pictures have room in.
	// 0 = those of the screen (a pane is smaller).
	picW, picH int
	links      map[int][]linkSpan // by line (index of lines), the lines drawn last
	allLinks   []string
	hrefs      []string // styled text: link n of a run (msg.Run.Link) goes to hrefs[n-1]
	linkLen    int      // link_length of the layout: web addresses are cut to it (msg.ShortLinks)
	linkSel    int      // selected link (Tab), -1 none

	imgs *imageSet // the pictures of the message (images.go)
	// keep: the next layout puts the text line keepSrc (and keepOff
	// lines into it) at the top again. Pictures that load move the text.
	keep             bool
	keepImg          bool // that line was a line of a picture
	keepSrc, keepOff int

	// attached: the message is a part of another message (eml.go). It
	// is in no folder: f is a folder of its own, with this one message.
	attached bool
}

func newViewer(f *Folder, uid mail.UID) *ViewerScreen {
	return &ViewerScreen{f: f, uid: uid, linkSel: -1}
}

func (s *ViewerScreen) Title() string {
	if s.attached {
		return "ATTACHED MESSAGE"
	}
	return "MESSAGE TEXT"
}

func (s *ViewerScreen) Info(a *App) string {
	f := s.f
	i := f.indexOf(s.uid)
	pct := ""
	if n := len(s.lines); n > s.height && s.height > 0 {
		pct = fmt.Sprintf(" %d%%", min(100, (s.top+s.height)*100/n))
	}
	if s.attached {
		return msg.Truncate(f.acct.Name(), 40, "...") + pct
	}
	return fmt.Sprintf("Folder: %s  Message %d of %d%s", f.name, i+1, f.Count(), pct)
}

// backName names what < goes back to: the index, or the list of a
// search the message was opened from.
func (s *ViewerScreen) backName(a *App) string {
	if !s.attached && backName(a, s) == "Search" {
		return "Search"
	}
	return "MsgIndex"
}

func (s *ViewerScreen) Keys(a *App) []Key {
	keys := []Key{
		K("?", "Help"), K("<", s.backName(a)), K(">", "ViewAttch"), K("P", "PrevMsg"),
		K("N", "NextMsg"), K("-", "PrevPage"), K("Spc", "NextPage"), K("D", "Delete"),
		K("U", "Undelete"), K("R", "Reply"), K("F", "Forward"),
		K("M", "Main Menu"), K("C", "Compose"), K("L", "ListFldrs"), K("V", "Move"),
		K("E", "Export"), K("|", "Pipe"), K("H", "HdrMode"), K("*", "Flag"),
		K("^T", "Read/Unread"), K("T", "TakeAddr"), K("W", "WhereIs"), K("Tab", "NextLink"), K("Q", "Quit"),
		K("Y", "Pictures"), K("[", "PicSmaller"), K("]", "PicBigger"),
		K("Z", "Unsubscribe"), K(spamKey, spamName(s.f)), K(composeToKey, "ComposeTo"),
	}
	if s.attached {
		return append(attachedKeys(keys), userKeys(a, "view")...)
	}
	nameUndo(a, keys)
	return append(keys, userKeys(a, "view")...)
}

func (s *ViewerScreen) load(a *App) tea.Cmd {
	k := msgKey{s.f.acct, s.f.name, s.uid}
	if c, ok := msgCache[k]; ok {
		s.c = &c
		s.width = 0
		if s.preview {
			return nil
		}
		if c.pgp.needsTerm() && !c.pgp.tried {
			return tea.Batch(a.markSeen(s.f, s.uid), a.decryptTerm(s))
		}
		return a.markSeen(s.f, s.uid)
	}
	return a.fetchCmd(s.f.acct, s.f.name, s.uid)
}

func (s *ViewerScreen) Update(a *App, m tea.Msg) tea.Cmd {
	if fm, ok := m.(fetchedMsg); ok && fm.acct == s.f.acct && fm.folder == s.f.name && fm.uid == s.uid {
		if fm.err != nil {
			s.err = fm.err
			return nil
		}
		c := cachedMsg{raw: fm.raw, parsed: fm.parsed, imgs: newImageSet(fm.parsed), pgp: fm.pgp}
		cachePut(msgKey{fm.acct, fm.folder, fm.uid}, c)
		s.c = &c
		s.width = 0
		if c.pgp.needsTerm() && !c.pgp.tried && a.top() == s {
			return a.decryptTerm(s) // the key needs its passphrase
		}
		if s.preview {
			return nil // the index marks it as read when the user stays on it
		}
		return a.markSeen(s.f, s.uid)
	}
	switch m := m.(type) {
	case imageMsg:
		if m.set == s.imgs {
			s.rebuild() // App.update kept the picture
		}
	case imagesSentMsg:
		if m.set == s.imgs {
			s.rebuild()
		}
	}
	return nil
}

// Fetch loads the pictures of the message and gives them to the terminal.
func (s *ViewerScreen) Fetch(a *App) tea.Cmd {
	if s.c == nil || (s.preview && !s.pics) {
		return nil
	}
	if s.imgs == nil {
		if s.c.imgs == nil {
			s.c.imgs = newImageSet(s.c.parsed)
			cachePut(msgKey{s.f.acct, s.f.name, s.uid}, *s.c)
		}
		s.imgs = s.c.imgs
		s.rebuild() // the preview may be scrolled already: the text stays
		a.keepImages(s.imgs)
	}
	return tea.Batch(s.startImages(a), s.syncImages(a))
}

// rebuild lays the message out again and keeps the text that is at the
// top of the screen there.
func (s *ViewerScreen) rebuild() {
	if s.width != 0 && s.top > 0 && s.top < len(s.lines) {
		t := s.lines[s.top]
		s.keep, s.keepSrc, s.keepImg, s.keepOff = true, t.src, t.kind == lkImage, 0
		for i := s.top - 1; i >= 0 && s.lines[i].src == t.src; i-- {
			if (s.lines[i].kind == lkImage) == s.keepImg {
				s.keepOff++
			}
		}
	}
	s.width = 0
}

func (s *ViewerScreen) goTo(a *App, delta int) tea.Cmd {
	i := s.f.indexOf(s.uid) + delta
	if i < 0 {
		a.Status("Already on first message")
		return nil
	}
	if i >= s.f.Count() {
		a.Status("Already on last message")
		return nil
	}
	s.f.cur = i
	return a.viewMessage(i)
}

func (s *ViewerScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	page := max(1, s.height-2)
	if s.attached && s.attachedKey(a, k) {
		return nil, true
	}
	switch k {
	case "up", "k", "ctrl+p":
		s.top--
	case "down", "j", "ctrl+n", "enter":
		if k == "enter" && s.linkSel >= 0 && s.linkSel < len(s.allLinks) {
			return a.openURL(s.allLinks[s.linkSel]), true
		}
		s.top++
	case "-", "pgup", "ctrl+y", "b":
		s.top -= page
	case "space", "pgdown", "ctrl+v", "+":
		if s.top+s.height >= len(s.lines) {
			a.Status("Already at end of message")
		}
		s.top += page
	case "home", "ctrl+home":
		s.top = 0
	case "end", "ctrl+end":
		s.top = len(s.lines)
	case "n", "right":
		return s.goTo(a, 1), true
	case "p", "left":
		return s.goTo(a, -1), true
	case "<", ",", "i", "esc":
		a.Pop()
		if _, ok := a.top().(*SearchScreen); ok && k != "i" {
			break // the message was opened from the list of a search
		}
		if _, ok := a.top().(*IndexScreen); !ok {
			a.showIndex()
		}
	case ">":
		if s.c == nil {
			return nil, true
		}
		a.Push(newAttachScreen(s.f, s.c))
	case "d", "delete":
		i := s.f.indexOf(s.uid)
		next := s.f.UIDAt(i + 1)
		cmd := a.deleteMsgs(s.f, []mail.UID{s.uid}, false)
		if a.prompt != nil {
			return cmd, true // a question comes first
		}
		if j := s.f.indexOf(next); next != 0 && j >= 0 {
			return tea.Batch(cmd, a.viewMessage(j)), true
		}
		if s.f.indexOf(s.uid) < 0 {
			a.Pop() // the message moved away and was the last one
		}
		return cmd, true
	case "u":
		if cmd, undone, ok := a.undoKey(s.f, []mail.UID{s.uid}); ok {
			if undone {
				// Show the message that came back.
				return tea.Batch(cmd, a.viewMessage(s.f.cur)), true
			}
			return cmd, true
		}
		return a.setFlag([]mail.UID{s.uid}, mail.FlagDeleted, false, false), true
	case "*":
		on := !s.f.Flags(s.uid).Has(mail.FlagFlagged)
		return a.setFlag([]mail.UID{s.uid}, mail.FlagFlagged, on, false), true
	case "ctrl+t", "alt+u":
		// Read or unread. The message stays open; an unread one stays
		// unread until it is opened again.
		on := !s.f.Flags(s.uid).Has(mail.FlagSeen)
		cmd := a.setFlag([]mail.UID{s.uid}, mail.FlagSeen, on, false)
		if on {
			a.Status("Message marked as read")
		} else {
			a.Status("Message marked as unread")
		}
		return cmd, true
	case "r":
		return a.replyTo(s.f, s.uid), true
	case "f":
		return a.forward(s.f, s.uid), true
	case "v", "s":
		return a.moveTo(s.f, []mail.UID{s.uid}, true), true // S: as in the index
	case spamKey:
		i := s.f.indexOf(s.uid)
		next := s.f.UIDAt(i + 1)
		was := s.f.Flags(s.uid).Has(mail.FlagDeleted)
		cmd := a.reportSpam(s.f, []mail.UID{s.uid})
		gone := s.f.indexOf(s.uid) < 0
		if a.prompt != nil || !gone && (was || !s.f.Flags(s.uid).Has(mail.FlagDeleted)) {
			return cmd, true // a question comes first, or nothing was done
		}
		if j := s.f.indexOf(next); next != 0 && j >= 0 {
			return tea.Batch(cmd, a.viewMessage(j)), true
		}
		if gone {
			a.Pop() // the message moved away and was the last one
		}
		return cmd, true
	case "e":
		return a.export(s.f, s.uid), true
	case "|":
		return a.pipe(s.f, s.uid), true
	case "h":
		s.full = !s.full
		s.width = 0
	case "t":
		if s.c != nil {
			return a.takeAddr(&mail.Envelope{From: s.c.parsed.From}), true
		}
	case composeToKey:
		if s.c != nil {
			return a.composeToAddrs(s.f, s.c.parsed.From, s.c.parsed.To), true
		}
	case "y":
		return s.askImages(a), true
	case "z":
		return s.unsubscribe(a), true
	case "]":
		return s.zoomImages(a, 1), true
	case "[":
		return s.zoomImages(a, -1), true
	case "w", "/", "ctrl+w":
		a.Input("Word to search for: ", "", func(a *App, v string) tea.Cmd {
			s.search(a, v)
			return nil
		})
	case "tab":
		if len(s.allLinks) == 0 {
			a.Status("No links in this message")
			return nil, true
		}
		s.linkSel = (s.linkSel + 1) % len(s.allLinks)
		s.showLink(a)
	case "shift+tab":
		if len(s.allLinks) > 0 {
			s.linkSel = (s.linkSel - 1 + len(s.allLinks)) % len(s.allLinks)
			s.showLink(a)
		}
	default:
		if cmd, ok := a.runUserCommand(k); ok {
			return cmd, true
		}
		return nil, false
	}
	s.clamp()
	return nil, true
}

func (s *ViewerScreen) showLink(a *App) {
	url := s.allLinks[s.linkSel]
	for row, l := range s.lines {
		if !slices.Contains(l.hrefs, url) && !slices.ContainsFunc(l.links, func(v vlink) bool { return v.url == url }) {
			continue
		}
		if row < s.top || row >= s.top+s.height {
			s.top = row - s.height/2
			s.clamp()
		}
		break
	}
	head := fmt.Sprintf("Link %d of %d: ", s.linkSel+1, len(s.allLinks))
	const tail = "  (Enter opens)"
	a.Status("%s%s%s", head, a.shortURL(url, len(head)+len(tail)), tail)
}

// shortURL cuts a link for the status line: its start (the site) and as
// much as one line has room for, with other text of used cells beside it.
// A tracking link is longer than the screen is wide.
func (a *App) shortURL(u string, used int) string {
	return msg.Truncate(u, max(30, a.w-used-4), "...")
}

func (s *ViewerScreen) search(a *App, word string) {
	word = strings.ToLower(strings.TrimSpace(word))
	if word == "" {
		return
	}
	for k := 1; k <= len(s.lines); k++ {
		i := (s.top + k) % len(s.lines)
		if s.lines[i].kind == lkImage {
			continue // the cells of a picture are not text
		}
		if strings.Contains(strings.ToLower(msg.StripStyle(s.lines[i].text)), word) {
			s.top = i
			s.clamp()
			return
		}
	}
	a.Status("%q not found", word)
}

func (s *ViewerScreen) clamp() {
	s.top = min(s.top, len(s.lines)-s.height)
	s.top = max(0, s.top)
}

func (s *ViewerScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.top -= 3
	case MouseWheelDown:
		s.top += 3
	case MouseClick, MouseDouble:
		for _, sp := range s.links[s.top+ev.Y] {
			if ev.X >= sp.x0 && ev.X < sp.x1 {
				return a.openURL(sp.url)
			}
		}
		if s.top+ev.Y < len(s.lines) && s.lines[s.top+ev.Y].kind == lkPart {
			if s.c != nil {
				if at := attachedMessages(s.c.parsed); len(at) == 1 && !s.preview {
					return a.viewAttached(at[0], s.f.acct) // the one attached message
				}
				a.Push(newAttachScreen(s.f, s.c))
			}
		}
		if s.top+ev.Y < len(s.lines) && s.lines[s.top+ev.Y].kind == lkUnsub {
			return s.unsubscribe(a)
		}
		if k := s.top + ev.Y; k < len(s.lines) && (s.lines[k].kind == lkPGP || s.lines[k].kind == lkPGPWarn) && s.c != nil {
			if st := s.c.pgp; st != nil && st.encrypted && !st.decrypted && !errors.Is(st.err, pgp.ErrNoSecretKey) {
				if s.preview {
					return a.viewMessage(s.f.indexOf(s.uid))
				}
				return a.decryptTerm(s) // a click tries again
			}
		}
		if s.top+ev.Y < len(s.lines) && s.lines[s.top+ev.Y].kind == lkInvite && s.c != nil {
			_, c := s.c.parsed.Calendar()
			return a.answerInvite(c, s.f.acct)
		}
	}
	s.clamp()
	return nil
}

// openURL opens a link: mailto starts the composer, others the browser.
func (a *App) openURL(u string) tea.Cmd {
	if strings.HasPrefix(strings.ToLower(u), "mailto:") {
		to := u[7:]
		subj := ""
		if i := strings.IndexByte(to, '?'); i >= 0 {
			q := to[i+1:]
			to = to[:i]
			for _, kv := range strings.Split(q, "&") {
				if strings.HasPrefix(strings.ToLower(kv), "subject=") {
					subj = strings.ReplaceAll(kv[8:], "%20", " ")
				}
			}
		}
		return a.Compose(&msg.Draft{To: parseAddrs(to), Subject: subj}, nil)
	}
	browser, open := a.cfg.General.BrowserCommand, a.open
	a.Status("Opening %s", a.shortURL(u, len("Opening ")))
	return func() tea.Msg {
		if err := open(u, browser); err != nil {
			return execDoneMsg{err: err}
		}
		return nil
	}
}

// build lays the message out for a width.
func (s *ViewerScreen) build(a *App, w int) {
	s.width = w
	s.lines = nil
	if s.c == nil {
		return
	}
	p := s.c.parsed
	add := func(kind int, text string) { s.lines = append(s.lines, vline{kind: kind, text: text}) }
	hdr := func(name, value string) {
		if value == "" {
			return
		}
		first := true
		for _, l := range msg.WrapLine(name+": "+value, w-1) {
			if !first {
				l = "    " + l
			}
			s.lines = append(s.lines, vline{kind: lkHeader, text: l, name: map[bool]string{true: name}[first]})
			first = false
		}
	}
	if s.preview {
		s.previewHead(a, w)
	} else {
		s.head(a, w, hdr)
	}
	if note := s.imageNote(a); note != "" {
		add(lkPart, "  "+msg.Truncate(note, max(10, w-3), "..."))
		add(lkBody, "")
	}
	quote := 0
	sig := false
	body := p.Text
	s.hrefs = nil
	if p.Styled != "" {
		body = p.Styled
		s.hrefs = slices.Clip(p.Links) // shortLink adds to it: not into the message
	}
	s.linkLen = a.cfg.LinkLen()
	cut := map[string]int{} // the number of each web address that was cut
	shortLink := func(url string) int {
		if n, ok := cut[url]; ok {
			return n
		}
		s.hrefs = append(s.hrefs, url)
		cut[url] = len(s.hrefs)
		return len(s.hrefs)
	}
	// The pictures by the line of the text they belong to (-1 = before
	// the first line). A line that begins with a picture has its
	// pictures before it, another line after it.
	at := map[int][]*vimage{}
	lead := map[int]bool{}
	var rest []*vimage // after the text: attachments, and pictures with no line
	bodyLines := strings.Split(body, "\n")
	if s.imgs != nil && a.picturesOn() {
		for _, im := range s.imgs.imgs {
			if s.preview && im.attach {
				continue // the preview is the text: Return shows the attachments
			}
			n := im.info.TextLine
			if p.Styled != "" {
				n = im.info.Line
			}
			if n >= len(bodyLines) || im.attach {
				rest = append(rest, im)
				continue
			}
			n = max(-1, n)
			if at[n] == nil {
				lead[n] = im.info.Lead
			}
			at[n] = append(at[n], im)
		}
	}
	pictures := func(n int, group []*vimage, gap bool) int {
		drawn := s.pictureLines(a, group, w)
		for i, l := range drawn {
			// A line of space between the text before and the pictures
			// of the next line: it is a part of the pictures.
			if last := len(s.lines) - 1; i == 0 && gap && last >= 0 && s.lines[last].src > 0 &&
				s.lines[last].kind != lkImage && strings.TrimSpace(msg.StripStyle(s.lines[last].text)) != "" {
				s.lines = append(s.lines, vline{kind: lkImage, src: n + 1})
			}
			l.src = n + 1
			s.lines = append(s.lines, l)
		}
		return len(drawn)
	}
	pictures(-1, at[-1], false)
	for n, raw := range bodyLines {
		if lead[n] {
			// A line of a plain text that is only pictures in Markdown
			// form ("![](https://...)"): the pictures stand for it,
			// once all of them are here. Until then, and for a picture
			// that does not load, the line with its link stays.
			if pictures(n, at[n], true) > 0 && standsForLine(at[n]) {
				continue
			}
		}
		plain := msg.StripStyle(raw)
		if plain == "-- " || plain == "--" {
			sig = true
		}
		quote = msg.QuoteDepth(plain)
		kind := lkBody
		if sig {
			kind = lkSig
		}
		// A long web address shows cut, as a link that opens it whole.
		raw = msg.ShortLinks(strings.ReplaceAll(raw, "\t", "        "), s.linkLen, shortLink)
		lines, links := msg.WrapLinks(raw, w-1)
		for i, l := range lines {
			v := vline{kind: kind, text: l, quote: quote, src: n + 1}
			if links != nil {
				for _, p := range links[i] {
					id := ""
					if p.Cut {
						id = fmt.Sprintf("%d.%d", n, p.N)
					}
					v.links = append(v.links, vlink{text: p.Text, url: p.URL, id: id})
				}
			}
			s.markedLinks(&v)
			s.lines = append(s.lines, v)
		}
		if !lead[n] {
			pictures(n, at[n], false)
		}
	}
	for len(s.lines) > 0 && s.lines[len(s.lines)-1].kind != lkImage &&
		strings.TrimSpace(msg.StripStyle(s.lines[len(s.lines)-1].text)) == "" {
		s.lines = s.lines[:len(s.lines)-1]
	}
	pictures(len(bodyLines), rest, false)
	s.allLinks = p.Links
	if len(s.allLinks) == 0 {
		s.allLinks = msg.FindLinks(p.Text)
	}
	if s.keep {
		// The same text at the top as before the layout changed.
		s.keep = false
		k := s.keepOff
		for i, l := range s.lines {
			if l.src != s.keepSrc || (l.kind == lkImage) != s.keepImg {
				continue
			}
			s.top = i
			if k == 0 {
				break
			}
			k--
		}
	}
}

// head adds the header of the message and the list of its parts.
func (s *ViewerScreen) head(a *App, w int, hdr func(name, value string)) {
	p := s.c.parsed
	add := func(kind int, text string) { s.lines = append(s.lines, vline{kind: kind, text: text}) }
	if s.full {
		for _, l := range strings.Split(strings.TrimRight(p.RawHeader(), "\n"), "\n") {
			name := ""
			if i := strings.Index(l, ":"); i > 0 {
				name = l[:i]
			}
			for j, wl := range msg.WrapLine(l, w-1) {
				if j > 0 {
					wl, name = "    "+wl, ""
				}
				s.lines = append(s.lines, vline{kind: lkHeader, text: wl, name: name})
			}
		}
	} else {
		if !p.Date.IsZero() {
			hdr("Date", p.Date.Local().Format("Mon, 2 Jan 2006 15:04:05 -0700"))
		}
		hdr("From", mail.FormatDisplay(p.From))
		if len(p.ReplyTo) > 0 && mail.FormatDisplay(p.ReplyTo) != mail.FormatDisplay(p.From) {
			hdr("Reply-To", mail.FormatDisplay(p.ReplyTo))
		}
		hdr("To", mail.FormatDisplay(p.To))
		hdr("Cc", mail.FormatDisplay(p.Cc))
		hdr("Subject", p.Subject)
	}
	add(lkBody, "")
	s.pgpHead(a, w) // signed or encrypted (pgp.go)
	if note := s.unsubNote(a); note != "" {
		// The message is from a mailing list (unsub.go).
		add(lkUnsub, "  "+msg.Truncate(note, max(10, w-3), "..."))
		add(lkBody, "")
	}
	s.inviteHead(a, w) // calendar data: an invitation (calendar.go)
	if len(p.Attachments) > 0 {
		var rows []string
		if p.Body != nil {
			lines := strings.Count(p.Text, "\n") + 1
			rows = append(rows, fmt.Sprintf("%-4s Shown  %6d lines  Text", p.Body.ID, lines))
		}
		for _, at := range p.Attachments {
			rows = append(rows, fmt.Sprintf("%-4s OK     %11s  %s", at.ID, humanSize(int64(len(at.Body))), describePart(at)))
		}
		s.box(a, "Parts/Attachments", rows, w)
		if n := len(attachedMessages(p)); n > 0 {
			// A click on the line opens the message, or the list.
			note := plural2(n, "[ Attached message: > and Return open it ]", "[ %d attached messages: > and Return open one ]")
			add(lkPart, "  "+msg.Truncate(note, max(10, w-3), "..."))
		}
		add(lkBody, "")
	}
}

// previewHead is the top of a preview: no header (the index line has the
// sender and the subject), and one line that tells what the full view
// has more.
func (s *ViewerScreen) previewHead(a *App, w int) {
	p := s.c.parsed
	var more []string
	if n := len(p.Attachments); n > 0 {
		more = append(more, plural2(n, "1 attachment", "%d attachments"))
	}
	if n := s.previewHidden(a); n > 0 {
		more = append(more, plural2(n, "1 picture", "%d pictures"))
	}
	if len(more) > 0 {
		note := "[ " + strings.Join(more, ", ") + ": Return opens the message ]"
		s.lines = append(s.lines, vline{kind: lkPart, text: "  " + msg.Truncate(note, max(10, w-3), "...")}, vline{kind: lkBody})
	}
	s.pgpHead(a, w)
}

// previewHidden counts the pictures in the text that the preview will
// not show: those on the web that web_images does not let it load. The
// others come by themselves when the message stays in the preview.
func (s *ViewerScreen) previewHidden(a *App) int {
	if !a.picturesOn() || s.c == nil {
		return 0
	}
	set := s.c.imgs
	if set == nil {
		set = newImageSet(s.c.parsed)
	}
	mode := a.cfg.General.WebImages
	if mode == "always" || (mode != "never" && set.asked) {
		return 0
	}
	return set.count(imgWait, true)
}

// box adds a line-drawn box (DEC line drawing on a VT terminal).
func (s *ViewerScreen) box(a *App, title string, rows []string, w int) {
	b := a.th.Border
	inner := msg.Width(title) + 2
	for _, r := range rows {
		inner = max(inner, msg.Width(a.th.T(r)))
	}
	inner = min(inner, max(10, w-6))
	top := "  " + b.TopLeft + b.Top + " " + title + " " + strings.Repeat(b.Top, max(0, inner-msg.Width(title)-1)) + b.TopRight
	s.lines = append(s.lines, vline{kind: lkBoxTop, text: top})
	for _, r := range rows {
		s.lines = append(s.lines, vline{kind: lkBox, text: r, width: inner})
	}
	s.lines = append(s.lines, vline{kind: lkBoxTop, text: "  " + b.BottomLeft + strings.Repeat(b.Bottom, inner+2) + b.BottomRight})
}

func describePart(p *msg.Part) string {
	t := p.Type
	kind := strings.ToUpper(t[:1]) + t[1:strings.IndexByte(t+"/", '/')]
	sub := strings.ToUpper(t[strings.IndexByte(t+"/", '/')+1:])
	desc := kind
	if sub != "" {
		desc += "/" + sub
	}
	if n := p.Name(); n != "" {
		desc += fmt.Sprintf(", %q", n)
	}
	if p.Info != "" {
		desc += " (" + p.Info + ")"
	}
	return desc
}

func (s *ViewerScreen) View(a *App, w, h int) []string {
	s.height = h
	th := a.th
	if s.err != nil {
		return []string{"", "  " + th.Error.Render(th.T("Cannot fetch message: "+s.err.Error()))}
	}
	if s.c == nil {
		return []string{"", centered("[Fetching message...]", w)}
	}
	if s.width != 0 && s.linkLen != a.cfg.LinkLen() {
		s.rebuild() // Setup changed link-length
	}
	if s.width != w {
		s.build(a, w)
	}
	s.clamp()
	s.links = map[int][]linkSpan{}
	var sel string
	if s.linkSel >= 0 && s.linkSel < len(s.allLinks) {
		sel = s.allLinks[s.linkSel]
	}
	out := make([]string, 0, h)
	for i := s.top; i < min(len(s.lines), s.top+h); i++ {
		out = append(out, s.renderLine(a, i, sel))
	}
	return out
}

func (s *ViewerScreen) renderLine(a *App, row int, selLink string) string {
	th := a.th
	l := s.lines[row]
	text := th.T(l.text)
	switch l.kind {
	case lkHeader:
		if l.name != "" && strings.HasPrefix(text, l.name+":") {
			return th.HeaderName.Render(l.name+":") + th.HeaderValue.Render(text[len(l.name)+1:])
		}
		return th.HeaderValue.Render(text)
	case lkPart, lkUnsub, lkInvite, lkPGP:
		return th.Section.Render(text)
	case lkPGPWarn:
		return th.Error.Render(text)
	case lkRule, lkBoxTop:
		return th.Rule.Render(text)
	case lkBox:
		b := th.Border
		return "  " + th.Rule.Render(b.Left) + " " + th.Section.Render(msg.Pad(text, l.width)) + " " + th.Rule.Render(b.Right)
	case lkImage:
		return l.text
	}
	base := th.QuoteStyle(l.quote)
	if l.kind == lkSig {
		base = th.Signature
	}
	var b strings.Builder
	x, links := 0, l.links
	for _, r := range msg.StyleRuns(l.text) {
		t := th.T(r.Text)
		if url := s.href(r.Link); url != "" {
			s.renderLink(a, &b, row, x, t, r, url, selLink)
		} else {
			links = s.renderRun(a, &b, row, x, t, th.RunStyle(base, r.Style), selLink, links)
		}
		x += msg.Width(t)
	}
	return b.String()
}

// href returns where link n of the styled text goes; "" for no link.
func (s *ViewerScreen) href(n int) string {
	if n < 1 || n > len(s.hrefs) {
		return ""
	}
	return s.hrefs[n-1]
}

// markedLinks notes where the links go that the text of a line marks
// (the text of an <a>). A web address in that text is a part of the link:
// it does not open on its own.
func (s *ViewerScreen) markedLinks(v *vline) {
	if !msg.HasLink(v.text) {
		return
	}
	rest := v.links
	var keep []vlink
	for _, r := range msg.StyleRuns(v.text) {
		url := s.href(r.Link)
		if url != "" && !slices.Contains(v.hrefs, url) {
			v.hrefs = append(v.hrefs, url)
		}
		for pos := 0; len(rest) > 0; rest = rest[1:] {
			i := strings.Index(r.Text[pos:], rest[0].text)
			if i < 0 {
				break
			}
			pos += i + len(rest[0].text)
			if url == "" {
				keep = append(keep, rest[0])
			}
		}
	}
	v.links = append(keep, rest...)
}

// renderLink draws text that is a link (the text of an <a>), from column
// x: a link, or a button when the mail draws it as one. The terminal
// gets the link too (OSC 8), so its own way to open a link works.
func (s *ViewerScreen) renderLink(a *App, b *strings.Builder, row, x int, text string, r msg.Run, url, selLink string) {
	th := a.th
	button := r.Style&msg.Button != 0
	st := th.Link
	if button {
		st = th.Button
	}
	st = th.RunStyle(st, r.Style)
	if !th.VT {
		st = st.Hyperlink(url, "id=n"+strconv.Itoa(r.Link)) // one id: the terminal joins the lines of a link
	}
	switch {
	case url != selLink:
	case button:
		st = st.Reverse(!st.GetReverse()).Underline(true)
	default:
		st = st.Reverse(true)
	}
	b.WriteString(st.Render(text))
	s.links[row] = append(s.links[row], linkSpan{x, x + msg.Width(text), url})
}

// renderRun draws text in one style, with its links, from column x. It
// returns the links of the line that come after this text.
func (s *ViewerScreen) renderRun(a *App, b *strings.Builder, row, x int, text string, st lipgloss.Style, selLink string, links []vlink) []vlink {
	th := a.th
	last := 0
	for n := 0; n < len(links); n++ {
		l := links[n]
		part := th.T(l.text)
		i := strings.Index(text[last:], part)
		if part == "" || i < 0 {
			continue // in a later run
		}
		i += last
		b.WriteString(st.Render(text[last:i]))
		x0 := x + msg.Width(text[:i])
		s.links[row] = append(s.links[row], linkSpan{x0, x0 + msg.Width(part), l.url})
		ls := th.Link
		switch {
		case th.VT:
		case l.id != "":
			ls = ls.Hyperlink(l.url, "id="+l.id) // the terminal joins the parts
		default:
			ls = ls.Hyperlink(l.url)
		}
		if l.url == selLink {
			ls = ls.Reverse(true)
		}
		b.WriteString(ls.Render(part))
		last = i + len(part)
		links, n = links[n+1:], -1
	}
	b.WriteString(st.Render(text[last:]))
	return links
}

func (s *ViewerScreen) Help() string { return helpViewer }
