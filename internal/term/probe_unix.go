//go:build unix

package term

import (
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	xterm "golang.org/x/term"
)

// Probe asks the terminal for its device attributes (sixel support, VT
// level) and, when not in VT mode, for kitty graphics. It must run before
// the UI takes the terminal. Terminals that do not answer cost the timeout.
func (c *Caps) Probe(timeout time.Duration) {
	fd := int(os.Stdin.Fd())
	if !xterm.IsTerminal(fd) || !xterm.IsTerminal(int(os.Stdout.Fd())) {
		return
	}
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && ws.Col > 0 && ws.Xpixel > 0 {
		c.CellW, c.CellH = int(ws.Xpixel)/int(ws.Col), int(ws.Ypixel)/int(ws.Row)
	}
	old, err := xterm.MakeRaw(fd)
	if err != nil {
		return
	}
	defer xterm.Restore(fd, old)

	var q strings.Builder
	if !c.VT && !c.Kitty {
		// Kitty graphics query; a terminal without it ignores the APC.
		q.WriteString("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\")
	}
	q.WriteString("\x1b[c") // DA1: every VT answers, so it ends the reply
	os.Stdout.WriteString(q.String())

	reply := readUntil(fd, 'c', timeout)
	if strings.Contains(reply, "\x1b_Gi=31;OK") {
		c.Kitty = true
	}
	if i := strings.LastIndex(reply, "\x1b[?"); i >= 0 {
		c.parseDA1(reply[i:])
	}
}

// readUntil reads the reply to a query until the final byte of the DA1
// answer, or the timeout.
func readUntil(fd int, final byte, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	var buf []byte
	b := make([]byte, 256)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(left/time.Millisecond)+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
		r, err := unix.Read(fd, b)
		if err != nil || r <= 0 {
			break
		}
		buf = append(buf, b[:r]...)
		if i := strings.LastIndex(string(buf), "\x1b[?"); i >= 0 && strings.IndexByte(string(buf[i:]), final) > 0 {
			break
		}
	}
	return string(buf)
}

// CellSize returns the character cell size in pixels, asking the kernel.
func CellSize() (w, h int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 {
		return 0, 0
	}
	return int(ws.Xpixel) / int(ws.Col), int(ws.Ypixel) / int(ws.Row)
}
