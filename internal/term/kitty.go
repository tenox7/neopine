package term

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// Kitty Unicode placeholders: a picture inside normal text.
//
// The picture is sent once with an ID (KittySend). After that, cells
// with the character U+10EEEE show it: the foreground color is the ID,
// and two combining characters give the row and the column of the cell
// in the picture (KittyRows). The cells are text, so the UI can scroll,
// clip and redraw them as it does all other text. kitty 0.28 and Ghostty
// have this; see "Unicode placeholders" in kitty's graphics protocol.

// KittyPlaceholder is the character of a cell that shows a picture.
const KittyPlaceholder = '\U0010EEEE'

// Picture IDs go in a 256-color foreground. 0-15 are the ANSI colors,
// which a renderer may write in another way: they are not used.
const (
	KittyMinID = 16
	KittyMaxID = 255
)

// KittyMaxCells is the most rows or columns a placeholder can number.
const KittyMaxCells = len(kittyDiacritics)

// KittySend returns the escape codes that give kitty a PNG picture with
// an ID, to show in a box of cols x rows cells. The picture is made to
// fit the box, its aspect kept. kitty sends no answer (q=2).
func KittySend(png []byte, id, cols, rows int) string {
	if len(png) == 0 || id < KittyMinID || id > KittyMaxID {
		return ""
	}
	data := base64.StdEncoding.EncodeToString(png)
	var b strings.Builder
	b.Grow(len(data) + len(data)/4096*16 + 64)
	first := true
	for first || len(data) > 0 {
		n := min(4096, len(data))
		more := 0
		if len(data) > n {
			more = 1
		}
		if first {
			fmt.Fprintf(&b, "\x1b_Ga=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,m=%d;", id, cols, rows, more)
			first = false
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;", more)
		}
		b.WriteString(data[:n])
		b.WriteString("\x1b\\")
		data = data[n:]
	}
	return b.String()
}

// KittyDelete returns the escape codes that remove pictures from kitty
// and free their memory.
func KittyDelete(ids ...int) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id)
	}
	return b.String()
}

// KittyRows returns the text lines that show picture id in a box of
// cols x rows cells. Every cell has its row and column, so a part of a
// line drawn alone is still right.
func KittyRows(id, cols, rows int) []string {
	cols, rows = min(cols, KittyMaxCells), min(rows, KittyMaxCells)
	if id < KittyMinID || id > KittyMaxID || cols <= 0 || rows <= 0 {
		return nil
	}
	out := make([]string, rows)
	var b strings.Builder
	for r := range rows {
		b.Reset()
		fmt.Fprintf(&b, "\x1b[38;5;%dm", id)
		for c := range cols {
			b.WriteRune(KittyPlaceholder)
			b.WriteRune(kittyDiacritics[r])
			b.WriteRune(kittyDiacritics[c])
		}
		b.WriteString("\x1b[39m")
		out[r] = b.String()
	}
	return out
}

// TmuxPass wraps escape codes so that tmux gives them to the terminal it
// runs in (needs "set -g allow-passthrough on").
func TmuxPass(seq string) string {
	var b strings.Builder
	for _, part := range strings.SplitAfter(seq, "\x1b\\") {
		if part == "" {
			continue
		}
		b.WriteString("\x1bPtmux;")
		b.WriteString(strings.ReplaceAll(part, "\x1b", "\x1b\x1b"))
		b.WriteString("\x1b\\")
	}
	return b.String()
}
