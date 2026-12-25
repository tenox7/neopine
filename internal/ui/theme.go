package ui

import (
	"image/color"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/term"
)

// Theme is the look of the UI: styles and the glyphs used for icons.
type Theme struct {
	Name    string
	VT      bool          // real DEC terminal: ASCII, DEC line drawing, no colors
	Charset *term.Charset // the terminal is not UTF-8: text is cut down to this
	Emoji   bool
	Color   bool
	Rounded bool

	Title, TitleDim                  lipgloss.Style
	Divider                          lipgloss.Style // the bar above the text of the preview: as the title bar
	KeyName, KeyLabel                lipgloss.Style
	Status, Prompt, Error            lipgloss.Style
	Selected, Normal, Dim, Bold      lipgloss.Style
	SelectedOff                      lipgloss.Style // the selected line of a pane the keys do not go to (panes.go)
	Unseen, Deleted, Flagged, Accent lipgloss.Style
	HeaderName, HeaderValue          lipgloss.Style
	Quote                            []lipgloss.Style
	Link, Signature, Rule, Section   lipgloss.Style
	Button                           lipgloss.Style // a link the mail draws as a button
	Misspelled                       lipgloss.Style // a word the spell checker does not know (composer)
	MenuKey, MenuText                lipgloss.Style

	Border lipgloss.Border
	Icons  Icons
}

// Icons are the glyphs that differ between modern and classic modes.
type Icons struct {
	New, Deleted, Answered, Forwarded, Flagged, Attach, Marked, ToMe string
	Inbox, Sent, Drafts, Trash, Junk, Archive, Folder, Container     string
	Account, Bullet, More, HLine                                     string
	// BarFull and BarEmpty are the two cells of a progress bar.
	BarFull, BarEmpty string
	// The tree of the thread sort: a reply, the last reply, a line that
	// goes on below, no line (each one or two cells and a space).
	TreeMid, TreeEnd, TreeBar, TreeGap string
	Menu                               map[string]string
}

var (
	emojiIcons = Icons{
		New: "●", Deleted: "✗", Answered: "↩", Forwarded: "→", Flagged: "★", Attach: "📎", Marked: "✔", ToMe: "+",
		Inbox: "📥", Sent: "📤", Drafts: "📄", Trash: "🚮", Junk: "🚫", Archive: "📦", Folder: "📁", Container: "📂",
		Account: "👤", Bullet: "•", More: "…", HLine: "─", BarFull: "█", BarEmpty: "░",
		TreeMid: "├─> ", TreeEnd: "└─> ", TreeBar: "│ ", TreeGap: "  ",
		Menu: map[string]string{"?": "❓", "c": "📝", "i": "📬", "l": "📁", "f": "🔍", "a": "📒", "b": "💾", "s": "🔧", "q": "🚪"},
	}
	unicodeIcons = Icons{
		New: "N", Deleted: "D", Answered: "A", Forwarded: "F", Flagged: "*", Attach: "@", Marked: "X", ToMe: "+",
		Inbox: " ", Sent: " ", Drafts: " ", Trash: " ", Junk: " ", Archive: " ", Folder: " ", Container: " ",
		Account: "", Bullet: "•", More: "…", HLine: "─", BarFull: "█", BarEmpty: "░",
		TreeMid: "├─> ", TreeEnd: "└─> ", TreeBar: "│ ", TreeGap: "  ",
	}
	asciiIcons = Icons{
		New: "N", Deleted: "D", Answered: "A", Forwarded: "F", Flagged: "*", Attach: "@", Marked: "X", ToMe: "+",
		Inbox: " ", Sent: " ", Drafts: " ", Trash: " ", Junk: " ", Archive: " ", Folder: " ", Container: " ",
		Account: "", Bullet: "*", More: ".", HLine: "─", BarFull: "#", BarEmpty: ".",
		TreeMid: "|-> ", TreeEnd: "`-> ", TreeBar: "| ", TreeGap: "  ",
	}
)

