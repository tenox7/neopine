package msg

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Data tables (a receipt, a price list, numbers in a business mail) are
// drawn as aligned columns, like a text browser. Most tables in HTML mail
// only lay out the page (a newsletter grid); they stay running text.
const (
	tableWidth    = 78   // widest table: cells wrap to fit, else running text
	tableMinCol   = 8    // narrowest column a cell may wrap to (WrapLine's least)
	tableMaxCols  = 20   // more columns: running text
	tableMaxCells = 5000 // more cells: running text
	tableMaxCell  = 400  // a cell with more text is page layout
	tableGap      = "  "
)

type tableCell struct {
	node  *html.Node
	lines []string // the cell rendered; style marks balanced on each line
	span  int
	align byte // 'l', 'r', 'c', 0 = not set
}

type tableRow struct {
	cells  []tableCell
	header bool
}

// table draws n as aligned columns and returns true, or returns false for
// a layout table, which the caller renders as running text.
func (r *htmlRenderer) table(n *html.Node) bool {
	images, pending := len(r.images), len(r.pending)
	r.hold++
	ok := r.dataTable(n)
	r.hold--
	if !ok {
		// The cells are walked again as running text: their pictures too.
		r.images, r.pending = r.images[:images], r.pending[:pending]
		return false
	}
	r.place(false) // the pictures of a table go after it
	return true
}

func (r *htmlRenderer) dataTable(n *html.Node) bool {
	if role := strings.ToLower(attr(n, "role")); role == "presentation" || role == "none" {
		return false
	}
	var caption *html.Node
	var rows []tableRow
	cells := 0
	addRow := func(tr *html.Node, head bool) {
		row := tableRow{header: head}
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || (c.DataAtom != atom.Td && c.DataAtom != atom.Th) || hidden(c) {
				continue
			}
			span, _ := strconv.Atoi(strings.TrimSpace(attr(c, "colspan")))
			row.cells = append(row.cells, tableCell{node: c, span: min(max(span, 1), tableMaxCols+1), align: cellAlign(c)})
			cells++
		}
		rows = append(rows, row)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || hidden(c) {
			continue
		}
		switch c.DataAtom {
		case atom.Caption:
			caption = c
		case atom.Tr:
			addRow(c, false)
		case atom.Thead, atom.Tbody, atom.Tfoot:
			for tr := c.FirstChild; tr != nil; tr = tr.NextSibling {
				if tr.Type == html.ElementNode && tr.DataAtom == atom.Tr && !hidden(tr) {
					addRow(tr, c.DataAtom == atom.Thead)
				}
			}
		}
	}

	// A data table: 2 rows or more with 2 cells or more, no table inside.
	ncol, multi := 0, 0
	for _, row := range rows {
		w := 0
		for _, c := range row.cells {
			w += c.span
			if hasTable(c.node) {
				return false
			}
		}
		ncol = max(ncol, w)
		if len(row.cells) >= 2 {
			multi++
		}
	}
	if multi < 2 || ncol > tableMaxCols || cells > tableMaxCells {
		return false
	}
	for i := range rows {
		for j := range rows[i].cells {
			c := &rows[i].cells[j]
			c.lines = r.cellLines(c.node)
			if utf8.RuneCountInString(StripStyle(strings.Join(c.lines, " "))) > tableMaxCell {
				return false
			}
		}
		if !rows[i].header {
			rows[i].header = allTag(rows[i].cells, atom.Th) || (i == 0 && len(rows) > 2 && allBold(rows[i].cells))
		}
	}

	// Column widths from the cells that span one column, then room for
	// the wider ones.
	w := make([]int, ncol)
	cols := func(row tableRow, f func(c *tableCell, col int)) {
		col := 0
		for j := range row.cells {
			if col >= ncol {
				break
			}
			f(&row.cells[j], col)
			col += row.cells[j].span
		}
	}
	for _, row := range rows {
		cols(row, func(c *tableCell, col int) {
			if c.span == 1 {
				w[col] = max(w[col], linesWidth(c.lines))
			}
		})
	}
	for _, row := range rows {
		cols(row, func(c *tableCell, col int) {
			if c.span > 1 {
				end := min(col+c.span, ncol) - 1
				if need := linesWidth(c.lines) - spanWidth(w, col, end); need > 0 {
					w[end] += need
				}
			}
		})
	}
	limit := tableWidth - 2*r.quote
	for spanWidth(w, 0, ncol-1) > limit {
		i := 0
		for j := range w {
			if w[j] > w[i] {
				i = j
			}
		}
		if w[i] <= tableMinCol {
			return false // too many columns: running text
		}
		w[i]--
	}
	right := numericCols(rows, ncol, cols)

	if caption != nil {
		r.flushLine()
		r.walk(caption)
	}
	r.flushLine()
	for _, row := range rows {
		var parts [][]string // per cell: its lines at its width
		var widths []int
		var aligns []byte
		height := 0
		cols(row, func(c *tableCell, col int) {
			cw := spanWidth(w, col, min(col+c.span, ncol)-1)
			lines := wrapCell(c.lines, cw)
			parts, widths = append(parts, lines), append(widths, cw)
			al := c.align
			if al == 0 && right[col] && c.span == 1 {
				al = 'r'
			}
			aligns = append(aligns, al)
			height = max(height, len(lines))
		})
		for k := 0; k < height; k++ {
			var b strings.Builder
			for j, lines := range parts {
				if j > 0 {
					b.WriteString(tableGap)
				}
				s := ""
				if k < len(lines) {
					s = lines[k]
				}
				b.WriteString(alignCell(s, widths[j], aligns[j]))
			}
			r.tableLine(strings.TrimRight(b.String(), " "))
		}
		if row.header {
			var b strings.Builder
			for i, x := range w {
				if i > 0 {
					b.WriteString(tableGap)
				}
				b.WriteString(strings.Repeat("-", x))
			}
			r.tableLine(b.String())
		}
	}
	r.block()
	return true
}

