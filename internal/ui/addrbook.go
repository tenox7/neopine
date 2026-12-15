package ui

import (
	"fmt"
	"github.com/tenox7/neopine/internal/mail"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/msg"
)

// AddrBookScreen is Pine's ADDRESS BOOK.
type AddrBookScreen struct {
	baseScreen
	sel    int
	top    int
	h      int
	pick   func(a *App, addr string) tea.Cmd // select mode (from the composer)
	filter string
}

func newAddrBook(pick func(a *App, addr string) tea.Cmd) *AddrBookScreen {
	return &AddrBookScreen{pick: pick}
}

func (s *AddrBookScreen) Title() string {
	if s.pick != nil {
		return "SELECT ADDRESS"
	}
	return "ADDRESS BOOK"
}

func (s *AddrBookScreen) entries(a *App) []*addrbook.Entry {
	if a.book == nil {
		return nil
	}
	if s.filter == "" {
		return a.book.Entries
	}
	return a.book.Complete(s.filter)
}

func (s *AddrBookScreen) Info(a *App) string {
	n := len(s.entries(a))
	path := ""
	if a.book != nil {
		path = a.book.Path()
	}
	return fmt.Sprintf("%s  %d entr%s", path, n, map[bool]string{true: "y", false: "ies"}[n == 1])
}

func (s *AddrBookScreen) Keys(a *App) []Key {
	if s.pick != nil {
		return []Key{K("?", "Help"), K("<", "Cancel"), K("S", "[Select]"), K("P", "Prev"), K("N", "Next"), K("W", "WhereIs"), K("A", "AddNew")}
	}
	return []Key{
		K("?", "Help"), K("<", "Main Menu"), K(">", "[Edit]"), K("P", "PrevEntry"),
		K("N", "NextEntry"), K("-", "PrevPage"), K("Spc", "NextPage"), K("A", "AddNew"),
		K("D", "Delete"), K("C", "ComposeTo"), K("W", "WhereIs"),
	}
}

func (s *AddrBookScreen) current(a *App) *addrbook.Entry {
	es := s.entries(a)
	if s.sel < 0 || s.sel >= len(es) {
		return nil
	}
	return es[s.sel]
}

func (s *AddrBookScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	n := len(s.entries(a))
	switch k {
	case "up", "p", "k":
		s.sel = max(0, s.sel-1)
	case "down", "n", "j":
		s.sel = min(n-1, s.sel+1)
	case "-", "pgup":
		s.sel = max(0, s.sel-s.h)
	case "space", "pgdown":
		s.sel = min(n-1, s.sel+s.h)
	case "<", ",", "esc", "left":
		if s.filter != "" {
			s.filter = ""
			return nil, true
		}
		a.Pop()
	case "enter", ">", "s", "e", "v":
		e := s.current(a)
		if e == nil {
			return nil, true
		}
		if s.pick != nil && k != "e" {
			a.Pop()
			return s.pick(a, e.Address()), true
		}
		return s.edit(a, e), true
	case "a":
		return s.edit(a, nil), true
	case "d":
		if s.pick != nil {
			return nil, false
		}
		e := s.current(a)
		if e == nil {
			return nil, true
		}
		a.Ask(fmt.Sprintf("Really delete %q from the address book?", e.Nick), "", func(a *App) tea.Cmd {
			a.book.Remove(e)
			if err := a.book.Save(); err != nil {
				a.Error("%v", err)
			} else {
				a.Status("Entry %q deleted", e.Nick)
			}
			return nil
		})
	case "c":
		e := s.current(a)
		if e == nil {
			return nil, true
		}
		return a.Compose(&msg.Draft{To: parseAddrs(e.Address())}, nil), true
	case "w", "/":
		a.Input("Search address book for: ", s.filter, func(a *App, v string) tea.Cmd {
			s.filter = strings.TrimSpace(v)
			s.sel = 0
			if len(s.entries(a)) == 0 {
				a.Status("No entries match %q", s.filter)
				s.filter = ""
			}
			return nil
		})
	default:
		return nil, false
	}
	return nil, true
}