func col(s string) color.Color {
	if s == "" {
		return nil
	}
	return lipgloss.Color(s)
}

// NewTheme builds the theme for a UI mode: modern, alpine or vt.
func NewTheme(mode string, g config.General, ov config.ThemeOverride) *Theme {
	s := lipgloss.NewStyle
	t := &Theme{Name: mode, Normal: s(), Bold: s().Bold(true), Border: lipgloss.NormalBorder()}
	switch mode {
	case "modern":
		t.Color, t.Emoji, t.Rounded = true, true, true
		t.Border = lipgloss.RoundedBorder()
		t.Icons = emojiIcons
		accent := lipgloss.Color("#7aa2f7")
		t.Title = s().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#3d59a1")).Bold(true)
		t.TitleDim = s().Foreground(lipgloss.Color("#c0caf5")).Background(lipgloss.Color("#3d59a1"))
		t.KeyName = s().Foreground(lipgloss.Color("#1a1b26")).Background(accent).Bold(true)
		t.KeyLabel = s().Foreground(lipgloss.Color("#a9b1d6"))
		t.Status = s().Foreground(lipgloss.Color("#1a1b26")).Background(lipgloss.Color("#e0af68")).Bold(true)
		t.Prompt = s().Foreground(lipgloss.Color("#1a1b26")).Background(lipgloss.Color("#9ece6a"))
		t.Error = s().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#db4b4b")).Bold(true)
		t.Selected = s().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#364a82"))
		t.SelectedOff = s().Foreground(lipgloss.Color("#c0caf5")).Background(lipgloss.Color("#292e42"))
		t.Dim = s().Foreground(lipgloss.Color("#737aa2"))
		t.Unseen = s().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
		t.Deleted = s().Foreground(lipgloss.Color("#737aa2")).Strikethrough(true)
		t.Flagged = s().Foreground(lipgloss.Color("#e0af68")).Bold(true)
		t.Accent = s().Foreground(accent).Bold(true)
		t.HeaderName = s().Foreground(lipgloss.Color("#7dcfff")).Bold(true)
		t.HeaderValue = s()
		t.Quote = []lipgloss.Style{
			s().Foreground(lipgloss.Color("#9ece6a")),
			s().Foreground(lipgloss.Color("#7dcfff")),
			s().Foreground(lipgloss.Color("#bb9af7")),
			s().Foreground(lipgloss.Color("#e0af68")),
		}
		t.Link = s().Foreground(lipgloss.Color("#7aa2f7")).Underline(true)
		t.Button = s().Foreground(lipgloss.Color("#1a1b26")).Background(accent).Bold(true)
		t.Misspelled = s().Foreground(lipgloss.Color("#f7768e")).Underline(true)
		t.Signature = s().Foreground(lipgloss.Color("#737aa2"))
		t.Rule = s().Foreground(lipgloss.Color("#3b4261"))
		t.Section = s().Foreground(accent).Bold(true)
		t.MenuKey = s().Foreground(accent).Bold(true)
		t.MenuText = s()
	default: // alpine and vt: the classic monochrome look
		t.VT = mode == "vt"
		t.Icons = unicodeIcons
		if t.VT {
			t.Icons = asciiIcons
		}
		rev := s().Reverse(true)
		t.Title, t.TitleDim, t.KeyName = rev, rev, rev
		t.KeyLabel = s()
		t.Status, t.Prompt = rev, rev
		t.Error = rev.Bold(true)
		t.Selected = rev
		t.SelectedOff = s().Underline(true)
		t.Dim = s()
		t.Unseen = s().Bold(true)
		t.Deleted = s()
		t.Flagged = s().Bold(true)
		t.Accent = s().Bold(true)
		t.HeaderName = s().Bold(true)
		t.HeaderValue = s()
		t.Quote = []lipgloss.Style{s()}
		t.Link = s().Underline(true)
		t.Button = rev.Bold(true)
		t.Misspelled = s().Underline(true)
		t.Signature = s()
		t.Rule = s()
		t.Section = s().Bold(true)
		t.MenuKey = s().Bold(true)
		t.MenuText = s()
	}
	// The divider of the preview pane looks as the title bar, until the
	// user gives it colors of its own (divider_fg, divider_bg).
	t.Divider = t.Title
	if g.Emoji != nil {
		t.Emoji = *g.Emoji && !t.VT
		if t.Emoji {
			t.Icons = emojiIcons
		} else if !t.VT {
			t.Icons = unicodeIcons
		}
	}
	if t.Color {
		applyOverride(t, ov)
	}
	return t
}

