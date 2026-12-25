package ui

import (
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/ical"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/osopen"
	"github.com/tenox7/neopine/internal/plugin"
	"github.com/tenox7/neopine/internal/term"
)

// AttachScreen is Pine's ATTACHMENT INDEX: the parts of a message.
type AttachScreen struct {
	baseScreen
	f     *Folder
	c     *cachedMsg
	parts []*msg.Part
	sel   int
	top   int
}

func newAttachScreen(f *Folder, c *cachedMsg) *AttachScreen {
	s := &AttachScreen{f: f, c: c, parts: c.parsed.Parts}
	// The cursor starts on an attached message: Return opens it.
	for i, p := range s.parts {
		if isMessagePart(p) && p != c.parsed.Body {
			s.sel = i
			break
		}
	}
	return s
}

func (s *AttachScreen) Title() string { return "ATTACHMENT INDEX" }

func (s *AttachScreen) Info(a *App) string {
	return fmt.Sprintf("Message %d  Attachment %d of %d", s.f.cur+1, s.sel+1, len(s.parts))
}

func (s *AttachScreen) Keys(a *App) []Key {
	return []Key{
		K("?", "Help"), K("<", "MsgText"), K(">", "[View]"), K("P", "PrevAttch"),
		K("N", "NextAttch"), K("S", "Save"), K("O", "OpenWith"), K("|", "Pipe"),
		K("M", "Main Menu"),
	}
}

func (s *AttachScreen) cur() *msg.Part {
	if s.sel < 0 || s.sel >= len(s.parts) {
		return nil
	}
	return s.parts[s.sel]
}

func (s *AttachScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k {
	case "up", "p", "k":
		s.sel = max(0, s.sel-1)
	case "down", "n", "j", "tab":
		s.sel = min(len(s.parts)-1, s.sel+1)
	case "enter", ">", "v", "right":
		return a.viewPart(s.cur(), s.f.acct), true
	case "<", ",", "left", "esc":
		a.Pop()
	case "s":
		return a.savePart(s.cur()), true
	case "o":
		return a.openWith(s.cur()), true
	case "|":
		p := s.cur()
		if p == nil {
			return nil, true
		}
		a.Input("Pipe attachment to command: ", "", func(a *App, v string) tea.Cmd {
			data := string(p.Body)
			return func() tea.Msg {
				out, err := plugin.Run(v, data, nil)
				if err != nil {
					return execDoneMsg{err: err}
				}
				return showTextMsg{title: "PIPE OUTPUT", text: out}
			}
		})
	default:
		return nil, false
	}
	return nil, true
}

func (s *AttachScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	i := ev.Y - 1
	switch ev.Kind {
	case MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case MouseWheelDown:
		s.sel = min(len(s.parts)-1, s.sel+1)
	case MouseClick, MouseDouble:
		if i >= 0 && i < len(s.parts) {
			s.sel = i
			if ev.Kind == MouseDouble {
				return a.viewPart(s.cur(), s.f.acct)
			}
		}
	}
	return nil
}

func (s *AttachScreen) View(a *App, w, h int) []string {
	th := a.th
	out := []string{""}
	for i, p := range s.parts {
		size := humanSize(int64(len(p.Body)))
		if p.IsText() {
			size = fmt.Sprintf("%d lines", strings.Count(string(p.Body), "\n")+1)
		}
		shown := ""
		if s.c.parsed.Body == p {
			shown = "Shown"
		}
		line := fmt.Sprintf("  %-5s %-6s %11s   %s", p.ID, shown, size, describePart(p))
		if p.IsImage() && th.Emoji {
			line += "  🖼️"
		}
		line = msg.Truncate(th.T(line), w, th.Icons.More)
		if i == s.sel {
			out = append(out, th.Selected.Render(msg.Pad(line, w)))
		} else {
			out = append(out, line)
		}
	}
	out = append(out, "")
	if a.imageProto != "" {
		out = append(out, th.Dim.Render(fmt.Sprintf("  Images show in the terminal with %s graphics. O opens one in %s.", a.imageProto, a.viewerFor(true))))
	} else {
		out = append(out, th.Dim.Render(fmt.Sprintf("  Images open in %s.", a.viewerFor(true))))
	}
	return out
}

// viewPart shows a part: text in the pager, images in the terminal, a
// message in the message view. of is the account of its message.
func (a *App) viewPart(p *msg.Part, of *Account) tea.Cmd {
	if p == nil {
		return nil
	}
	if msg.IsCalendar(p) && len(p.Body) <= ical.MaxSize {
		// An invitation: Return answers it (calendar.go).
		if c, err := ical.Read(p.Body); err == nil && c.Method == "REQUEST" {
			return a.answerInvite(c, of)
		}
	}
	switch {
	case isMessagePart(p):
		return a.viewAttached(p, of)
	case p.IsImage():
		if a.imageProto == "" {
			return a.openPart(p)
		}
		iv := &term.ImageView{Data: p.Body, Title: p.Name(), Protocol: a.imageProto, Cols: a.w, Rows: a.h, VT: a.th.VT}
		return tea.Exec(iv, func(err error) tea.Msg {
			a.execs.Add(1)
			if err != nil {
				return execDoneMsg{err: err}
			}
			return nil
		})
	case p.Type == "text/html":
		text, _ := msg.HTMLToStyledList(string(p.Body)) // this screen opens no links: it lists them
		a.Push(newTextScreen("ATTACHED TEXT", text))
	case p.IsText():
		a.Push(newTextScreen("ATTACHED TEXT", string(p.Body)))
	default:
		// A winmail.dat with no files in it: its text.
		if text, ok := msg.WinmailText(p); ok {
			a.Push(newTextScreen("WINMAIL.DAT", text))
			return nil
		}
		return a.openPart(p)
	}
	return nil
}

