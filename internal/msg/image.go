package msg

import (
	"math"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// Image is a picture in the body: an <img> element of an HTML body, or a
// picture a plain text names in Markdown form (textImages).
type Image struct {
	Src  string // "https://...", "http://...", "cid:..." or "data:image/..."
	Alt  string
	W, H int // the size the mail gives (width and height), 0 = none
	// Line is the line of Parsed.Styled the picture comes after, and
	// TextLine the line of Parsed.Text: -1 = before the first line, a
	// number past the last line = after the text.
	Line, TextLine int
	// Lead: the picture is the first thing of its line (as a product
	// picture left of its text). It reads better before that line.
	Lead bool
	// Alone: the line of the text is nothing but pictures in Markdown
	// form ("![](https://...)"). When the viewer has all of them, it
	// shows them in place of that line.
	Alone bool
}

// maxImages is the most pictures taken from one HTML body. Real mail has
// tens; the rest shows as its alt text only.
const maxImages = 100

// Web reports whether the picture is on the web: showing it asks a server
// for it, and the server learns that the mail was read.
func (i Image) Web() bool {
	return strings.HasPrefix(i.Src, "https://") || strings.HasPrefix(i.Src, "http://")
}

// CID is the Content-ID of the part that holds the picture ("" = none).
func (i Image) CID() string {
	if len(i.Src) > 4 && strings.EqualFold(i.Src[:4], "cid:") {
		return i.Src[4:]
	}
	return ""
}

// PartByCID returns the part with a Content-ID, or nil.
func (p *Parsed) PartByCID(cid string) *Part {
	if cid == "" {
		return nil
	}
	for _, part := range p.Parts {
		if part.ContentID == cid {
			return part
		}
	}
	return nil
}

// ImagesToEnd puts the pictures after the text: a filter changed the
// text, so their lines are not known any more.
func (p *Parsed) ImagesToEnd() {
	for i := range p.Images {
		p.Images[i].Line, p.Images[i].TextLine, p.Images[i].Lead = math.MaxInt, math.MaxInt, false
		p.Images[i].Alone = false
	}
}

// mdImage is a picture in Markdown form with an address on the web:
// ![alt text](https://host/picture.png "title"). Some senders make the
// plain text part of a mail from its HTML part and write pictures so.
var mdImage = regexp.MustCompile(`!\[([^\]\n]*)\]\(\s*<?([hH][tT][tT][pP][sS]?://[^\s<>()"]+)>?(?:\s+"[^"\n]*")?\s*\)`)

// textImages finds the pictures a plain text names in Markdown form. A
// quoted line (a reply) gives none: its pictures belong to an old mail.
func textImages(text string) []Image {
	if !strings.Contains(text, "![") {
		return nil
	}
	var out []Image
	for n, line := range strings.Split(text, "\n") {
		if len(out) >= maxImages {
			break
		}
		if !strings.Contains(line, "![") || QuoteDepth(line) > 0 {
			continue
		}
		locs := mdImage.FindAllStringSubmatchIndex(line, maxImages-len(out))
		if len(locs) == 0 {
			continue
		}
		// What is on the line besides the pictures.
		rest, last := "", 0
		for _, l := range locs {
			rest += line[last:l[0]]
			last = l[1]
		}
		alone := strings.TrimSpace(rest+line[last:]) == ""
		for i, l := range locs {
			src := cleanLine(line[l[4]:l[5]])
			colon := strings.Index(src, "://")
			out = append(out, Image{
				Src: strings.ToLower(src[:colon]) + src[colon:], Alt: strings.TrimSpace(cleanLine(line[l[2]:l[3]])),
				Line: n, TextLine: n, Alone: alone,
				Lead: i == 0 && strings.TrimSpace(line[:l[0]]) == "",
			})
		}
	}
	return out
}

// image takes an <img> element. The picture goes with the line that is
// written now (see place). lead: nothing is on that line before it.
func (r *htmlRenderer) image(n *html.Node, lead bool) {
	if len(r.images) >= maxImages {
		return
	}
	src := cleanLine(strings.TrimSpace(attr(n, "src")))
	switch low := strings.ToLower(src[:min(len(src), 11)]); {
	case strings.HasPrefix(low, "https://"), strings.HasPrefix(low, "http://"):
		src = low[:strings.Index(low, "://")] + src[strings.Index(low, "://"):]
	case strings.HasPrefix(low, "//"):
		src = "https:" + src
	case strings.HasPrefix(low, "cid:"), strings.HasPrefix(low, "data:image/"):
	default:
		return // no source, or a path that means nothing in a mail
	}
	w, h := pixels(attr(n, "width")), pixels(attr(n, "height"))
	if (w > 0 && w <= 2) || (h > 0 && h <= 2) {
		return // a tracking pixel or a spacer
	}
	r.images = append(r.images, Image{Src: src, Alt: cleanLine(strings.TrimSpace(attr(n, "alt"))), W: w, H: h, Lead: lead})
	r.pending = append(r.pending, len(r.images)-1)
}

// pixels reads a width or height attribute: "140" or "140px". A percent
// or anything else gives 0.
func pixels(s string) int {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "px")
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' || n > 100000 {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// place gives the pictures that wait the line they come after: the line
// that is written now (written = true), or the last line before it.
func (r *htmlRenderer) place(written bool) {
	if len(r.pending) == 0 || r.hold > 0 {
		return
	}
	line := r.rawLines()
	if !written {
		line--
	}
	r.placeAt(line, written)
}

// placeAt puts the pictures that wait after a line. own: it is the line
// they are a part of (only there a picture can lead).
func (r *htmlRenderer) placeAt(line int, own bool) {
	for _, i := range r.pending {
		r.images[i].Line = line
		r.images[i].Lead = r.images[i].Lead && own
	}
	r.pending = r.pending[:0]
}

// rawLines is the number of lines written. It counts only what is new
// since the last call.
func (r *htmlRenderer) rawLines() int {
	s := r.out.String()
	r.nl += strings.Count(s[r.counted:], "\n")
	r.counted = len(s)
	return r.nl
}

// finalLines turns the lines of the pictures, counted in the raw output,
// into lines of the finished text: idx maps a raw line to its line there
// (see collapseBlankIdx), lines is the number of lines of the text.
func finalLines(images []Image, idx []int, lines int) {
	for i := range images {
		l := images[i].Line
		switch {
		case l < 0 || len(idx) == 0:
			l = -1
		default:
			l = idx[min(l, len(idx)-1)]
		}
		images[i].Line = min(l, lines-1)
	}
}