// ColorItem is a thing on the screen whose colors the user can set.
type ColorItem struct {
	Key    string // the name in the [theme] table: Key_fg and Key_bg
	Label  string
	Sample string
	BG     bool // it has a background of its own
	styles func(t *Theme) []*lipgloss.Style
}

// ColorItems lists what can be colored, in the order of the Kolor screen.
var ColorItems = []ColorItem{
	{"title", "Title bar", " NEOPINE   MESSAGE INDEX ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Title} }},
	{"title_info", "Title bar: folder", " Folder: INBOX  12 Messages ", false, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.TitleDim} }},
	{"divider", "Preview: bar above text", "  Lunch on Friday                    57% ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Divider} }},
	{"key", "Key menu: keys", " ? ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.KeyName} }},
	{"key_label", "Key menu: commands", "Help   Compose", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.KeyLabel} }},
	{"status", "Status line", " [Message sent] ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Status} }},
	{"prompt", "Questions", " Move to folder: ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Prompt} }},
	{"error", "Errors", " [No such folder] ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Error} }},
	{"select", "Selected line", "  12 Dec 15 Ada Lovelace   Subject ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Selected} }},
	{"select_off", "Selected line: other pane", "  INBOX                          3 ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.SelectedOff} }},
	{"normal", "Normal text", "The text of a message, and read mail in the index", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Normal} }},
	{"unseen", "Index: new mail", "N 12 Dec 15 Ada Lovelace   Subject", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Unseen} }},
	{"flagged", "Index: flagged mail", "* 10 Dec 13 Ken Thompson   Subject", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Flagged} }},
	{"deleted", "Index: deleted mail", "D  9 Dec 12 Prince         Subject", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Deleted} }},
	{"accent", "Index: marks", "+ A", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Accent} }},
	{"header", "Message: header names", "Subject:", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.HeaderName} }},
	{"header_value", "Message: header text", "Lunch on Friday", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.HeaderValue} }},
	{"quote1", "Message: quoted text", "> quoted text", true, quoteStyle(0)},
	{"quote2", "Message: quote in quote", "> > quoted text", true, quoteStyle(1)},
	{"quote3", "Message: third quote", "> > > quoted text", true, quoteStyle(2)},
	{"quote4", "Message: fourth quote", "> > > > quoted text", true, quoteStyle(3)},
	{"link", "Message: links", "https://example.org/page", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Link} }},
	{"button", "Message: buttons", " Sign in ", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Button} }},
	{"signature", "Message: signature", "-- Ada", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Signature} }},
	{"misspelled", "Composer: misspelled words", "recieve", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Misspelled} }},
	{"section", "Section titles", "Parts/Attachments", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Section} }},
	{"rule", "Lines and frames", "------------------", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Rule} }},
	{"menu_key", "Menus: letters", "C", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.MenuKey} }},
	{"menu_text", "Menus: text", "COMPOSE MESSAGE  -  Compose and send a message", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.MenuText} }},
	{"dim", "Less important text", "(12K)   3 lines", true, func(t *Theme) []*lipgloss.Style { return []*lipgloss.Style{&t.Dim} }},
}

