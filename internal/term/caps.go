// Package term knows about the terminal NeoPine runs on: what it can do
// (UTF-8, colors, mouse, images), the VT output filter for real DEC
// terminals, and the in-terminal image viewers (sixel, kitty, iTerm2).
package term

import (
	"os"
	"strconv"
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

	CellW, CellH int // character cell size in pixels, 0 when unknown
}

// Detect reads the environment. Probe adds what only the terminal itself
// can tell.
func Detect() Caps {
	c := Caps{Term: os.Getenv("TERM"), Program: os.Getenv("TERM_PROGRAM")}
	cs, err := LookupCharset(LocaleCodeset())
	c.UTF8 = cs == nil && err == nil
	t := strings.ToLower(c.Term)
	switch {
	case strings.HasPrefix(t, "vt") || strings.HasPrefix(t, "dec") ||
		t == "ansi" || t == "dumb" || strings.HasPrefix(t, "wy") || strings.HasPrefix(t, "adm"):
		c.VT = true
		if len(t) >= 3 && t[0] == 'v' && t[1] == 't' {
			if n, err := strconv.Atoi(strings.TrimLeftFunc(t[2:], func(r rune) bool { return r < '0' || r > '9' })[:1]); err == nil {
				c.VTLevel = n
			}
		}
	}
	prog := strings.ToLower(c.Program)
	switch {
	case strings.Contains(t, "kitty") || os.Getenv("KITTY_WINDOW_ID") != "" || prog == "ghostty" || strings.Contains(t, "ghostty"):
		c.Kitty = true
	case prog == "iterm.app" || prog == "wezterm" || os.Getenv("LC_TERMINAL") == "iTerm2":
		c.ITerm = true
	}
	if prog == "wezterm" || strings.HasPrefix(t, "foot") || strings.Contains(t, "mlterm") || strings.Contains(t, "contour") {
		c.Sixel = true
	}
	return c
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
