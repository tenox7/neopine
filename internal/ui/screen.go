package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Screen is one full-screen view: main menu, index, message text, composer
// and so on. The App draws the title bar, status line and key menu around
// the body that a screen draws.
type Screen interface {
	// Title is the screen name in the title bar, e.g. "MESSAGE INDEX".
	Title() string
	// Info is the right part of the title bar.
	Info(a *App) string
	// Keys is the key menu; more than 12 keys make pages (O OTHER CMDS).
	Keys(a *App) []Key
	// HandleKey handles a key; k is normalized (single letters lower case).
	// handled=false passes the key on to the global commands.
	HandleKey(a *App, k string, msg tea.KeyPressMsg) (cmd tea.Cmd, handled bool)
	// Update gets every message that is not a key.
	Update(a *App, msg tea.Msg) tea.Cmd
	// View draws the body: at most h lines of at most w cells.
	View(a *App, w, h int) []string
	// Mouse handles a mouse event in body coordinates.
	Mouse(a *App, ev MouseEvent) tea.Cmd
	// Cursor is where the terminal cursor goes, in body coordinates.
	Cursor(a *App) (x, y int, ok bool)
	// Fetch runs after every update, to load what the screen shows.
	Fetch(a *App) tea.Cmd
	// Help is the help text for the screen.
	Help() string
}

// baseScreen gives screens default no-op methods.
type baseScreen struct{}

func (baseScreen) Info(*App) string                                        { return "" }
func (baseScreen) Keys(*App) []Key                                         { return nil }
func (baseScreen) HandleKey(*App, string, tea.KeyPressMsg) (tea.Cmd, bool) { return nil, false }
func (baseScreen) Update(*App, tea.Msg) tea.Cmd                            { return nil }
func (baseScreen) Mouse(*App, MouseEvent) tea.Cmd                          { return nil }
func (baseScreen) Cursor(*App) (int, int, bool)                            { return 0, 0, false }
func (baseScreen) Fetch(*App) tea.Cmd                                      { return nil }
func (baseScreen) Help() string                                            { return helpGeneral }

// Key is one entry of the key menu.
type Key struct {
	Label string // what is shown: "?", "^X", "Spc"
	Name  string // "Help"
	Bind  string // the key string sent when clicked; default from Label
	Off   bool   // shown dimmed / empty slot
}

// K makes a key menu entry.
func K(label, name string) Key { return Key{Label: label, Name: name} }

// bind returns the key string a click on this entry sends.
func (k Key) bind() string {
	if k.Bind != "" {
		return k.Bind
	}
	switch k.Label {
	case "Spc":
		return "space"
	case "Ret", "RETURN":
		return "enter"
	case "Tab", "TAB":
		return "tab"
	case "Del":
		return "delete"
	case "Esc":
		return "esc"
	}
	if len(k.Label) == 2 && k.Label[0] == '^' {
		c := k.Label[1]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		return "ctrl+" + string(c)
	}
	if len(k.Label) == 1 {
		c := k.Label[0]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		return string(c)
	}
	return k.Label
}

// MouseKind is what the mouse did.
type MouseKind int

const (
	MouseClick MouseKind = iota
	MouseDouble
	MouseRightClick
	MouseWheelUp
	MouseWheelDown
)

// MouseEvent is a mouse event in body coordinates.
type MouseEvent struct {
	X, Y int
	Kind MouseKind
}

// clickTracker turns two quick clicks on one cell into a double click.
type clickTracker struct {
	x, y int
	at   time.Time
}

func (c *clickTracker) click(x, y int) MouseKind {
	now := time.Now()
	kind := MouseClick
	if x == c.x && y == c.y && now.Sub(c.at) < 400*time.Millisecond {
		kind = MouseDouble
		now = time.Time{}
	}
	c.x, c.y, c.at = x, y, now
	return kind
}
