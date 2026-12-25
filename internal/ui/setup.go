package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backup"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/term"
)

// SetupScreen is Pine's SETUP menu.
type SetupScreen struct {
	baseScreen
	sel  int
	rows map[int]int
}

var setupItems = []menuItem{
	{"C", "Config", "General options: name, editor, check interval, HTML, quit"},
	{"A", "Accounts", "Add, change, sign in to or remove mail accounts"},
	{"K", "Kolor", "Colors of the screen, and the look: modern, alpine (classic), vt"},
	{"S", "Signature", "Edit the signature added to new messages"},
	{"F", "Config file", "Edit config.toml in your editor (filters, hooks, key commands)"},
	{"E", "Exit Setup", "Back to the main menu"},
}

func newSetup() *SetupScreen { return &SetupScreen{} }

func (s *SetupScreen) Title() string      { return "SETUP" }
func (s *SetupScreen) Info(a *App) string { return folderInfo(a) }

func (s *SetupScreen) Keys(a *App) []Key {
	return []Key{K("?", "Help"), K("E", "Exit Setup"), K("C", "Config"), K("A", "Accounts"), K("K", "Kolor"), K("S", "Signature"), K("F", "ConfigFile"), K("P", "Prev"), K("N", "Next")}
}

func (s *SetupScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k {
	case "up", "p":
		s.sel = max(0, s.sel-1)
	case "down", "n", "tab":
		s.sel = min(len(setupItems)-1, s.sel+1)
	case "enter", ">":
		return s.run(a, strings.ToLower(setupItems[s.sel].key)), true
	case "c", "a", "k", "s", "f", "e":
		return s.run(a, k), true
	case "<", ",", "esc":
		a.Pop()
	default:
		return nil, false
	}
	return nil, true
}

func (s *SetupScreen) run(a *App, k string) tea.Cmd {
	switch k {
	case "c":
		a.Push(newConfigScreen())
	case "a":
		a.Push(newAccountsScreen())
	case "k":
		a.Push(newKolorScreen())
	case "s":
		path := a.cfg.General.SignatureFile
		if path == "" {
			path = "~/.signature"
		}
		return editFile(a, config.Expand(path), "Signature saved")
	case "f":
		if !a.cfg.Exists() {
			if err := a.cfg.Save(); err != nil {
				a.Error("%v", err)
				return nil
			}
		}
		return editFile(a, a.cfg.Path(), "Config saved; restart NeoPine to apply all changes")
	case "e":
		a.Pop()
	}
	return nil
}

func editFile(a *App, path, done string) tea.Cmd {
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	cmd := exec.Command("sh", "-c", editorCommand(a)+` "$1"`, "sh", path)
	return a.execTerm(cmd, func(err error) tea.Msg {
		if err != nil {
			return execDoneMsg{err: err}
		}
		return execDoneMsg{text: done}
	})
}

func chooseTheme(a *App) tea.Cmd {
	a.Choose("Look:", []Key{K("M", "modern"), K("A", "alpine"), K("V", "vt"), K("E", "emoji on/off")}, func(a *App, k string) tea.Cmd {
		g := &a.cfg.General
		switch k {
		case "m":
			g.UI = "modern"
		case "a":
			g.UI = "alpine"
		case "v":
			g.UI = "vt"
			a.Status("VT mode takes full effect after a restart (7-bit output filter)")
		case "e":
			on := !a.th.Emoji
			g.Emoji = &on
		}
		mode := g.UI
		if mode == "auto" || mode == "" {
			mode = a.th.Name
		}
		a.th = a.newTheme(mode)
		if err := a.cfg.Save(); err != nil {
			a.Error("%v", err)
		}
		return nil
	})
	return nil
}

func (s *SetupScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	if i, ok := s.rows[ev.Y]; ok {
		s.sel = i
		if ev.Kind == MouseDouble || ev.Kind == MouseClick {
			return s.run(a, strings.ToLower(setupItems[i].key))
		}
	}
	return nil
}

