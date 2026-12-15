package msg

import (
	"slices"
	"strings"
	"testing"
)

var htmlSeeds = []string{
	"",
	"<p>a <b>bold</b> and <i>it</i> <u>un</u></p>",
	"<b>one<br>two</b> three",
	"<b><b>x</b> y</b><b> </b><i></i>",
	"<h1>Title</h1><h2>Sub</h2><h3>x</h3><p>text</p>",
	"<div style=\"display: none\">preview</div><span hidden>no</span>yes",
	"<p>a\x01b\x05c\x1b[31m\u009b2J\xff\xfe</p>",
	"<a href=\"http://x/\x1b]0;t\x07\">l</a><a href=\"&#27;[31m\">m</a><a href='#'>n</a><a href=javascript:x>j</a>",
	"<a href=\"http://x/\">http://x/</a><a href=\"mailto:a@b\">a@b</a><a href=\"http://x/\">again</a>",
	"<blockquote>q<blockquote>qq</blockquote></blockquote>",
	"<ul><li>a<ol><li>b<li>c</ol></ul><ol><li>x</ol>",
	"<table><tr><th>h<td>d</tr><tr><td><table><tr><td>in</table></table>",
	"<pre>  x\n\ty&#13;z&#12;\n</pre>",
	"<img alt=\"pic\x1b\"><img alt=\"\"><hr><br/><script>bad()</script><style>p{}</style>",
	"<b>open<i>both</b>only i</i><u>",
	"<p>&#1;&#2;&#3;&#4;&#5;&#6;&#x9b;&#x85;&#0;&#xd800;</p>",
	strings.Repeat("<div>", 600) + "deep" + strings.Repeat("</div>", 600),
	strings.Repeat("<b><i>", 300) + "<script>x</script><br>styles",
	"<html><head><title>t</title></head><body><center>c</center><address>a</address></body></html>",
	"<table><thead><tr><th>a</th><th colspan=3>b</th></tr></thead><tr><td>1</td><td align=right>2</td><td style='text-align:center'>3</td><td><s>4</s></td></tr><tr><td colspan=9>x</td></tr></table>",
	"<table><caption>c</caption><tr><td><b>h</b><td><b>i</b></tr><tr><td>1<br>2<td><a href=http://x/>l</a></tr><tr><td>" + strings.Repeat("long ", 40) + "<td>y</tr></table>",
}

func FuzzHTML(f *testing.F) {
	for _, s := range htmlSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		defer watchdog(len(src))()
		text, tl := HTMLToText(src)
		styled, sl := HTMLToStyled(src)
		checkClean(t, "text", text, "\n\t")
		checkClean(t, "styled", styled, "\n\t\x01\x02\x03\x04\x05\x06\x07\x08")
		checkStyledLike(t, text, styled)
		if !slices.Equal(tl, sl) {
			t.Fatalf("links differ: %q %q", tl, sl)
		}
		for _, l := range tl {
			checkClean(t, "link", l, "")
		}
		bt, bs, bl, images := renderBoth(src)
		if bt != text || bs != styled || !slices.Equal(bl, tl) {
			t.Fatalf("renderBoth differs")
		}
		// Each picture has a line of each text, or -1 (before the first).
		tn, sn := strings.Count(bt, "\n")+1, strings.Count(bs, "\n")+1
		if len(images) > maxImages {
			t.Fatalf("%d pictures", len(images))
		}
		for _, im := range images {
			checkClean(t, "picture source", im.Src, "")
			checkClean(t, "picture alt", im.Alt, "")
			if im.Line < -1 || im.Line >= sn || im.TextLine < -1 || im.TextLine >= tn {
				t.Fatalf("picture %q at lines %d and %d; the texts have %d and %d lines", im.Src, im.Line, im.TextLine, sn, tn)
			}
		}
	})
}