// quoteStyle gives the style of a quote level, and makes the levels the
// theme lacks (the classic look has one).
func quoteStyle(level int) func(t *Theme) []*lipgloss.Style {
	return func(t *Theme) []*lipgloss.Style {
		for len(t.Quote) <= level {
			t.Quote = append(t.Quote, t.Quote[len(t.Quote)-1])
		}
		return []*lipgloss.Style{&t.Quote[level]}
	}
}

// Style returns the style of the item in a theme.
func (it ColorItem) Style(t *Theme) lipgloss.Style { return *it.styles(t)[0] }

// colorNames are the 16 colors every color terminal has, by number.
var colorNames = []string{
	"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"gray", "bright-red", "bright-green", "bright-yellow", "bright-blue", "bright-magenta", "bright-cyan", "bright-white",
}

// lookColors are the colors of the modern look, by name. They are none
// of the 16 of the terminal, so without these names a thing could not
// get the color that another thing has (the orange of the status line).
// The picker of SETUP KOLOR lists them, and says where the look uses
// each one. Every color of the modern look is here (TestLookColors).
var lookColors = []struct{ name, hex, where string }{
	{"orange", "#e0af68", "status, flagged"},
	{"lime", "#9ece6a", "questions, quotes"},
	{"sky", "#7dcfff", "header names"},
	{"light-blue", "#7aa2f7", "keys, links"},
	{"purple", "#bb9af7", "third quote"},
	{"pink", "#f7768e", "misspelled"},
	{"crimson", "#db4b4b", "errors"},
	{"dark-blue", "#3d59a1", "title bar"},
	{"indigo", "#364a82", "selected line"},
	{"night", "#292e42", "other pane"},
	{"ink", "#1a1b26", "text on bars"},
	{"lavender", "#c0caf5", "new mail"},
	{"silver", "#a9b1d6", "key menu"},
	{"slate", "#737aa2", "less important"},
	{"dark-slate", "#3b4261", "lines"},
	{"pure-white", "#ffffff", "title text"},
}

// allColorNames gives every name ParseColor knows, as the picker lists
// them.
func allColorNames() []string {
	var out []string
	for _, c := range lookColors {
		out = append(out, c.name)
	}
	return append(out, colorNames...)
}

// ParseColor reads a color as the config has it: a name (red,
// bright-blue, gray, or a color of the modern look as orange; default =
// the terminal's own color), a number of the terminal's 256 colors,
// "#rrggbb" or "#rgb". ok = false: not a color.
func ParseColor(s string) (c color.Color, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "default" || s == "none":
		return lipgloss.NoColor{}, true
	case s == "grey" || s == "bright-black":
		s = "gray"
	}
	for i, name := range colorNames {
		if s == name {
			return lipgloss.Color(strconv.Itoa(i)), true
		}
	}
	for _, lc := range lookColors {
		if s == lc.name {
			return lipgloss.Color(lc.hex), true
		}
	}
	if strings.HasPrefix(s, "#") {
		if len(s) != 4 && len(s) != 7 {
			return nil, false
		}
		for _, r := range s[1:] {
			if !strings.ContainsRune("0123456789abcdef", r) {
				return nil, false
			}
		}
		return lipgloss.Color(s), true
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 255 && len(s) <= 3 {
		return lipgloss.Color(strconv.Itoa(n)), true
	}
	return nil, false
}

// oldColorKeys are the names the [theme] table had before each thing got
// its own two.
var oldColorKeys = map[string][]string{
	"accent": {"accent_fg", "menu_key_fg", "section_fg"},
	"quote":  {"quote1_fg", "quote2_fg", "quote3_fg", "quote4_fg"},
	"header": {"header_fg"},
	"link":   {"link_fg"},
}