func (s *SetupScreen) View(a *App, w, h int) []string {
	th := a.th
	s.rows = map[int]int{}
	out := []string{"", "  This is the Setup screen for NeoPine. Choose from the following commands:", ""}
	for i, it := range setupItems {
		line := fmt.Sprintf("  (%s) %-12s %s", it.key, it.name+":", it.desc)
		line = msg.Truncate(th.T(line), w, th.Icons.More)
		s.rows[len(out)] = i
		if i == s.sel {
			out = append(out, th.Selected.Render(msg.Pad(line, w)))
		} else {
			out = append(out, line)
		}
		out = append(out, "")
	}
	out = append(out, th.Dim.Render(msg.Truncate("  Config file: "+a.cfg.Path(), w, th.Icons.More)))
	cs := "utf-8"
	if a.th.Charset != nil {
		cs = a.th.Charset.Name
	}
	caps := fmt.Sprintf("  Terminal: TERM=%s  UI=%s  charset=%s  mouse=%v  images=%s", a.caps.Term, a.th.Name, cs, a.mouse, orNone(a.imageProto))
	if a.caps.VTLevel > 0 {
		caps += fmt.Sprintf("  VT level %d", a.caps.VTLevel)
	}
	out = append(out, th.Dim.Render(msg.Truncate(caps, w, "")))
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func (s *SetupScreen) Help() string { return helpSetup }

// --- Config screen ---

type option struct {
	name, desc string
	get        func(c *config.Config) string
	set        func(c *config.Config, v string) error
	choices    []string
}

func boolStr(p *bool, d bool) string { return strconv.FormatBool(config.Bool(p, d)) }

func setBool(p **bool, v string) error {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("want true or false")
	}
	*p = &b
	return nil
}

func setInt(p *int, v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return fmt.Errorf("want a positive number")
	}
	*p = n
	return nil
}

