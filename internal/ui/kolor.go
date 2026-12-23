package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

// KolorScreen is Kolor of Setup, as in Pine: the colors of the things on
// the screen, and the look (modern, alpine, vt). The colors are the
// [theme] table of the config; they show in the modern look.
type KolorScreen struct {
	baseScreen
	sel, top, h int         // line 0 is the look, line i+1 is ColorItems[i]
	rows        map[int]int // body row -> line
}

// item returns the thing of the selected line; ok = false: the line of
// the look.
func (s *KolorScreen) item() (it ColorItem, ok bool) {
	if s.sel < 1 || s.sel > len(ColorItems) {
		return it, false
	}
	return ColorItems[s.sel-1], true
}

func newKolorScreen() *KolorScreen { return &KolorScreen{} }

func (s *KolorScreen) Title() string { return "SETUP KOLOR" }

func (s *KolorScreen) Info(a *App) string { return "Look: " + a.th.Name }

func (s *KolorScreen) Keys(a *App) []Key {
	return []Key{K("?", "Help"), K("E", "Exit Kolor"), K("C", "[Change]"), K("D", "Default"),
		K("P", "Prev"), K("N", "Next"), K("L", "Look"), K("R", "ResetAll")}
}

// setColor sets one color of the [theme] table ("" = the look's own),
// shows it at once and saves the config.
func (a *App) setColor(key, value string) {
	migrateColors(a.cfg)
	if value == "" {
		delete(a.cfg.Theme, key)
	} else {
		if a.cfg.Theme == nil {
			a.cfg.Theme = config.ThemeOverride{}
		}
		a.cfg.Theme[key] = value
	}
	a.applyColors()
}

// applyColors shows the colors of the config at once and saves it.
func (a *App) applyColors() {
	a.th = a.newTheme(a.th.Name)
	if err := a.cfg.Save(); err != nil {
		a.Error("Cannot save the config: %v", err)
	}
}

// migrateColors writes the old names of the [theme] table (accent, quote,
// header, link: one color for some things) as the names of today.
func migrateColors(cfg *config.Config) {
	for old, keys := range oldColorKeys {
		v, ok := cfg.Theme[old]
		if !ok {
			continue
		}
		delete(cfg.Theme, old)
		if _, good := ParseColor(v); !good {
			continue
		}
		for _, k := range keys {
			if _, set := cfg.Theme[k]; !set {
				cfg.Theme[k] = v
			}
		}
	}
}

func (s *KolorScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	n := len(ColorItems) + 1
	page := max(1, s.h-1)
	it, isItem := s.item()
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.sel = max(0, s.sel-1)
	case "down", "n", "j", "ctrl+n", "tab":
		s.sel = min(n-1, s.sel+1)
	case "space", "pgdown", "+", "ctrl+v":
		s.sel = min(n-1, s.sel+page)
	case "-", "pgup", "ctrl+y":
		s.sel = max(0, s.sel-page)
	case "home":
		s.sel = 0
	case "end":
		s.sel = n - 1
	case "enter", "c", ">":
		if !isItem {
			return chooseTheme(a), true
		}
		if !a.th.Color {
			a.Error("The %s look has no colors. L changes the look", a.th.Name)
			return nil, true
		}
		a.Push(newColorPicker(a, it))
	case "d":
		if !isItem {
			// The look the terminal gets when the config names none.
			a.cfg.General.UI = "auto"
			a.applyColors()
			a.Status("Look: auto (from the terminal). It shows at the next start")
			return nil, true
		}
		a.setColor(it.Key+"_fg", "")
		a.setColor(it.Key+"_bg", "")
		a.Status("%s: the colors of the look", it.Label)
	case "r":
		if len(a.cfg.Theme) == 0 {
			a.Status("All colors are the colors of the look")
			return nil, true
		}
		a.Ask("Set all colors back to the colors of the look?", "n", func(a *App) tea.Cmd {
			a.cfg.Theme = nil
			a.applyColors()
			a.Status("All colors are the colors of the look again")
			return nil
		})
	case "l":
		return chooseTheme(a), true
	case "e", "<", ",", "esc":
		a.Pop()
	default:
		return nil, false
	}
	return nil, true
}

func (s *KolorScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case MouseWheelDown:
		s.sel = min(len(ColorItems), s.sel+1)
	default:
		if i, ok := s.rows[ev.Y]; ok {
			was := s.sel
			s.sel = i
			if ev.Kind == MouseDouble || was == i {
				cmd, _ := s.HandleKey(a, "enter", tea.KeyPressMsg{})
				return cmd
			}
		}
	}
	return nil
}

