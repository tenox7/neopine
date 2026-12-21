package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// The filter of the index: the / key. While the user types, the index
// shows only the messages that have the text in their sender, recipients
// or subject. Return keeps the filter and asks the server too, which also
// looks in the text of the messages. / again changes the filter; an empty
// text, or Esc in the index, ends it.
//
// A filter only changes what the index shows. The commands work on what
// it shows, as always: D on the message under the cursor, X on the
// messages that show as deleted. The counts of the folder stay whole.

// filter is the filter of a folder.
type filter struct {
	text string // as the user typed it
	low  string // in lower case, for the match
	// hits: what the server found. nil: it was not asked, or did not
	// answer yet.
	hits map[mail.UID]bool
}

// matchEnv tells whether a header has the text (lower case) in its
// subject, sender or recipients.
func matchEnv(e *mail.Envelope, low string) bool {
	if e == nil {
		return false
	}
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), low) }
	return has(e.Subject) || has(mail.FormatDisplay(e.From)) || has(mail.FormatDisplay(e.To)) || has(mail.FormatDisplay(e.Cc))
}

// passes tells whether the filter lets a message into the view.
func (f *Folder) passes(u mail.UID) bool {
	fl := f.filter
	return fl == nil || fl.hits[u] || matchEnv(f.envs[u], fl.low)
}

// SetFilter puts a filter on the folder, or with "" takes it off. The
// cursor stays on its message when the message still shows.
func (f *Folder) SetFilter(text string) {
	text = strings.TrimSpace(text)
	switch {
	case text == "" && f.filter == nil, f.filter != nil && f.filter.text == text:
		return
	case text == "":
		f.putFilter(nil)
	default:
		f.putFilter(&filter{text: text, low: strings.ToLower(text)})
	}
}

// putFilter makes fl the filter (nil: none) and lays the view out again.
func (f *Folder) putFilter(fl *filter) {
	uid := f.UIDAt(f.cur)
	f.filter = fl
	f.resort()
	if i := f.indexOf(uid); i >= 0 {
		f.cur = i
	} else {
		f.cur = f.firstInteresting()
	}
}

// needFolder returns every message of the folder whose header is
// missing, and marks them pending. A filter needs all headers: it
// cannot match what is not loaded.
func (f *Folder) needFolder() []mail.UID {
	var out []mail.UID
	for _, uid := range f.state.UIDs {
		if !f.hidden[uid] && f.envs[uid] == nil && !f.pending[uid] {
			f.pending[uid] = true
			out = append(out, uid)
		}
	}
	return out
}

// total is the number of messages of the folder that a filter could
// show: all but the ones whose move waits.
func (f *Folder) total() int {
	n := 0
	for _, uid := range f.state.UIDs {
		if !f.hidden[uid] {
			n++
		}
	}
	return n
}

// filterLine tells about the filter in the status line.
func (f *Folder) filterLine() string {
	fl := f.filter
	if fl == nil {
		return ""
	}
	if f.Count() == 0 {
		return fmt.Sprintf("No message has %q. / changes the filter, Esc ends it", fl.text)
	}
	return fmt.Sprintf("Filter %q: %d of %s. / changes it, Esc ends it", fl.text, f.Count(), count(f.total()))
}

// filterIndex is the / key of the index.
func (a *App) filterIndex(f *Folder) tea.Cmd {
	if f == nil {
		return nil
	}
	old := f.filter
	initial := ""
	if old != nil {
		initial = old.text
	}
	p := a.Input("Filter: ", initial, func(a *App, v string) tea.Cmd {
		if a.folder != f {
			return nil // another folder opened meanwhile
		}
		f.SetFilter(v)
		fl := f.filter
		if fl == nil {
			if old != nil {
				a.Status("Filter off: %s", count(f.Count()))
			}
			return nil
		}
		a.Status("%s", f.filterLine())
		if fl.hits != nil {
			return nil // the same text as before: the server answered already
		}
		// The server looks in the text of the messages too.
		ac, name, word := f.acct, f.name, fl.text
		return func() tea.Msg {
			ctx, cancel := ctxT()
			defer cancel()
			uids, err := ac.Store.Search(ctx, name, mail.Query{Text: word})
			return searchDoneMsg{word: word, uids: uids, err: err, filter: f}
		}
	})
	p.Note = "The index shows the messages with this text in the sender, recipients or subject. Return also searches the text of the messages. No text: all messages."
	p.OnChange = func(a *App, v string) {
		if a.folder == f {
			f.SetFilter(v)
		}
	}
	done := p.Done
	p.Done = func(a *App, v string, ok bool) tea.Cmd {
		if !ok && a.folder == f {
			f.putFilter(old) // cancelled: as it was
		}
		return done(a, v, ok)
	}
	return nil
}

// filterAnswer takes the answer of the server for a filter.
func (a *App) filterAnswer(m searchDoneMsg) {
	f := m.filter
	if a.folder != f || f.filter == nil || f.filter.text != m.word {
		return // the filter changed or ended meanwhile
	}
	if m.err != nil {
		a.Error("The server did not search (the filter has senders and subjects only): %s", msg.SanitizeLine(m.err.Error()))
		return
	}
	hits := make(map[mail.UID]bool, len(m.uids))
	for _, u := range m.uids {
		hits[u] = true
	}
	fl := *f.filter
	fl.hits = hits
	f.putFilter(&fl)
	if a.prompt == nil {
		a.Status("%s", f.filterLine())
	}
}

// endFilter takes the filter off (Esc in the index). It tells whether
// there was one.
func (a *App) endFilter(f *Folder) bool {
	if f == nil || f.filter == nil {
		return false
	}
	f.SetFilter("")
	a.Status("Filter off: %s", count(f.Count()))
	return true
}