var options = []option{
	{name: "personal-name", desc: "your name on outgoing mail",
		get: func(c *config.Config) string { return c.General.PersonalName },
		set: func(c *config.Config, v string) error { c.General.PersonalName = v; return nil }},
	{name: "ui", desc: "auto, modern, alpine or vt", choices: []string{"auto", "modern", "alpine", "vt"},
		get: func(c *config.Config) string { return c.General.UI },
		set: func(c *config.Config, v string) error { c.General.UI = v; return nil }},
	{name: "charset", desc: "terminal charset: auto (the locale), utf-8, ascii, latin1, koi8-r... (restart)",
		get: func(c *config.Config) string { return c.General.Charset },
		set: func(c *config.Config, v string) error {
			if _, err := term.LookupCharset(v); err != nil {
				return err
			}
			c.General.Charset = v
			return nil
		}},
	{name: "mouse", desc: "use the mouse", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.Mouse, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.Mouse, v) }},
	{name: "images", desc: "pictures: off = none; external = full size in image-viewer; auto, sixel, kitty, iterm = the way the terminal shows them",
		choices: config.ImageModes,
		get:     func(c *config.Config) string { return c.General.Images },
		set:     func(c *config.Config, v string) error { c.General.Images = v; return nil }},
	{name: "web-images", desc: "pictures of HTML mail on the web: always, ask (Y loads them), never; a load tells the sender you read the mail",
		choices: config.WebImageModes,
		get:     func(c *config.Config) string { return c.General.WebImages },
		set: func(c *config.Config, v string) error {
			if !slices.Contains(config.WebImageModes, v) {
				return fmt.Errorf("want always, ask or never")
			}
			c.General.WebImages = v
			return nil
		}},
	{name: "image-zoom", desc: "size of the pictures in the message text, in percent (25 to 400): 100 = one picture pixel is one screen pixel; the [ and ] keys change it while you read",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.ImageZoom) },
		set: func(c *config.Config, v string) error {
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "%")))
			if err != nil || n < config.MinImageZoom || n > config.MaxImageZoom {
				return fmt.Errorf("want a number from %d to %d", config.MinImageZoom, config.MaxImageZoom)
			}
			c.General.ImageZoom = n
			return nil
		}},
	{name: "link-length", desc: "a web address is cut this many characters after its site; 0 = no cut; the link opens whole",
		get: func(c *config.Config) string { return strconv.Itoa(c.LinkLen()) },
		set: func(c *config.Config, v string) error {
			if strings.TrimSpace(v) == "" { // D: the default
				c.General.LinkLength = nil
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 || n > config.MaxLinkLength {
				return fmt.Errorf("want a number from 0 (whole) to %d", config.MaxLinkLength)
			}
			c.General.LinkLength = &n
			return nil
		}},
	{name: "image-viewer", desc: "command that opens images, e.g. open -a Preview (default: system)",
		get: func(c *config.Config) string { return c.General.ImageViewer },
		set: func(c *config.Config, v string) error { c.General.ImageViewer = v; return nil }},
	{name: "editor", desc: "alternate editor for ^_ (default $VISUAL, $EDITOR)",
		get: func(c *config.Config) string { return c.General.Editor },
		set: func(c *config.Config, v string) error { c.General.Editor = v; return nil }},
	{name: "signature-file", desc: "default ~/.signature",
		get: func(c *config.Config) string { return c.General.SignatureFile },
		set: func(c *config.Config, v string) error { c.General.SignatureFile = v; return nil }},
	{name: "fill-column", desc: "composer wraps at this column",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.FillColumn) },
		set: func(c *config.Config, v string) error { return setInt(&c.General.FillColumn, v) }},
	{name: "auto-justify", desc: "the composer lays the paragraph out again as you write in it; false: as pico, ^J justifies", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.AutoJustify, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.AutoJustify, v) }},
	{name: "spell-check", desc: "the composer marks misspelled words while you write (needs aspell or hunspell on this computer)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.SpellCheck, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.SpellCheck, v) }},
	{name: "spell-lang", desc: "dictionary of the spell check, as en_GB or pl; empty = the checker chooses, from the locale",
		get: func(c *config.Config) string { return c.General.SpellLang },
		set: func(c *config.Config, v string) error { c.General.SpellLang = strings.TrimSpace(v); return nil }},
	{name: "pgp", desc: "PGP with gpg: auto (on when gpg is installed) or off; counts at the next start", choices: []string{"auto", "off"},
		get: func(c *config.Config) string {
			if c.General.PGP == "off" {
				return "off"
			}
			return "auto"
		},
		set: func(c *config.Config, v string) error {
			c.General.PGP = v
			if v == "auto" {
				c.General.PGP = ""
			}
			return nil
		}},
	{name: "pgp-sign", desc: "sign every message with PGP (G in the send question turns it off for one)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.PGPSign, false) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.PGPSign, v) }},
	{name: "gpg-program", desc: "the gpg program; empty = gpg, else gpg2 (a change counts at the next start)",
		get: func(c *config.Config) string { return c.General.GPGProgram },
		set: func(c *config.Config, v string) error { c.General.GPGProgram = strings.TrimSpace(v); return nil }},
	{name: "attach-reminder", desc: "^X asks first when the text says attached but no file is attached", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.AttachReminder, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.AttachReminder, v) }},
	{name: "attach-words", desc: "words of the attachment reminder, with commas: a word of the text that begins with one; empty = NeoPine's list",
		get: func(c *config.Config) string { return strings.Join(c.General.AttachWords, ", ") },
		set: func(c *config.Config, v string) error {
			c.General.AttachWords = nil
			for _, w := range strings.Split(v, ",") {
				if w = strings.TrimSpace(w); w != "" {
					c.General.AttachWords = append(c.General.AttachWords, w)
				}
			}
			return nil
		}},
	{name: "check-interval", desc: "seconds between new-mail checks",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.CheckInterval) },
		set: func(c *config.Config, v string) error { return setInt(&c.General.CheckInterval, v) }},
	{name: "html", desc: "prefer-text or prefer-html for multipart/alternative", choices: []string{"prefer-text", "prefer-html"},
		get: func(c *config.Config) string { return c.General.ShowHTML },
		set: func(c *config.Config, v string) error { c.General.ShowHTML = v; return nil }},
	{name: "sort", desc: "arrival, date, subject, from, size, thread; reverse- prefix", choices: []string{"arrival", "reverse-arrival", "date", "reverse-date", "subject", "reverse-subject", "from", "reverse-from", "size", "reverse-size", "thread", "reverse-thread"},
		get: func(c *config.Config) string { return c.General.SortOrder },
		set: func(c *config.Config, v string) error { c.General.SortOrder = v; return nil }},
	{name: "delete-model", desc: "what D does: trash (move to Trash), mark (Pine), remove (for good); accounts can override", choices: config.DeleteModels,
		get: func(c *config.Config) string { return c.General.DeleteModel },
		set: func(c *config.Config, v string) error { c.General.DeleteModel = v; return nil }},
	{name: "undo-seconds", desc: "seconds U can undo D and V (the mail moves after them); 0 = no wait, no undo",
		get: func(c *config.Config) string { return strconv.Itoa(c.UndoWait()) },
		set: func(c *config.Config, v string) error {
			if strings.TrimSpace(v) == "" { // D: the default
				c.General.UndoSeconds = nil
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 || n > 3600 {
				return fmt.Errorf("want seconds from 0 (off) to 3600")
			}
			c.General.UndoSeconds = &n
			return nil
		}},
	{name: "undo-send-seconds", desc: "seconds U can take back a sent message (it waits); 0 = send at once",
		get: func(c *config.Config) string { return strconv.Itoa(c.SendWait()) },
		set: func(c *config.Config, v string) error {
			if strings.TrimSpace(v) == "" { // D: the default
				c.General.UndoSendSeconds = nil
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 || n > config.MaxUndoSendSeconds {
				return fmt.Errorf("want seconds from 0 (off) to %d", config.MaxUndoSendSeconds)
			}
			c.General.UndoSendSeconds = &n
			return nil
		}},
	{name: "expunge-on-quit", desc: "at quit, remove for good what you marked deleted in this session (never Trash): no, ask or yes", choices: []string{"no", "ask", "yes"},
		get: func(c *config.Config) string { return c.General.ExpungeOnQuit },
		set: func(c *config.Config, v string) error { c.General.ExpungeOnQuit = v; return nil }},
	{name: "empty-trash-on-quit", desc: "at quit, remove everything in Trash for good: no, ask or yes; accounts can override", choices: []string{"no", "ask", "yes"},
		get: func(c *config.Config) string { return c.General.EmptyTrashOnQuit },
		set: func(c *config.Config, v string) error { c.General.EmptyTrashOnQuit = v; return nil }},
	{name: "confirm-count", desc: "to remove more messages than this for good, you type the count",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.ConfirmCount) },
		set: func(c *config.Config, v string) error { return setInt(&c.General.ConfirmCount, v) }},
	{name: "keep-removed", desc: "keep a copy of mail removed for good (an mbox file per folder and day)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.KeepRemoved, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.KeepRemoved, v) }},
	{name: "keep-removed-days", desc: "days to keep the copies of removed mail; -1 keeps them for ever",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.KeepRemovedDays) },
		set: func(c *config.Config, v string) error {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n == 0 || n < -1 {
				return fmt.Errorf("want a number of days, or -1")
			}
			c.General.KeepRemovedDays = n
			return nil
		}},
	{name: "keyring", desc: "keep typed passwords in the system keychain (takes effect at restart)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.Keyring, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.Keyring, v) }},
	{name: "cache", desc: "keep IMAP mail on disk: faster start, offline reading (takes effect at restart)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.Cache, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.Cache, v) }},
	{name: "preview", desc: "the index shows the text of the selected message (the = key in the index does the same)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.Preview, false) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.Preview, v) }},
	{name: "preview-side", desc: "where the preview is: below the list of messages, or at its right (the ~ key in the index does the same)", choices: []string{"below", "right"},
		get: func(c *config.Config) string {
			if c.General.PreviewSide == "right" {
				return "right"
			}
			return "below"
		},
		set: func(c *config.Config, v string) error {
			v = strings.ToLower(strings.TrimSpace(v))
			if v != "below" && v != "right" {
				return fmt.Errorf("want below or right")
			}
			c.General.PreviewSide = v
			return nil
		}},
	{name: "folder-pane", desc: "the index shows the folders in a column at the left (the \\ key in the index does the same)", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.FolderPane, false) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.FolderPane, v) }},
	{name: "message-numbers", desc: "the index shows the number of each message, as Pine does", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.MessageNumbers, false) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.MessageNumbers, v) }},
	{name: "name-width", desc: "columns of the sender's name in the index; 0 = NeoPine chooses (at most 20); the ( and ) keys in the index and the mouse change it",
		get: func(c *config.Config) string { return strconv.Itoa(c.General.NameWidth) },
		set: func(c *config.Config, v string) error {
			if strings.TrimSpace(v) == "" { // D: the default
				c.General.NameWidth = 0
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 || n > config.MaxNameWidth {
				return fmt.Errorf("want a number from 0 (NeoPine chooses) to %d", config.MaxNameWidth)
			}
			c.General.NameWidth = n
			return nil
		}},
	{name: "confirm-quit", desc: "ask before quitting", choices: []string{"true", "false"},
		get: func(c *config.Config) string { return boolStr(c.General.ConfirmQuit, true) },
		set: func(c *config.Config, v string) error { return setBool(&c.General.ConfirmQuit, v) }},
	{name: "save-dir", desc: "where attachments are saved (default ~/Downloads)",
		get: func(c *config.Config) string { return c.General.SaveDir },
		set: func(c *config.Config, v string) error { c.General.SaveDir = v; return nil }},
	{name: "backup-dir", desc: "where BACKUP (main menu, B) and \"neopine backup\" put the copies of all mail (default: NeoPine's data folder)",
		get: func(c *config.Config) string { return c.General.BackupDir },
		set: func(c *config.Config, v string) error { c.General.BackupDir = strings.TrimSpace(v); return nil }},
	{name: "backup-format", desc: "format of a new backup: eml (one file for each message, the default), maildir, mbox, mmdf, mbx, mtx, tenex, mh, mx, mix; a backup keeps its format",
		get: func(c *config.Config) string { return c.General.BackupFormat },
		set: func(c *config.Config, v string) error {
			v = strings.ToLower(strings.TrimSpace(v))
			if v != "" && !slices.Contains(backup.Formats(), v) {
				return fmt.Errorf("want one of: %s", strings.Join(backup.Formats(), ", "))
			}
			c.General.BackupFormat = v
			return nil
		}},
	{name: "address-book", desc: "Pine-format address book (default ~/.addressbook)",
		get: func(c *config.Config) string { return c.General.AddressBook },
		set: func(c *config.Config, v string) error { c.General.AddressBook = v; return nil }},
	{name: "browser", desc: "command that opens web links, e.g. open -a Safari (default: system)",
		get: func(c *config.Config) string { return c.General.BrowserCommand },
		set: func(c *config.Config, v string) error { c.General.BrowserCommand = v; return nil }},
	{name: "initial-screen", desc: "main, index or folders", choices: []string{"main", "index", "folders"},
		get: func(c *config.Config) string { return c.General.InitialScreen },
		set: func(c *config.Config, v string) error { c.General.InitialScreen = v; return nil }},
}