// colorSpec says in words what the user set for an item.
func colorSpec(cfg *config.Config, it ColorItem) string {
	fg, bg := cfg.Theme[it.Key+"_fg"], cfg.Theme[it.Key+"_bg"]
	switch {
	case fg != "" && bg != "" && it.BG:
		return fg + " on " + bg
	case fg != "":
		return fg
	case bg != "" && it.BG:
		return "on " + bg
	}
	return ""
}

func (s *KolorScreen) View(a *App, w, h int) []string {
	th := a.th
	s.rows = map[int]int{}
	var out []string
	head := "  Return changes the selected line: the look, or the colors of a thing. It is saved at once."
	if !th.Color {
		head = fmt.Sprintf("  The %s look has no colors. L changes the look: the modern look has them.", th.Name)
	}
	out = append(out, "", msg.Truncate(th.T(head), w, th.Icons.More), "")
	s.h = max(1, h-len(out))
	s.sel = max(0, min(s.sel, len(ColorItems)))
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	label := 26
	if w < 70 {
		label = 20
	}
	for i := s.top; i <= len(ColorItems) && i < s.top+s.h; i++ {
		mark := "  "
		if i == s.sel {
			mark = "> "
		}
		if i == 0 {
			// The first line is the look, as it was the K of Setup.
			name := msg.Pad("Look", label)
			if i == s.sel {
				name = th.Selected.Render(name)
			}
			emoji := "no emoji"
			if th.Emoji {
				emoji = "emoji"
			}
			line := mark + name + "  " + th.Bold.Render(th.Name) + ", " + emoji
			line += th.Dim.Render(msg.Truncate("   (modern, alpine, vt: Return or L changes it)", max(0, w-lipgloss.Width(line)-1), ""))
			s.rows[len(out)] = i
			out = append(out, line)
			continue
		}
		it := ColorItems[i-1]
		name := msg.Pad(msg.Truncate(it.Label, label, ""), label)
		if i == s.sel {
			name = th.Selected.Render(name)
		}
		room := max(4, w-label-8)
		sample := msg.Truncate(th.T(it.Sample), min(room, 46), "")
		line := mark + name + "  " + it.Style(th).Render(sample)
		if spec := colorSpec(a.cfg, it); spec != "" {
			if left := w - lipgloss.Width(line) - 3; left > 6 {
				line += "  " + th.Dim.Render(msg.Truncate(th.T(spec), left, th.Icons.More))
			}
		}
		s.rows[len(out)] = i
		out = append(out, line)
	}
	return out
}

func (s *KolorScreen) Help() string { return helpKolor }

// --- the colors of one item ---

// colorChoice is one line of the color list.
type colorChoice struct {
	value string // what goes into the config; "" = the look's own color
	label string
}

// customChoice is the last line: a color the user types.
const customChoice = "other"

// colorChoices are the lines of the picker: the colors of the modern
// look first (a thing can get the color another thing has), then the 16
// of the terminal.
func colorChoices() []colorChoice {
	out := []colorChoice{{"", "as the look has it"}, {"default", "the terminal's own color"}}
	for _, c := range lookColors {
		out = append(out, colorChoice{c.name, c.name + ": " + c.where})
	}
	for _, name := range colorNames {
		out = append(out, colorChoice{name, name})
	}
	return append(out, colorChoice{customChoice, "other: a number or #rrggbb"})
}

// ColorPicker sets the text color and the background of one item.
type ColorPicker struct {
	baseScreen
	item    ColorItem
	choices []colorChoice
	col     int    // 0 = text, 1 = background
	sel     [2]int // the line of the cursor in each column
	rows    map[int]int
	colX    int // the column where the background list starts
}

func newColorPicker(a *App, it ColorItem) *ColorPicker {
	s := &ColorPicker{item: it, choices: colorChoices()}
	for c := range 2 {
		s.sel[c] = s.current(a, c)
	}
	return s
}

func (s *ColorPicker) key(col int) string {
	if col == 1 {
		return s.item.Key + "_bg"
	}
	return s.item.Key + "_fg"
}

// current is the line of the color the item has now.
func (s *ColorPicker) current(a *App, col int) int {
	v := strings.ToLower(strings.TrimSpace(a.cfg.Theme[s.key(col)]))
	if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < len(colorNames) {
		v = colorNames[n]
	}
	for _, lc := range lookColors {
		if v == lc.hex {
			v = lc.name // the config has the number of a color with a name
		}
	}
	for i, c := range s.choices {
		if c.value == v {
			return i
		}
	}
	return len(s.choices) - 1 // a color that has no name
}

func (s *ColorPicker) Title() string { return "SETUP KOLOR" }

func (s *ColorPicker) Info(*App) string { return s.item.Label }

