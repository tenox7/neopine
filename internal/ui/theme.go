package ui

import (
	"image/color"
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
	KeyName, KeyLabel                lipgloss.Style
	Status, Prompt, Error            lipgloss.Style
	Selected, Normal, Dim, Bold      lipgloss.Style
	Unseen, Deleted, Flagged, Accent lipgloss.Style
	HeaderName, HeaderValue          lipgloss.Style
	Quote                            []lipgloss.Style
	Link, Signature, Rule, Section   lipgloss.Style
	MenuKey, MenuText                lipgloss.Style

	Border lipgloss.Border
	Icons  Icons
}

// Icons are the glyphs that differ between modern and classic modes.
type Icons struct {
	New, Deleted, Answered, Forwarded, Flagged, Attach, Marked, ToMe string
	Inbox, Sent, Drafts, Trash, Junk, Archive, Folder, Container     string
	Account, Bullet, More, HLine                                     string
	Menu                                                             map[string]string
}

var (
	emojiIcons = Icons{
		New: "●", Deleted: "✗", Answered: "↩", Forwarded: "→", Flagged: "★", Attach: "📎", Marked: "✔", ToMe: "+",
		Inbox: "📥", Sent: "📤", Drafts: "📄", Trash: "🚮", Junk: "🚫", Archive: "📦", Folder: "📁", Container: "📂",
		Account: "👤", Bullet: "•", More: "…", HLine: "─",
		Menu: map[string]string{"?": "❓", "c": "📝", "i": "📬", "l": "📁", "a": "📒", "b": "💾", "s": "🔧", "q": "🚪"},
	}
	unicodeIcons = Icons{
		New: "N", Deleted: "D", Answered: "A", Forwarded: "F", Flagged: "*", Attach: "@", Marked: "X", ToMe: "+",
		Inbox: " ", Sent: " ", Drafts: " ", Trash: " ", Junk: " ", Archive: " ", Folder: " ", Container: " ",
		Account: "", Bullet: "•", More: "…", HLine: "─",
	}
	asciiIcons = Icons{
		New: "N", Deleted: "D", Answered: "A", Forwarded: "F", Flagged: "*", Attach: "@", Marked: "X", ToMe: "+",
		Inbox: " ", Sent: " ", Drafts: " ", Trash: " ", Junk: " ", Archive: " ", Folder: " ", Container: " ",
		Account: "", Bullet: "*", More: ".", HLine: "─",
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
		t.Dim = s()
		t.Unseen = s().Bold(true)
		t.Deleted = s()
		t.Flagged = s().Bold(true)
		t.Accent = s().Bold(true)
		t.HeaderName = s().Bold(true)
		t.HeaderValue = s()
		t.Quote = []lipgloss.Style{s()}
		t.Link = s().Underline(true)
		t.Signature = s()
		t.Rule = s()
		t.Section = s().Bold(true)
		t.MenuKey = s().Bold(true)
		t.MenuText = s()
	}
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

func applyOverride(t *Theme, ov config.ThemeOverride) {
	set := func(st *lipgloss.Style, fg, bg string) {
		if c := col(fg); c != nil {
			*st = st.Foreground(c)
		}
		if c := col(bg); c != nil {
			*st = st.Background(c)
		}
	}
	set(&t.Title, ov.TitleFG, ov.TitleBG)
	set(&t.TitleDim, "", ov.TitleBG)
	set(&t.KeyName, ov.KeyFG, ov.KeyBG)
	set(&t.Selected, ov.SelectFG, ov.SelectBG)
	set(&t.Status, ov.StatusFG, ov.StatusBG)
	set(&t.Accent, ov.Accent, "")
	set(&t.MenuKey, ov.Accent, "")
	set(&t.HeaderName, ov.Header, "")
	set(&t.Link, ov.Link, "")
	if c := col(ov.Quote); c != nil {
		t.Quote = []lipgloss.Style{lipgloss.NewStyle().Foreground(c)}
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
