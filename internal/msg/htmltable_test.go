package msg

import (
	"fmt"
	"strings"
	"testing"
)

const receiptHTML = `<p>Your order:</p>
<table border="1"><thead><tr><th align="left">Item</th><th>Qty</th><th align="right">Price</th></tr></thead>
<tbody><tr><td>USB-C cable</td><td>2</td><td align="right">$19.98</td></tr>
<tr><td>Keyboard <a href="https://shop.example/kb">info</a></td><td>1</td><td align="right">$129.00</td></tr>
<tr><td colspan="2" align="right"><b>Total</b></td><td align="right"><b>$148.98</b></td></tr></tbody></table>
<p>Thanks.</p>`

func TestHTMLDataTable(t *testing.T) {
	txt, links := HTMLToText(receiptHTML)
	want := `Your order:

Item              Qty      Price
----------------  ---  ---------
USB-C cable         2     $19.98
Keyboard info[1]    1    $129.00
              *Total*  *$148.98*

Thanks.`
	if got, _, _ := strings.Cut(txt, "\n\nLinks:"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if len(links) != 1 || links[0] != "https://shop.example/kb" {
		t.Errorf("links %q", links)
	}
}

func TestHTMLLayoutTables(t *testing.T) {
	for name, src := range map[string]string{
		"presentation": `<table role="presentation"><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>`,
		"one row":      `<table><tr><td>logo</td><td>View in browser</td></tr></table>`,
		"one column":   `<table><tr><td>first</td></tr><tr><td>second</td></tr><tr><td>third</td></tr></table>`,
		"nested":       `<table><tr><td><table><tr><td>x</td><td>y</td></tr></table></td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>`,
		"big cell":     `<table><tr><td>` + strings.Repeat("word ", 100) + `</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>`,
	} {
		txt, _ := HTMLToText(src)
		if strings.Contains(txt, "---") {
			t.Errorf("%s: drawn as a data table:\n%s", name, txt)
		}
	}
}

// A table wider than tableWidth wraps its widest cells; one with too many
// columns becomes running text. No line is wider than the limit.
func TestHTMLWideTable(t *testing.T) {
	row := func(n int, cell string) string {
		return "<tr>" + strings.Repeat("<td>"+cell+"</td>", n) + "</tr>"
	}
	wide := "<table>" + row(4, "a long cell text that needs wrapping") + row(4, "x") + "</table>"
	txt, _ := HTMLToText(wide)
	if !strings.Contains(txt, "a long") || !strings.Contains(txt, "wrapping") {
		t.Fatalf("text lost:\n%s", txt)
	}
	for _, l := range strings.Split(txt, "\n") {
		if Width(l) > tableWidth {
			t.Errorf("line wider than %d: %q", tableWidth, l)
		}
	}
	many := "<table>" + row(30, "cell") + row(30, "cell") + "</table>"
	if txt, _ := HTMLToText(many); strings.Count(txt, "cell") != 60 {
		t.Errorf("30 columns: cells lost:\n%s", txt)
	}
}

func TestHTMLTableInQuote(t *testing.T) {
	txt, _ := HTMLToText(`<blockquote><table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table></blockquote>`)
	for _, l := range strings.Split(strings.TrimSpace(txt), "\n") {
		if l != ">" && !strings.HasPrefix(l, "> ") {
			t.Errorf("line without quote prefix: %q in\n%s", l, txt)
		}
	}
	if !strings.Contains(txt, "> A  B") {
		t.Errorf("no table:\n%s", txt)
	}
}

// Each table line of styled text closes its styles: the screen draws a
// line on its own.
func TestHTMLTableStyleBalanced(t *testing.T) {
	src := `<table><tr><th>Name</th><th>Note</th></tr>
<tr><td><b>bold <i>both</i></b></td><td><s>old</s> new, and <b>a bold cell long enough to wrap in a narrow column of a wide table</b></td></tr>
<tr><td>x</td><td>` + strings.Repeat("filler ", 12) + `</td></tr></table>`
	sty, _ := HTMLToStyled(src)
	for _, l := range strings.Split(sty, "\n") {
		if st := StyleAfter(0, l); st != 0 {
			t.Errorf("line ends in style %d: %q", st, l)
		}
	}
	if !strings.Contains(sty, "\x07old\x08") {
		t.Errorf("no strike marks:\n%q", sty)
	}
}

func TestHTMLStrikeAndNestedList(t *testing.T) {
	txt, _ := HTMLToText(`<p>Was <s>$12</s> <del>$11</del> now $8</p><ul><li>one<ul><li>two<ol><li>three</li></ol></li></ul></li></ul>`)
	for _, want := range []string{"Was ~~$12~~ ~~$11~~ now $8", "* one\n  * two\n    1. three"} {
		if !strings.Contains(txt, want) {
			t.Errorf("no %q in:\n%s", want, txt)
		}
	}
	sty, _ := HTMLToStyled(`<p><strike>gone</strike></p>`)
	if sty != "\x07gone\x08" || StripStyle(sty) != "gone" {
		t.Errorf("styled %q", sty)
	}
}

// Big tables stay fast (the cells are rendered one by one).
func TestHTMLBigTable(t *testing.T) {
	var b strings.Builder
	b.WriteString("<table>")
	for i := range 3000 {
		fmt.Fprintf(&b, "<tr><td>row %d</td><td>%d</td></tr>", i, i*7)
	}
	b.WriteString("</table>")
	txt, _ := HTMLToText(b.String())
	if !strings.Contains(txt, "row 2999") {
		t.Fatal("rows lost")
	}
}