func applyOverride(t *Theme, ov config.ThemeOverride) {
	if len(ov) == 0 {
		return
	}
	get := func(key string) color.Color {
		v, set := ov[key]
		if !set {
			for old, keys := range oldColorKeys {
				if slices.Contains(keys, key) && ov[old] != "" {
					v = ov[old]
				}
			}
		}
		c, ok := ParseColor(v)
		if !ok {
			return nil // not set, or not a color: the theme's own
		}
		return c
	}
	for _, it := range ColorItems {
		fg, bg := get(it.Key+"_fg"), get(it.Key+"_bg")
		for _, st := range it.styles(t) {
			if fg != nil {
				*st = st.Foreground(fg)
			}
			if bg != nil && it.BG {
				*st = st.Background(bg)
			}
		}
		if it.Key == "title" {
			// The divider follows the title bar; its own colors come
			// later in the list and win.
			t.Divider = t.Title
		}
	}
	// The right part of the title bar is on the title's background.
	if bg := get("title_bg"); bg != nil {
		t.TitleDim = t.TitleDim.Background(bg)
	}
}

// newTheme builds the theme for a look and the terminal's charset.
func (a *App) newTheme(mode string) *Theme {
	t := NewTheme(mode, a.cfg.General, a.cfg.Theme)
	t.Charset = a.charset
	if t.VT && t.Charset == nil {
		t.Charset = term.ASCII
	}
	if t.Charset != nil {
		// No emoji; plain glyphs the charset has or ASCII.
		t.Emoji = false
		t.Icons = asciiIcons
	}
	return t
}

// T makes text safe to show: control characters go, and on a terminal
// without UTF-8 the text is cut down to its charset (line drawing stays in
// VT mode: the VT filter draws it).
func (t *Theme) T(s string) string {
	s = msg.SanitizeLine(s)
	if t.Charset != nil {
		return t.Charset.Text(s, t.VT)
	}
	return s
}

// FolderIcon returns the icon for a folder role.
func (t *Theme) FolderIcon(f mail.Folder) string {
	if !t.Emoji {
		return ""
	}
	switch f.Role {
	case mail.RoleInbox:
		return t.Icons.Inbox
	case mail.RoleSent:
		return t.Icons.Sent
	case mail.RoleDrafts:
		return t.Icons.Drafts
	case mail.RoleTrash:
		return t.Icons.Trash
	case mail.RoleJunk:
		return t.Icons.Junk
	case mail.RoleArchive, mail.RoleAll:
		return t.Icons.Archive
	}
	if f.NoSelect {
		return t.Icons.Container
	}
	return t.Icons.Folder
}

// RunStyle adds the attributes of styled text (bold, italic, underline, strike)
// to base. A VT has no italic: it gets underline.
func (t *Theme) RunStyle(base lipgloss.Style, st msg.Style) lipgloss.Style {
	if st&msg.Bold != 0 {
		base = base.Bold(true)
	}
	if st&msg.Italic != 0 {
		if t.VT {
			base = base.Underline(true)
		} else {
			base = base.Italic(true)
		}
	}
	if st&msg.Underline != 0 {
		base = base.Underline(true)
	}
	if st&msg.Strike != 0 && !t.VT {
		base = base.Strikethrough(true).Faint(true) // faint too: not every terminal strikes
	}
	return base
}

// StyledLine draws a line of styled text (see msg.StyleRuns) on base.
func (t *Theme) StyledLine(base lipgloss.Style, line string) string {
	var b strings.Builder
	for _, r := range msg.StyleRuns(line) {
		b.WriteString(t.RunStyle(base, r.Style).Render(t.T(r.Text)))
	}
	return b.String()
}

// QuoteStyle returns the style for a quote depth (1 = "> ").
func (t *Theme) QuoteStyle(depth int) lipgloss.Style {
	if depth <= 0 || len(t.Quote) == 0 {
		return t.Normal
	}
	return t.Quote[(depth-1)%len(t.Quote)]
}

// Rule draws a horizontal line w cells wide.
func (t *Theme) HRule(w int) string {
	if w <= 0 {
		return ""
	}
	return t.Rule.Render(strings.Repeat(t.Icons.HLine, w))
}