func (a *App) savePart(p *msg.Part) tea.Cmd {
	if p == nil {
		return nil
	}
	name := p.Name()
	if name == "" {
		name = "attachment-" + p.ID
	}
	def := filepath.Join(a.saveDir(), filepath.Base(name))
	a.Input("SAVE: Copy attachment to file: ", def, func(a *App, v string) tea.Cmd {
		path := expandPath(v, def)
		if _, err := os.Stat(path); err == nil {
			a.Ask(fmt.Sprintf("File %q exists. Overwrite?", filepath.Base(path)), "", func(a *App) tea.Cmd {
				return writePart(a, path, p.Body)
			})
			return nil
		}
		return writePart(a, path, p.Body)
	})
	return nil
}

func writePart(a *App, path string, data []byte) tea.Cmd {
	if err := os.WriteFile(path, data, 0o644); err != nil {
		a.Error("%v", err)
		return nil
	}
	a.Status("Attachment saved to %s (%s)", path, humanSize(int64(len(data))))
	return nil
}

// viewerFor names the program that opens a part, for messages.
func (a *App) viewerFor(image bool) string {
	if image && a.cfg.General.ImageViewer != "" {
		return a.cfg.General.ImageViewer
	}
	return osopen.System()
}

// openPart opens a part in another program: images with image_viewer,
// the rest with the system's opener.
func (a *App) openPart(p *msg.Part) tea.Cmd {
	if p == nil {
		return nil
	}
	cmd := ""
	if p.IsImage() {
		cmd = a.cfg.General.ImageViewer
	}
	return a.openPartWith(p, cmd)
}

// openWith asks for the program that opens a part (Pine's OpenWith).
func (a *App) openWith(p *msg.Part) tea.Cmd {
	if p == nil {
		return nil
	}
	cmd := ""
	if p.IsImage() {
		cmd = a.cfg.General.ImageViewer
	}
	a.Input(fmt.Sprintf("Open with (empty: %s): ", osopen.System()), cmd, func(a *App, v string) tea.Cmd {
		return a.openPartWith(p, strings.TrimSpace(v))
	})
	return nil
}

func (a *App) openPartWith(p *msg.Part, cmd string) tea.Cmd {
	ext := filepath.Ext(p.Name())
	if ext == "" {
		if exts, _ := mime.ExtensionsByType(p.Type); len(exts) > 0 {
			ext = exts[0] // the viewer needs it to know the type
		}
	}
	path, err := tmpFile("neopine-*"+ext, p.Body)
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	name := cmd
	if name == "" {
		name = osopen.System()
	}
	a.Status("Opening %s with %s", firstNonEmpty(p.Name(), p.Type), name)
	open := a.open
	return func() tea.Msg {
		if err := open(path, cmd); err != nil {
			return execDoneMsg{err: err}
		}
		return nil
	}
}

func (s *AttachScreen) Help() string { return helpAttach }

// TextScreen pages through plain text (help, pipe output, attachments).
type TextScreen struct {
	baseScreen
	title string
	text  string
	lines []string
	width int
	top   int
	h     int
}

func newTextScreen(title, text string) *TextScreen { return &TextScreen{title: title, text: text} }

func (s *TextScreen) Title() string { return s.title }

func (s *TextScreen) Info(a *App) string {
	if len(s.lines) > s.h && s.h > 0 {
		return fmt.Sprintf("%d%%", min(100, (s.top+s.h)*100/len(s.lines)))
	}
	return ""
}

func (s *TextScreen) Keys(a *App) []Key {
	return []Key{K("?", "Help"), K("<", "Back"), K("-", "PrevPage"), K("Spc", "NextPage"), K("W", "WhereIs"), K("M", "Main Menu")}
}

func (s *TextScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	page := max(1, s.h-2)
	switch k {
	case "up", "k", "p":
		s.top--
	case "down", "j", "n", "enter":
		s.top++
	case "-", "pgup", "b", "ctrl+y":
		s.top -= page
	case "space", "pgdown", "ctrl+v", "+":
		s.top += page
	case "home":
		s.top = 0
	case "end":
		s.top = len(s.lines)
	case "<", ",", "e", "esc", "left":
		a.Pop()
		return nil, true
	case "w", "/":
		a.Input("Word to search for: ", "", func(a *App, v string) tea.Cmd {
			v = strings.ToLower(strings.TrimSpace(v))
			for i := s.top + 1; i < len(s.lines) && v != ""; i++ {
				if strings.Contains(strings.ToLower(msg.StripStyle(s.lines[i])), v) {
					s.top = i
					return nil
				}
			}
			a.Status("%q not found", v)
			return nil
		})
	default:
		return nil, false
	}
	s.top = max(0, min(s.top, len(s.lines)-s.h))
	return nil, true
}

func (s *TextScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.top -= 3
	case MouseWheelDown:
		s.top += 3
	}
	s.top = max(0, min(s.top, len(s.lines)-s.h))
	return nil
}

func (s *TextScreen) View(a *App, w, h int) []string {
	s.h = h
	if s.width != w {
		s.width = w
		s.lines = msg.Wrap(strings.TrimRight(s.text, "\n"), w-1)
	}
	s.top = max(0, min(s.top, len(s.lines)-h))
	out := make([]string, 0, h)
	for i := s.top; i < min(len(s.lines), s.top+h); i++ {
		l := s.lines[i]
		out = append(out, a.th.StyledLine(a.th.QuoteStyle(msg.QuoteDepth(msg.StripStyle(l))), l))
	}
	return out
}

func (s *TextScreen) Help() string { return helpText }