// edit asks for each field of an entry in turn (nil = new entry).
func (s *AddrBookScreen) edit(a *App, e *addrbook.Entry) tea.Cmd {
	if a.book == nil {
		a.Error("No address book")
		return nil
	}
	old := e
	ne := &addrbook.Entry{}
	if e != nil {
		*ne = *e
	}
	a.Input("Nickname: ", ne.Nick, func(a *App, v string) tea.Cmd {
		ne.Nick = strings.TrimSpace(v)
		a.Input("Fullname (Last, First): ", ne.FullName, func(a *App, v string) tea.Cmd {
			ne.FullName = strings.TrimSpace(v)
			a.Input("Address (more than one makes a list): ", strings.Join(ne.Addrs, ", "), func(a *App, v string) tea.Cmd {
				ne.Addrs = nil
				for _, p := range mail.SplitList(v) { // "Doe, J" <j@x> is one
					if p = strings.TrimSpace(p); p != "" {
						ne.Addrs = append(ne.Addrs, p)
					}
				}
				if len(ne.Addrs) == 0 {
					a.Error("No address given; entry not saved")
					return nil
				}
				a.Input("Comment: ", ne.Comment, func(a *App, v string) tea.Cmd {
					ne.Comment = strings.TrimSpace(v)
					if old != nil {
						a.book.Remove(old)
					}
					a.book.Add(ne)
					if err := a.book.Save(); err != nil {
						a.Error("%v", err)
					} else {
						a.Status("Address book entry %q saved", ne.Nick)
					}
					return nil
				})
				return nil
			})
			return nil
		})
		return nil
	})
	return nil
}

func (s *AddrBookScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	n := len(s.entries(a))
	switch ev.Kind {
	case MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case MouseWheelDown:
		s.sel = min(n-1, s.sel+1)
	case MouseClick, MouseDouble:
		i := s.top + ev.Y - 2
		if i >= 0 && i < n {
			s.sel = i
			if ev.Kind == MouseDouble {
				cmd, _ := s.HandleKey(a, "enter", tea.KeyPressMsg{})
				return cmd
			}
		}
	}
	return nil
}

func (s *AddrBookScreen) View(a *App, w, h int) []string {
	th := a.th
	es := s.entries(a)
	s.h = h - 2
	out := []string{""}
	if s.filter != "" {
		out[0] = th.Dim.Render(fmt.Sprintf("  Showing entries matching %q (< shows all)", s.filter))
	}
	nw, fw := 12, max(10, (w-14)*2/5)
	head := fmt.Sprintf("  %-*s %-*s %s", nw, "Nickname", fw, "Fullname", "Address")
	out = append(out, th.Section.Render(msg.Truncate(head, w, "")))
	if len(es) == 0 {
		return append(out, "", centered("[Address book is empty. A adds an entry; T in the index takes a sender's address.]", w))
	}
	// The list may have changed (a filter, a removed entry): keep the
	// selection on it.
	s.sel = min(max(0, s.sel), len(es)-1)
	s.h = max(1, s.h)
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	s.top = max(0, s.top)
	for i := s.top; i < min(len(es), s.top+s.h); i++ {
		e := es[i]
		addr := strings.Join(e.Addrs, ", ")
		if e.IsList() {
			addr = "DISTRIBUTION LIST: " + addr
		}
		line := "  " + msg.Pad(th.T(e.Nick), nw) + " " + msg.Pad(th.T(e.FullName), fw) + " " + th.T(addr)
		line = msg.Truncate(line, w, th.Icons.More)
		if i == s.sel {
			line = th.Selected.Render(msg.Pad(line, w))
		}
		out = append(out, line)
	}
	return out
}

func (s *AddrBookScreen) Help() string { return helpAddrBook }
