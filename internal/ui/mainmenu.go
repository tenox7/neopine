package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/msg"
)

type menuItem struct {
	key, name, desc string
}

var mainItems = []menuItem{
	{"?", "HELP", "Get help using NeoPine"},
	{"C", "COMPOSE MESSAGE", "Compose and send a message"},
	{"I", "MESSAGE INDEX", "View messages in current folder"},
	{"L", "FOLDER LIST", "Select a folder to view"},
	{"F", "SEARCH", "Find messages in all folders"},
	{"A", "ADDRESS BOOK", "Update address book"},
	{"B", "BACKUP", "Copy all mail into files"},
	{"S", "SETUP", "Configure NeoPine options and accounts"},
	{"Q", "QUIT", "Leave the NeoPine program"},
}

// MainMenu is Pine's main menu.
type MainMenu struct {
	baseScreen
	sel  int
	rows map[int]int // body row -> item
}

func newMainMenu() *MainMenu { return &MainMenu{sel: 2} }

func (s *MainMenu) Title() string { return "MAIN MENU" }

func (s *MainMenu) Info(a *App) string { return folderInfo(a) }

// folderInfo is the "Folder: INBOX  12 Messages" title bar text.
func folderInfo(a *App) string {
	f := a.folder
	if f == nil {
		if ac := a.Account(); ac != nil && ac.Connecting {
			return "Connecting..."
		}
		return "No folder open"
	}
	n := f.Count()
	if n == 0 {
		return fmt.Sprintf("Folder: %s  No Messages", f.name)
	}
	return fmt.Sprintf("Folder: %s  %d Message%s", f.name, n, plural(n))
}

func (s *MainMenu) Keys(a *App) []Key {
	short := map[string]string{"?": "Help", "C": "Compose", "I": "Index", "L": "Folders", "F": "Search", "A": "AddrBook", "B": "Backup", "S": "Setup", "Q": "Quit"}
	return []Key{
		K("?", "Help"), {Label: ">", Name: "[" + short[mainItems[s.sel].key] + "]", Bind: "enter"},
		K("P", "PrevCmd"), K("N", "NextCmd"),
		K("G", "GotoFldr"), K("Q", "Quit"),
	}
}

func (s *MainMenu) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k {
	case "up", "p", "ctrl+p", "k":
		s.sel = (s.sel + len(mainItems) - 1) % len(mainItems)
	case "down", "n", "ctrl+n", "j", "tab":
		s.sel = (s.sel + 1) % len(mainItems)
	case "enter", ">", "right", ".":
		return s.choose(a, s.sel), true
	case "b":
		a.Push(newBackupScreen(a))
	case "f":
		return a.searchPrompt(), true
	case "g":
		return a.gotoFolder(), true
	case "<", ",", "esc":
		return nil, true
	default:
		return nil, false
	}
	return nil, true
}

// choose runs menu item i. BACKUP and SEARCH are commands of this screen
// (and F of the folder list): B and F are other keys in the index.
func (s *MainMenu) choose(a *App, i int) tea.Cmd {
	switch mainItems[i].key {
	case "B":
		a.Push(newBackupScreen(a))
		return nil
	case "F":
		return a.searchPrompt()
	}
	return a.globalKey(strings.ToLower(mainItems[i].key))
}

func (s *MainMenu) Mouse(a *App, ev MouseEvent) tea.Cmd {
	i, ok := s.rows[ev.Y]
	switch {
	case ev.Kind == MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case ev.Kind == MouseWheelDown:
		s.sel = min(len(mainItems)-1, s.sel+1)
	case ok && ev.Kind == MouseClick && s.sel == i, ok && ev.Kind == MouseDouble:
		s.sel = i
		return s.choose(a, i)
	case ok:
		s.sel = i
	}
	return nil
}

func (s *MainMenu) View(a *App, w, h int) []string {
	th := a.th
	lines := make([]string, 0, h)
	s.rows = map[int]int{}
	gap := h >= 2*len(mainItems)+6
	lines = append(lines, "")
	if h > 18 {
		lines = append(lines, "")
	}
	indent := max(2, (w-60)/2)
	for i, it := range mainItems {
		if gap {
			lines = append(lines, "")
		}
		icon := ""
		if th.Emoji {
			icon = th.Icons.Menu[strings.ToLower(it.key)]
			icon = msg.Pad(icon, 3)
		}
		text := fmt.Sprintf("%-5s %s%-18s -  %s", it.key, icon, it.name, it.desc)
		text = msg.Truncate(text, w-indent, "")
		row := strings.Repeat(" ", indent)
		if i == s.sel {
			row += th.Selected.Render(text)
		} else {
			row += th.MenuKey.Render(fmt.Sprintf("%-5s", it.key)) + th.MenuText.Render(text[5:])
		}
		s.rows[len(lines)] = i
		lines = append(lines, row)
	}
	lines = append(lines, "", "")
	// The last lines: a warning when the composer cannot check
	// spelling, then the foot.
	note := a.spellNote()
	last := h - 2
	if note != "" {
		last--
	}
	// Account status, below the menu.
	for _, ac := range a.accounts {
		if len(lines) >= last {
			break
		}
		st := "connected"
		switch {
		case ac.Connecting:
			st = "connecting..."
		case ac.Err != nil:
			st = "error: " + ac.Err.Error()
		case !ac.Connected:
			st = "not connected"
		}
		icon := ""
		if th.Emoji {
			icon = th.Icons.Account + " "
		}
		line := fmt.Sprintf("%s%s <%s> (%s): %s", icon, ac.Name(), ac.where(), ac.Cfg.Type, st)
		lines = append(lines, strings.Repeat(" ", indent)+th.Dim.Render(msg.Truncate(th.T(line), w-indent, th.Icons.More)))
	}
	for len(lines) < last {
		lines = append(lines, "")
	}
	for note != "" && len(lines) > last && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // a small screen: the warning takes an empty line
	}
	if note != "" {
		lines = append(lines, middle(th.Bold, msg.Truncate(th.T(note), w-2, th.Icons.More), w))
	}
	foot := "NeoPine — a tribute to Pine and Alpine (University of Washington, Eduardo Chappa)."
	if msg.Width(foot) > w-4 {
		foot = "NeoPine — a tribute to Pine and Alpine."
	}
	lines = append(lines, middle(th.Dim, msg.Truncate(th.T(foot), w-2, th.Icons.More), w))
	return lines
}

func (s *MainMenu) Help() string { return helpMain }

// middle puts a text in a style in the middle of a line of w cells. The
// place comes from the text alone: the color codes of the style have no
// width on the screen.
func middle(st lipgloss.Style, text string, w int) string {
	return strings.Repeat(" ", max(0, (w-msg.Width(text))/2)) + st.Render(text)
}