// ConfigScreen is Pine's SETUP CONFIGURATION.
type ConfigScreen struct {
	baseScreen
	sel, top, h int
}

func newConfigScreen() *ConfigScreen { return &ConfigScreen{} }

func (s *ConfigScreen) Title() string    { return "SETUP CONFIGURATION" }
func (s *ConfigScreen) Info(*App) string { return "" }

func (s *ConfigScreen) Keys(a *App) []Key {
	return []Key{K("?", "Help"), K("E", "Exit Config"), K("C", "[Change Val]"), K("P", "Prev"), K("N", "Next"), K("D", "Default")}
}

func (s *ConfigScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	o := &options[s.sel]
	switch k {
	case "up", "p":
		s.sel = max(0, s.sel-1)
	case "down", "n", "tab":
		s.sel = min(len(options)-1, s.sel+1)
	case "enter", "c", ">":
		return s.change(a, o), true
	case "d":
		return s.save(a, o, ""), true
	case "e", "<", ",", "esc":
		a.Pop()
	default:
		return nil, false
	}
	return nil, true
}

func (s *ConfigScreen) change(a *App, o *option) tea.Cmd {
	if len(o.choices) > 0 {
		cur := o.get(a.cfg)
		next := o.choices[0]
		for i, c := range o.choices {
			if c == cur {
				next = o.choices[(i+1)%len(o.choices)]
			}
		}
		return s.save(a, o, next)
	}
	a.Input(fmt.Sprintf("Enter the new value for %s: ", o.name), o.get(a.cfg), func(a *App, v string) tea.Cmd {
		return s.save(a, o, strings.TrimSpace(v))
	})
	return nil
}

