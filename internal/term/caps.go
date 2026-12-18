// Package term knows about the terminal NeoPine runs on: what it can do
// (UTF-8, colors, mouse, images), the VT output filter for real DEC
// terminals, and the in-terminal image viewers (sixel, kitty, iTerm2).
package term

import (
	"os"
	"strings"
)

// Caps describes the terminal.
type Caps struct {
	Term    string // $TERM
	Program string // $TERM_PROGRAM
	UTF8    bool   // the locale is UTF-8 (or names no charset)
	VT      bool   // a DEC VT terminal (or VT mode was asked for)
	VTLevel int    // 1 VT100, 2 VT220, 3 VT320, 4 VT420, 5 VT520; 0 unknown
	DA1     string // raw primary device attributes reply, if probed

	Sixel bool // DEC sixel graphics
	Kitty bool // kitty graphics protocol
	ITerm bool // iTerm2 inline images
	// Placeholders: kitty Unicode placeholders, which put a picture in
	// the text (kitty 0.28, Ghostty). Other terminals with the kitty
	// protocol do not have them.
	Placeholders bool
	Tmux         bool // inside tmux or screen: escape codes need a wrapper

	CellW, CellH int // character cell size in pixels, 0 when unknown
}

// Detect reads the environment. Probe adds what only the terminal itself
// can tell.
func Detect() Caps { return detect(os.Getenv) }

func detect(getenv func(string) string) Caps {
	c := Caps{Term: getenv("TERM"), Program: getenv("TERM_PROGRAM")}
	cs, err := LookupCharset(localeCodeset(getenv))
	c.UTF8 = cs == nil && err == nil
	t := strings.ToLower(c.Term)
	if vt, level := vtModel(t); vt {
		c.VT, c.VTLevel = true, level
	} else if strings.HasPrefix(t, "dec") || t == "ansi" || t == "dumb" ||
		strings.HasPrefix(t, "wy") || strings.HasPrefix(t, "adm") {
		c.VT = true
	}
	prog := strings.ToLower(c.Program)
	c.Tmux = getenv("TMUX") != "" || strings.HasPrefix(t, "tmux") || strings.HasPrefix(t, "screen")
	switch {
	case strings.Contains(t, "kitty") || getenv("KITTY_WINDOW_ID") != "" || prog == "ghostty" || strings.Contains(t, "ghostty"):
		c.Kitty = true
		// tmux gives the picture to the terminal only with
		// allow-passthrough on: not used there unless images = "kitty".
		c.Placeholders = !c.Tmux
	case prog == "iterm.app" || prog == "wezterm" || getenv("LC_TERMINAL") == "iTerm2":
		c.ITerm = true
	}
	if prog == "wezterm" || strings.HasPrefix(t, "foot") || strings.Contains(t, "mlterm") || strings.Contains(t, "contour") {
		c.Sixel = true
	}
	return c
}

// vtModel reads a DEC model from TERM: "vt" and digits, as vt100,
// vt220-8bit or vt525. level is the first digit of a 3-digit model (vt102
// is 1, vt320 is 3), 0 for others (vt52). "vte" (GNOME) and "vtnt"
// (Windows) are not DEC terminals.
func vtModel(t string) (vt bool, level int) {
	rest, ok := strings.CutPrefix(t, "vt")
	if !ok {
		return false, 0
	}
	n := 0
	for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
		n++
	}
	if n == 0 {
		return false, 0
	}
	if n == 3 && rest[0] <= '5' {
		level = int(rest[0] - '0')
	}
	return true, level
}

// parseReply reads the terminal's answer to Probe's queries.
func (c *Caps) parseReply(reply string) {
	if strings.Contains(reply, "\x1b_Gi=31;OK") {
		c.Kitty = true
	}
	if i := strings.LastIndex(reply, "\x1b[?"); i >= 0 {
		c.parseDA1(reply[i:])
	}
}

// parseDA1 reads a primary device attributes reply: CSI ? Pp ; Ps... c.
func (c *Caps) parseDA1(reply string) {
	c.DA1 = reply
	i := strings.Index(reply, "[?")
	if i < 0 {
		return
	}
	body := reply[i+2:]
	if j := strings.IndexByte(body, 'c'); j >= 0 {
		body = body[:j]
	}
	params := strings.Split(body, ";")
	if len(params) == 0 {
		return
	}
	switch params[0] {
	case "1", "6":
		if c.VTLevel == 0 {
			c.VTLevel = 1
		}
	case "62":
		c.VTLevel = 2
	case "63":
		c.VTLevel = 3
	case "64":
		c.VTLevel = 4
	case "65":
		c.VTLevel = 5
	}
	for _, p := range params[1:] {
		if p == "4" {
			c.Sixel = true
		}
	}
}

// InlineKitty reports whether pictures go in the message text as kitty
// Unicode placeholders. pref is the "images" setting. "external" is about
// the full-size view of one picture (BestImage), so it does not turn the
// placeholders off: a user who opens pictures in another program still
// wants sharp ones in the text. "kitty" asks for them on any terminal
// (tmux). "sixel" and "iterm" say that the terminal is not kitty. "off"
// is no pictures at all.
func (c Caps) InlineKitty(pref string) bool {
	switch pref {
	case "kitty":
		return true
	case "sixel", "iterm", "off":
		return false
	}
	return c.Placeholders
}

// BestImage returns the image protocol to use: sixel, kitty, iterm or "".
func (c Caps) BestImage(pref string) string {
	switch pref {
	case "external", "off", "none", "no":
		return ""
	case "sixel", "kitty", "iterm":
		return pref
	}
	switch {
	case c.Kitty:
		return "kitty"
	case c.ITerm:
		return "iterm"
	case c.Sixel:
		return "sixel"
	}
	return ""
}