func (s *ColorPicker) Keys(a *App) []Key {
	keys := []Key{K("?", "Help"), K("E", "Exit"), K("Ret", "[Select]"), K("P", "Prev"), K("N", "Next")}
	if s.item.BG {
		keys = append(keys, K("Tab", "Text/Backgr"))
	}
	return append(keys, K("D", "Default"))
}

func (s *ColorPicker) pick(a *App) tea.Cmd {
	c := s.choices[s.sel[s.col]]
	key := s.key(s.col)
	if c.value != customChoice {
		a.setColor(key, c.value)
		return nil
	}
	what := "Text color"
	if s.col == 1 {
		what = "Background color"
	}
	p := a.Input(what+": ", a.cfg.Theme[key], func(a *App, v string) tea.Cmd {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			a.setColor(key, "")
			s.sel[s.col] = s.current(a, s.col)
			return nil
		}
		if _, ok := ParseColor(v); !ok {
			a.Error("%q is not a color. Give a number from 0 to 255, #rrggbb, or a name as red", v)
			return nil
		}
		a.setColor(key, v)
		s.sel[s.col] = s.current(a, s.col)
		return nil
	})
	p.Note = "A number from 0 to 255 (the terminal's colors), #rrggbb (as #ff8800), or a name: " + strings.Join(allColorNames(), ", ")
	return nil
}

func (s *ColorPicker) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	n := len(s.choices)
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.sel[s.col] = max(0, s.sel[s.col]-1)
	case "down", "n", "j", "ctrl+n":
		s.sel[s.col] = min(n-1, s.sel[s.col]+1)
	case "home":
		s.sel[s.col] = 0
	case "end":
		s.sel[s.col] = n - 1
	case "tab", "left", "right", "h", "l":
		if s.item.BG {
			s.col = 1 - s.col
		}
	case "enter", "space", "s", "c", ">":
		return s.pick(a), true
	case "d":
		a.setColor(s.key(0), "")
		a.setColor(s.key(1), "")
		s.sel = [2]int{}
		a.Status("%s: the colors of the look", s.item.Label)
	case "e", "<", ",", "esc":
		a.Pop()
	default:
		return nil, false
	}
	return nil, true
}

func (s *ColorPicker) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.sel[s.col] = max(0, s.sel[s.col]-1)
	case MouseWheelDown:
		s.sel[s.col] = min(len(s.choices)-1, s.sel[s.col]+1)
	default:
		if i, ok := s.rows[ev.Y]; ok {
			s.col = 0
			if s.item.BG && ev.X >= s.colX {
				s.col = 1
			}
			s.sel[s.col] = i
			return s.pick(a)
		}
	}
	return nil
}

func (s *ColorPicker) View(a *App, w, h int) []string {
	th := a.th
	s.rows = map[int]int{}
	it := s.item
	out := []string{"",
		"  " + msg.Truncate(th.T(it.Label), max(4, w-4), th.Icons.More), "",
		"  " + it.Style(th).Render(msg.Truncate(th.T(it.Sample), max(4, w-4), "")), ""}
	colW := max(16, min(36, (w-4)/2))
	cols := 1
	if it.BG {
		cols = 2
	}
	s.colX = 2 + colW
	cell := func(col, i int) string {
		c := s.choices[i]
		mark := "( ) "
		if s.current(a, col) == i {
			mark = "(*) "
		}
		swatch := "   "
		if col2, ok := ParseColor(c.value); ok && c.value != "default" {
			swatch = lipgloss.NewStyle().Background(col2).Render("  ") + " "
		}
		label := c.label
		if c.value == customChoice {
			if v := a.cfg.Theme[s.key(col)]; s.current(a, col) == i && v != "" {
				label = "other: " + v
			}
		}
		text := mark + swatch + msg.Truncate(th.T(label), max(1, colW-9), "")
		pad := strings.Repeat(" ", max(0, colW-lipgloss.Width(text)))
		if s.col == col && s.sel[col] == i {
			return th.Selected.Render(mark) + swatch + th.Selected.Render(msg.Truncate(th.T(label), max(1, colW-9), "")) + pad
		}
		return text + pad
	}
	head := "  " + th.Section.Render(msg.Pad("Text", colW))
	if cols == 2 {
		head += th.Section.Render("Background")
	}
	out = append(out, head)
	// A short screen shows the part of the list with the cursor.
	room := max(1, h-len(out))
	top := 0
	if cur := s.sel[s.col]; cur >= room {
		top = cur - room + 1
	}
	for i := top; i < len(s.choices) && i < top+room; i++ {
		line := "  " + cell(0, i)
		if cols == 2 {
			line += cell(1, i)
		}
		s.rows[len(out)] = i
		out = append(out, line)
	}
	return out
}

func (s *ColorPicker) Help() string { return helpKolor }