func (s *ConfigScreen) save(a *App, o *option, v string) tea.Cmd {
	if err := o.set(a.cfg, v); err != nil {
		a.Error("%s: %v", o.name, err)
		return nil
	}
	if err := a.cfg.Save(); err != nil {
		a.Error("%v", err)
		return nil
	}
	// Apply what can change at once.
	a.mouse = config.Bool(a.cfg.General.Mouse, !a.th.VT)
	a.imageProto = a.caps.BestImage(a.cfg.General.Images)
	if kitty := a.caps.InlineKitty(a.cfg.General.Images); kitty != a.inlineKitty {
		// The pictures are kept in another form for each way to draw
		// them: they load again.
		a.inlineKitty = kitty
		for _, set := range a.imgSets {
			set.release()
		}
		a.execs.Add(1) // those on the terminal go
	}
	if o.name == "images" {
		// A message below this screen shows its pictures, or loses
		// them (off), when the user comes back to it.
		for _, sc := range a.stack {
			switch sc := sc.(type) {
			case *ViewerScreen:
				sc.rebuild()
			case *IndexScreen:
				if sc.pv != nil {
					sc.pv.rebuild()
				}
			}
		}
	}
	a.imgZoom = a.cfg.General.ImageZoom
	if o.name == "ui" && v != "auto" {
		a.th = a.newTheme(v)
	}
	a.Status("%s = %q saved", o.name, o.get(a.cfg))
	return nil
}

func (s *ConfigScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case MouseWheelDown:
		s.sel = min(len(options)-1, s.sel+1)
	case MouseClick, MouseDouble:
		if i := s.top + ev.Y - 1; i >= 0 && i < len(options) {
			if s.sel == i || ev.Kind == MouseDouble {
				s.sel = i
				return s.change(a, &options[i])
			}
			s.sel = i
		}
	}
	return nil
}

func (s *ConfigScreen) View(a *App, w, h int) []string {
	th := a.th
	s.h = h - 1
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	out := []string{""}
	for i := s.top; i < min(len(options), s.top+s.h); i++ {
		o := options[i]
		v := o.get(a.cfg)
		if v == "" {
			v = "<No Value Set>"
		}
		line := fmt.Sprintf("  %-18s = %s", o.name, v)
		line = msg.Pad(th.T(line), max(0, w/2+8))
		desc := th.Dim.Render(msg.Truncate(th.T(o.desc), max(0, w-msg.Width(line)-1), ""))
		if i == s.sel {
			out = append(out, th.Selected.Render(line)+" "+desc)
		} else {
			out = append(out, line+" "+desc)
		}
	}
	return out
}

func (s *ConfigScreen) Help() string { return helpSetup }