// tableLine writes one finished line of a table, spaces kept.
func (r *htmlRenderer) tableLine(s string) {
	r.line.WriteString(s)
	r.content = true
	r.flushLine()
}

// cellLines renders the content of a cell on its own, with the links
// numbered in the mail's list. Blank lines go.
func (r *htmlRenderer) cellLines(n *html.Node) []string {
	if r.linkIdx == nil {
		r.linkIdx = map[string]int{}
	}
	sub := &htmlRenderer{styled: r.styled, marks: r.marks, links: r.links, linkIdx: r.linkIdx, images: r.images, hold: 1,
		curLink: r.curLink, startLink: r.curLink} // a table in a link: its text is the link too
	sub.walk(n)
	sub.flushLine()
	r.links = sub.links
	r.wrote += sub.wrote
	for i := len(r.images); i < len(sub.images); i++ {
		r.pending = append(r.pending, i) // placed by the table that holds the cell
	}
	r.images = sub.images
	var out []string
	for _, l := range strings.Split(sub.out.String(), "\n") {
		if strings.TrimSpace(StripStyle(l)) != "" {
			out = append(out, l)
		}
	}
	return out
}

// wrapCell wraps the lines of a cell to width; each line closes the
// styles and the link it opens, so the next column starts plain.
func wrapCell(lines []string, width int) []string {
	var out []string
	for _, l := range lines {
		if Width(StripStyle(l)) <= width {
			out = append(out, l)
			continue
		}
		for _, p := range WrapLine(l, width) {
			out = append(out, p+StyleClose(StyleAfter(0, p))+LinkClose(LinkAfter(0, p)))
		}
	}
	return out
}

func alignCell(s string, width int, align byte) string {
	pad := width - Width(StripStyle(s))
	switch {
	case pad <= 0:
		return s
	case align == 'r':
		return strings.Repeat(" ", pad) + s
	case align == 'c':
		return strings.Repeat(" ", pad/2) + s + strings.Repeat(" ", pad-pad/2)
	}
	return s + strings.Repeat(" ", pad)
}

func linesWidth(lines []string) int {
	w := 0
	for _, l := range lines {
		w = max(w, Width(StripStyle(l)))
	}
	return w
}

// spanWidth is the width of columns from to to, gaps included.
func spanWidth(w []int, from, to int) int {
	n := 0
	for i := from; i <= to && i < len(w); i++ {
		n += w[i]
	}
	return n + len(tableGap)*max(0, to-from)
}

// cellAlign reads align="right" or style="text-align:right".
func cellAlign(n *html.Node) byte {
	a := strings.ToLower(strings.TrimSpace(attr(n, "align")))
	if st := strings.ToLower(strings.ReplaceAll(attr(n, "style"), " ", "")); a == "" {
		if _, v, ok := strings.Cut(st, "text-align:"); ok {
			a, _, _ = strings.Cut(v, ";")
		}
	}
	switch a {
	case "right", "end":
		return 'r'
	case "center", "middle":
		return 'c'
	case "left", "start", "justify":
		return 'l'
	}
	return 0
}

var numericRE = regexp.MustCompile(`^[-+±]?[$€£¥]?\s?[0-9][0-9.,' ]*\s?(%|[kKmMbB]|[A-Z]{3}|[$€£¥]|zł)?$`)

// numericCols finds the columns whose body cells are all numbers or
// amounts: they are aligned right, like a spreadsheet.
func numericCols(rows []tableRow, ncol int, cols func(tableRow, func(*tableCell, int))) []bool {
	num := make([]int, ncol)
	other := make([]bool, ncol)
	for _, row := range rows {
		if row.header {
			continue
		}
		cols(row, func(c *tableCell, col int) {
			if c.span != 1 || len(c.lines) == 0 {
				return
			}
			t := strings.TrimSpace(StripStyle(strings.Join(c.lines, " ")))
			if numericRE.MatchString(t) {
				num[col]++
			} else {
				other[col] = true
			}
		})
	}
	out := make([]bool, ncol)
	for i := range out {
		out[i] = num[i] > 0 && !other[i]
	}
	return out
}

func hasTable(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (c.DataAtom == atom.Table || hasTable(c)) {
			return true
		}
	}
	return false
}

func allTag(cells []tableCell, a atom.Atom) bool {
	for _, c := range cells {
		if c.node.DataAtom != a {
			return false
		}
	}
	return len(cells) > 0
}

// allBold: every cell with text is bold all through (an Outlook table
// has its header in <b>, not <th>).
func allBold(cells []tableCell) bool {
	some := false
	for _, c := range cells {
		if strings.TrimSpace(textOf(c.node)) == "" {
			continue
		}
		if !boldText(c.node, false) {
			return false
		}
		some = true
	}
	return some
}

// boldText tells whether all the text under n is inside b or strong.
func boldText(n *html.Node, bold bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.TextNode:
			if !bold && strings.TrimSpace(c.Data) != "" {
				return false
			}
		case html.ElementNode:
			if !boldText(c, bold || c.DataAtom == atom.B || c.DataAtom == atom.Strong) {
				return false
			}
		}
	}
	return true
}
