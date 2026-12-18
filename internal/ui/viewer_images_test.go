package ui

import (
	"bytes"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/term"
	"github.com/tenox7/neopine/internal/webimage"
)

func testPNG(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// pictureServer is a web server with pictures. It counts the requests.
type pictureServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func newPictureServer(t *testing.T) *pictureServer {
	ps := &pictureServer{hits: map[string]int{}}
	ps.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.mu.Lock()
		ps.hits[r.URL.Path]++
		ps.mu.Unlock()
		switch r.URL.Path {
		case "/one.png":
			w.Write(testPNG(160, 120, color.RGBA{200, 30, 30, 255}))
		case "/two.png":
			w.Write(testPNG(140, 140, color.RGBA{30, 30, 200, 255}))
		case "/tiny.png", "/track.gif":
			w.Write(testPNG(2, 2, color.White))
		case "/text.png":
			w.Write([]byte("<html>not a picture</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ps.Close)
	return ps
}

func (ps *pictureServer) count(path string) int {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.hits[path]
}

func (ps *pictureServer) total() int {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	n := 0
	for _, c := range ps.hits {
		n += c
	}
	return n
}

// pictureMail is an HTML mail as shops send it: a logo that is a part of
// the mail (cid:), a picture inside the HTML (data:), two pictures and a
// tracking pixel on the web, a spacer, and one image attachment.
func pictureMail(web string, extra string) []byte {
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	var text strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&text, "<p>Line %d of the text.</p>\n", i)
	}
	html := `<html><body>
<p>Hello</p>
<p><img src="cid:logo@example.org" alt="Shop logo" width="80" height="40"></p>
<p>Inline <img src="data:image/png;base64,` + b64(testPNG(64, 32, color.RGBA{0, 160, 0, 255})) + `" alt="Data picture"></p>
<table role="presentation"><tr>
<td><a href="https://shop.example/1"><img src="` + web + `/one.png" alt="Image of One"></a><br>Product one</td>
<td><img src="` + web + `/two.png" alt="Image of Two"><br>Product two</td>
</tr></table>
<img src="` + web + `/track.gif" width="1" height="1">
<img src="` + web + `/tiny.png">
` + extra + `
` + text.String() + `
<p>Bye</p>
</body></html>`
	return []byte("From: Shop <shop@example.org>\r\nTo: you@neopine.example\r\nSubject: pictures\r\n" +
		"Message-ID: <pictures@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"mix\"\r\n\r\n" +
		"--mix\r\nContent-Type: multipart/related; boundary=\"rel\"\r\n\r\n" +
		"--rel\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n" +
		"--rel\r\nContent-Type: image/png\r\nContent-ID: <logo@example.org>\r\nContent-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: inline; filename=\"logo.png\"\r\n\r\n" + b64(testPNG(80, 40, color.RGBA{250, 200, 0, 255})) + "\r\n--rel--\r\n" +
		"--mix\r\nContent-Type: image/png; name=\"photo.png\"\r\nContent-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: attachment; filename=\"photo.png\"\r\n\r\n" + b64(testPNG(300, 200, color.RGBA{90, 90, 90, 255})) + "\r\n--mix--\r\n")
}

// pictureViewer opens the picture mail in the viewer.
func pictureViewer(t *testing.T, general string, kitty bool, extra string) (*testApp, *ViewerScreen, *pictureServer) {
	t.Helper()
	return mailViewer(t, general, kitty, func(web string) []byte { return pictureMail(web, extra) })
}

// mailViewer opens a mail with the subject "pictures" in the viewer. The
// mail gets the address of a picture server on this computer.
func mailViewer(t *testing.T, general string, kitty bool, mail func(web string) []byte) (*testApp, *ViewerScreen, *pictureServer) {
	t.Helper()
	ps := newPictureServer(t)
	ta := newTestAppWith(t, general, "type = \"demo\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	client := webimage.New()
	client.AllowLocal = true // the test server is on this computer
	ta.a.webimg = client
	ta.a.inlineKitty = kitty
	ta.a.cellW, ta.a.cellH = 10, 20
	if err := ta.ac.Store.Append(context.Background(), "INBOX", mail(ps.URL), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	f := ta.a.folder
	f.cur = -1
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && e.Subject == "pictures" {
			f.cur = i
		}
	}
	if f.cur < 0 {
		t.Fatal("the test message is not in the index")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || v.c == nil {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	return ta, v, ps
}

// pictureRows returns how many picture lines belong to the first line
// with the text (before or after it).
func pictureRows(t *testing.T, v *ViewerScreen, text string) int {
	t.Helper()
	src, n := v.lines[rowOf(t, v, text)].src, 0
	for _, l := range v.lines {
		if l.kind == lkImage && l.src == src {
			n++
		}
	}
	return n
}

// firstPicture returns the row of the first picture line that belongs
// to the first line with the text.
func firstPicture(t *testing.T, v *ViewerScreen, text string) int {
	t.Helper()
	src := v.lines[rowOf(t, v, text)].src
	for i, l := range v.lines {
		if l.kind == lkImage && l.src == src {
			return i
		}
	}
	t.Fatalf("no picture at %q", text)
	return -1
}

func viewerText(v *ViewerScreen) string {
	var b strings.Builder
	for _, l := range v.lines {
		if l.kind != lkImage {
			b.WriteString(msg.StripStyle(l.text) + "\n")
		}
	}
	return b.String()
}

// web_images = ask: pictures of the mail itself show at once; the web
// is asked only after Y; a tracking pixel is never asked for.
func TestViewerPicturesAsk(t *testing.T) {
	ta, v, ps := pictureViewer(t, "web_images = \"ask\"\n", false, "")
	if n := ps.total(); n != 0 {
		t.Fatalf("the web server got %d requests before Y: %v", n, ps.hits)
	}
	for _, alt := range []string{"[Shop logo]", "[Data picture]"} {
		if pictureRows(t, v, alt) == 0 {
			t.Errorf("no picture after %q", alt)
		}
	}
	for _, alt := range []string{"[Image of One]", "[Image of Two]"} {
		if pictureRows(t, v, alt) != 0 {
			t.Errorf("a web picture after %q before Y", alt)
		}
	}
	if !strings.Contains(viewerText(v), "[ 3 web pictures are not shown. Y loads them from the web ]") {
		t.Errorf("no note about the web pictures:\n%s", viewerText(v)[:600])
	}
	// The attachment: a caption and the picture, after the text.
	if pictureRows(t, v, "photo.png  300x200") == 0 || rowOf(t, v, "photo.png  300x200") < rowOf(t, v, "Bye") {
		t.Errorf("the attachment is not shown after the text")
	}
	// Half blocks on this terminal.
	if l := v.lines[firstPicture(t, v, "[Shop logo]")]; !strings.Contains(l.text, "▀") {
		t.Errorf("the picture is not drawn with half blocks: %q", l.text)
	}
	// A picture that begins its line is before it; one in a line, after.
	if firstPicture(t, v, "[Shop logo]") > rowOf(t, v, "[Shop logo]") {
		t.Errorf("the logo begins its line, but it is after the line")
	}
	if firstPicture(t, v, "[Data picture]") < rowOf(t, v, "[Data picture]") {
		t.Errorf("the data picture is in its line, but it is before the line")
	}

	ta.key("y")
	ta.a.View()
	if ps.count("/one.png") != 1 || ps.count("/two.png") != 1 || ps.count("/tiny.png") != 1 {
		t.Errorf("requests after Y: %v", ps.hits)
	}
	if ps.count("/track.gif") != 0 {
		t.Errorf("the tracking pixel was asked for")
	}
	for _, alt := range []string{"[Image of One]", "[Image of Two]"} {
		if pictureRows(t, v, alt) == 0 {
			t.Errorf("no picture after %q after Y", alt)
		}
	}
	if s := viewerText(v); strings.Contains(s, "web picture") || strings.Contains(s, "did not load") {
		t.Errorf("a note after all pictures loaded:\n%s", s[:600])
	}
	if got := v.imgs.count(imgHidden, false); got != 1 {
		t.Errorf("%d hidden pictures, want 1 (the 2x2 spacer)", got)
	}

	// Another message and back: nothing is loaded again.
	before := ps.total()
	ta.key("p")
	if other, _ := ta.a.top().(*ViewerScreen); other == nil || other == v {
		t.Fatalf("P did not open the message before")
	}
	ta.key("n")
	ta.a.View()
	v2, _ := ta.a.top().(*ViewerScreen)
	if v2 == nil || v2 == v || v2.imgs != v.imgs {
		t.Fatalf("the message opened again does not have its pictures")
	}
	if ps.total() != before {
		t.Errorf("pictures were loaded again: %v", ps.hits)
	}
	if pictureRows(t, v2, "[Image of One]") == 0 {
		t.Errorf("no picture after the message opened again")
	}
}

func TestViewerPicturesAlways(t *testing.T) {
	_, v, ps := pictureViewer(t, "web_images = \"always\"\n", false, "")
	if ps.count("/one.png") != 1 || ps.count("/two.png") != 1 || ps.count("/track.gif") != 0 {
		t.Errorf("requests: %v", ps.hits)
	}
	if pictureRows(t, v, "[Image of One]") == 0 {
		t.Errorf("no picture")
	}
}

// A picture that does not load gives one note, and Y tries it again.
func TestViewerPicturesFail(t *testing.T) {
	ps0 := newPictureServer(t)
	extra := `<p><img src="` + ps0.URL + `/missing.png" alt="Gone"></p><p><img src="` + ps0.URL + `/text.png" alt="Not a picture"></p>`
	ta, v, _ := pictureViewer(t, "web_images = \"always\"\n", false, extra)
	if got := v.imgs.count(imgFailed, false); got != 2 {
		t.Fatalf("%d failed pictures, want 2", got)
	}
	if s := viewerText(v); !strings.Contains(s, "[ 2 pictures did not load: the server answered 404 ]") {
		t.Errorf("no note about the failed pictures:\n%s", s[:600])
	}
	if pictureRows(t, v, "[Gone]") != 0 || pictureRows(t, v, "[Not a picture]") != 0 {
		t.Errorf("a failed picture has lines")
	}
	ta.key("y")
	if ps0.count("/missing.png") != 2 {
		t.Errorf("Y did not try the failed picture again: %v", ps0.hits)
	}
}

func TestViewerPicturesNever(t *testing.T) {
	ta, v, ps := pictureViewer(t, "web_images = \"never\"\n", false, "")
	ta.key("y")
	if ps.total() != 0 {
		t.Errorf("requests with web_images = never: %v", ps.hits)
	}
	if !strings.Contains(ta.a.status, "off") {
		t.Errorf("status %q", ta.a.status)
	}
	if strings.Contains(viewerText(v), "web picture") {
		t.Errorf("a note with web_images = never")
	}
	if pictureRows(t, v, "[Shop logo]") == 0 {
		t.Errorf("the picture of the mail itself is not shown")
	}
}

// No client (as in all other tests): a web picture fails, nothing is asked.
func TestViewerPicturesNoWeb(t *testing.T) {
	ta, v, ps := pictureViewer(t, "web_images = \"ask\"\n", false, "")
	ta.a.webimg = nil
	ta.key("y")
	if ps.total() != 0 || v.imgs.count(imgFailed, true) != 3 {
		t.Errorf("requests %v, failed %d", ps.hits, v.imgs.count(imgFailed, true))
	}
}

// On kitty the picture goes to the terminal once, and its lines are
// placeholder cells with its ID. Leaving the message removes it there.
func TestViewerPicturesKitty(t *testing.T) {
	ta, v, _ := pictureViewer(t, "web_images = \"always\"\n", true, "")
	sent := strings.Join(ta.raw, "")
	ready := 0
	for _, im := range v.imgs.imgs {
		if im.state != imgReady {
			continue
		}
		ready++
		if im.id < term.KittyMinID || !im.shown {
			t.Fatalf("picture %q: id %d, shown %v", im.info.Alt, im.id, im.shown)
		}
		head := fmt.Sprintf("\x1b_Ga=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,", im.id, im.box.cols, im.box.rows)
		if strings.Count(sent, head) != 1 {
			t.Errorf("picture %q was sent %d times (%q)", im.info.Alt, strings.Count(sent, head), head)
		}
	}
	if ready != 5 {
		t.Fatalf("%d pictures ready, want 5 (logo, data, one, two, attachment)", ready)
	}
	logo := v.imgs.imgs[0]
	row := firstPicture(t, v, "[Shop logo]")
	if got := pictureRows(t, v, "[Shop logo]"); got != logo.box.rows {
		t.Errorf("the logo has %d lines, its box has %d rows", got, logo.box.rows)
	}
	want := term.KittyRows(logo.id, logo.box.cols, logo.box.rows)
	for r := 0; r < logo.box.rows; r++ {
		if got := v.lines[row+r].text; got != "  "+want[r] {
			t.Errorf("logo line %d: %q, want %q", r, got, want[r])
		}
	}
	// One pixel of the picture is one pixel of the screen: the logo of
	// 80x40 pixels has 8x2 cells of 10x20 pixels.
	if want := (picBox{cols: 8, rows: 2, pw: 80, ph: 40, cw: 10, ch: 20}); logo.box != want {
		t.Errorf("logo box %+v, want %+v", logo.box, want)
	}
	// The picture of 64x32 pixels does not fill its 7x2 cells (70x40
	// pixels): the PNG has the size of the cells, with the picture as it
	// is at the top left and nothing around it. Else the terminal makes
	// the picture larger to fill the box.
	data := v.imgs.imgs[1]
	got := decodePNG(t, sentPNG(t, sent, data.id))
	if b := got.Bounds(); b.Dx() != 70 || b.Dy() != 40 || data.box.cols != 7 || data.box.rows != 2 {
		t.Fatalf("the data picture: PNG %dx%d for a box of %dx%d cells", b.Dx(), b.Dy(), data.box.cols, data.box.rows)
	}
	for _, pt := range [][2]int{{0, 0}, {63, 31}, {30, 15}} {
		if c := color.NRGBAModel.Convert(got.At(pt[0], pt[1])); c != (color.NRGBA{0, 160, 0, 255}) {
			t.Errorf("pixel %v of the picture is %v", pt, c)
		}
	}
	for _, pt := range [][2]int{{64, 0}, {69, 39}, {0, 32}} {
		if _, _, _, a := got.At(pt[0], pt[1]).RGBA(); a != 0 {
			t.Errorf("pixel %v next to the picture is not empty", pt)
		}
	}
	// A smaller window: no picture is wider than the screen; a picture
	// whose box changed is sent again with a new ID.
	old := logo.id
	ta.msg(tea.WindowSizeMsg{Width: 30, Height: 20})
	ta.a.View()
	for _, im := range v.imgs.imgs {
		if im.state == imgReady && (im.box.cols > 26 || !im.shown) {
			t.Errorf("picture %q after the resize: box %v, shown %v", im.info.Alt, im.box, im.shown)
		}
	}
	if logo.id != old {
		t.Errorf("the logo fits both sizes, but it was sent again")
	}
	photo := v.imgs.imgs[len(v.imgs.imgs)-1]
	// The photo of 300x200 pixels is made smaller for the 26 columns.
	if want := (picBox{cols: 26, rows: 9, pw: 260, ph: 173, cw: 10, ch: 20}); !photo.attach || photo.box != want ||
		!strings.Contains(strings.Join(ta.raw, ""), fmt.Sprintf("i=%d,c=26,r=9,", photo.id)) {
		t.Errorf("the attachment after the resize: box %+v, id %d", photo.box, photo.id)
	}
	if b := decodePNG(t, sentPNG(t, strings.Join(ta.raw, ""), photo.id)).Bounds(); b.Dx() != 260 || b.Dy() != 180 {
		t.Errorf("the PNG of the attachment is %dx%d, want 260x180", b.Dx(), b.Dy())
	}

	// Ctrl+L (and after another program had the terminal): every picture
	// is sent again, with a new ID, and the old ones are removed.
	oldIDs := map[int]bool{}
	for _, im := range v.imgs.imgs {
		if im.id != 0 {
			oldIDs[im.id] = true
		}
	}
	ta.raw = nil
	ta.key("ctrl+l")
	ta.a.View()
	again := strings.Join(ta.raw, "")
	for id := range oldIDs {
		if !strings.Contains(again, fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id)) {
			t.Errorf("after Ctrl+L picture %d was not removed", id)
		}
	}
	for _, im := range v.imgs.imgs {
		if im.state != imgReady {
			continue
		}
		if oldIDs[im.id] || !im.shown || !strings.Contains(again, fmt.Sprintf("a=T,U=1,f=100,q=2,i=%d,", im.id)) {
			t.Errorf("after Ctrl+L picture %q: id %d, shown %v", im.info.Alt, im.id, im.shown)
		}
	}
	if l := v.lines[firstPicture(t, v, "[Shop logo]")]; !strings.Contains(l.text, fmt.Sprintf("\x1b[38;5;%dm", logo.id)) {
		t.Errorf("after Ctrl+L the logo line does not have the new ID %d: %q", logo.id, l.text)
	}

	// Leave the message: the pictures are removed from the terminal.
	ids := []int{}
	for _, im := range v.imgs.imgs {
		if im.id != 0 {
			ids = append(ids, im.id)
		}
	}
	ta.raw = nil
	ta.key("<")
	gone := strings.Join(ta.raw, "")
	for _, id := range ids {
		if !strings.Contains(gone, fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id)) {
			t.Errorf("picture %d was not removed from the terminal: %q", id, gone)
		}
	}
	if ta.a.imgShown != nil || v.imgs.imgs[0].id != 0 {
		t.Errorf("the App still has pictures on the terminal")
	}
	if ta.a.ImageCleanup() != "" {
		t.Errorf("ImageCleanup has work after the pictures were removed")
	}
}

// Pictures that load above the text on the screen do not move that text.
func TestViewerPicturesKeepPlace(t *testing.T) {
	ta, v, _ := pictureViewer(t, "web_images = \"ask\"\n", false, "")
	at := rowOf(t, v, "Line 20 of the text.")
	v.top = at
	ta.a.View()
	ta.key("y")
	ta.a.View()
	if got := msg.StripStyle(v.lines[v.top].text); got != "Line 20 of the text." {
		t.Errorf("the top line is %q after the pictures loaded, want line 20", got)
	}
	if v.top <= at {
		t.Errorf("no picture lines were added above (top %d, before %d)", v.top, at)
	}
}

func TestPictureBox(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pw, ph, w, h int // picture pixels, the width and height the mail gives
		cols, body   int // the screen
		kitty        bool
		zoom         int
		wc, wr       int // the box in cells
		wpw, wph     int // the picture in screen pixels (kitty)
	}{
		{"thumb", 140, 140, 0, 0, 100, 25, true, 100, 14, 7, 140, 140},
		{"mail gives half the size", 234, 96, 117, 48, 100, 25, true, 100, 12, 3, 117, 48},
		{"mail gives the height only", 400, 200, 0, 50, 100, 25, true, 100, 10, 3, 100, 50},
		{"mail gives more than there is", 100, 50, 300, 150, 100, 25, true, 100, 10, 3, 100, 50},
		{"wide banner", 1200, 300, 0, 0, 100, 25, true, 100, 96, 12, 960, 240},
		{"tall photo", 600, 1600, 0, 0, 100, 25, true, 100, 18, 23, 173, 460},
		{"narrow screen", 600, 300, 0, 0, 30, 25, true, 100, 26, 7, 260, 130},
		{"one pixel wide", 8, 4000, 0, 0, 100, 25, true, 100, 1, 23, 1, 460},
		{"200 percent", 140, 140, 0, 0, 100, 25, true, 200, 28, 14, 280, 280},
		{"50 percent", 140, 140, 0, 0, 100, 25, true, 50, 7, 4, 70, 70},
		{"400 percent: the screen is the limit", 140, 140, 0, 0, 100, 25, true, 400, 46, 23, 460, 460},
		{"200 percent of what the mail gives", 234, 96, 117, 48, 100, 25, true, 200, 24, 5, 234, 96},
		{"blocks thumb", 140, 140, 0, 0, 100, 25, false, 100, 28, 14, 0, 0},
		{"blocks banner", 1200, 300, 0, 0, 100, 25, false, 100, 48, 6, 0, 0},
		{"blocks 200 percent", 140, 140, 0, 0, 100, 25, false, 200, 46, 23, 0, 0},
		{"blocks 50 percent", 140, 140, 0, 0, 100, 25, false, 50, 14, 7, 0, 0},
	} {
		im := &vimage{pw: tc.pw, ph: tc.ph, info: msg.Image{W: tc.w, H: tc.h}}
		b := pictureBox(im, tc.cols, tc.body, 10, 20, tc.kitty, tc.zoom)
		if b.cols != tc.wc || b.rows != tc.wr || b.pw != tc.wpw || b.ph != tc.wph {
			t.Errorf("%s: box %dx%d cells, picture %dx%d; want %dx%d, %dx%d", tc.name, b.cols, b.rows, b.pw, b.ph, tc.wc, tc.wr, tc.wpw, tc.wph)
		}
		if b.cols < 1 || b.rows < 1 || b.cols > tc.cols-4 || b.rows > tc.body-2 {
			t.Errorf("%s: box %dx%d does not fit the screen", tc.name, b.cols, b.rows)
		}
		if tc.kitty && (b.pw > b.cols*10 || b.ph > b.rows*20 || b.pw <= (b.cols-1)*10 || b.ph <= (b.rows-1)*20) {
			t.Errorf("%s: a picture of %dx%d pixels in %dx%d cells", tc.name, b.pw, b.ph, b.cols, b.rows)
		}
	}
	// Other cells: the same pixels, other boxes.
	im := &vimage{pw: 140, ph: 140}
	if b := pictureBox(im, 100, 25, 12, 22, true, 100); b.cols != 12 || b.rows != 7 || b.pw != 140 || b.ph != 140 {
		t.Errorf("cells of 12x22: %+v", b)
	}
	if b := pictureBox(&vimage{}, 100, 25, 10, 20, true, 100); b != (picBox{}) {
		t.Errorf("no picture: %+v", b)
	}
}

func TestZoomStep(t *testing.T) {
	for _, tc := range []struct{ z, dir, want int }{
		{100, 1, 150}, {100, -1, 75}, {400, 1, 400}, {25, -1, 25}, {120, 1, 150}, {120, -1, 100}, {30, -1, 25}, {399, 1, 400},
	} {
		if got := zoomStep(tc.z, tc.dir); got != tc.want {
			t.Errorf("zoomStep(%d, %d) = %d, want %d", tc.z, tc.dir, got, tc.want)
		}
	}
}

// The ] and [ keys make the pictures larger and smaller: each is made
// again from the picture as it came, and sent with a new ID.
func TestViewerPicturesZoom(t *testing.T) {
	ta, v, ps := pictureViewer(t, "web_images = \"always\"\n", true, "")
	logo, one := v.imgs.imgs[0], v.imgs.imgs[2]
	if one.info.Alt != "Image of One" || one.box.pw != 160 || one.box.ph != 120 {
		t.Fatalf("at 100%%: %q %+v", one.info.Alt, one.box)
	}
	before, oldID := ps.total(), one.id
	ta.raw = nil
	ta.key("]")
	ta.a.View()
	if ta.a.imgZoom != 150 || !strings.Contains(ta.a.status, "150%") {
		t.Fatalf("zoom %d, status %q", ta.a.imgZoom, ta.a.status)
	}
	sent := strings.Join(ta.raw, "")
	if want := (picBox{cols: 24, rows: 9, pw: 240, ph: 180, cw: 10, ch: 20}); one.box != want || !one.shown || one.id == oldID {
		t.Fatalf("at 150%%: box %+v, shown %v, id %d (was %d)", one.box, one.shown, one.id, oldID)
	}
	if !strings.Contains(sent, fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", oldID)) {
		t.Errorf("the picture of the old size was not removed from the terminal")
	}
	if b := decodePNG(t, sentPNG(t, sent, one.id)).Bounds(); b.Dx() != 240 || b.Dy() != 180 {
		t.Errorf("the PNG at 150%% is %dx%d, want 240x180", b.Dx(), b.Dy())
	}
	if got := pictureRows(t, v, "[Image of One]"); got != 9 {
		t.Errorf("%d picture lines at 150%%, want 9", got)
	}
	if l := v.lines[firstPicture(t, v, "[Image of One]")]; !strings.Contains(l.text, fmt.Sprintf("\x1b[38;5;%dm", one.id)) {
		t.Errorf("the line of the picture does not have its new ID")
	}
	if ps.total() != before {
		t.Errorf("the zoom asked the web again: %v", ps.hits)
	}
	// The new PNG is kept: the message opened again sends it as it is.
	if one.pngBox != one.box || len(one.png) == 0 {
		t.Errorf("the PNG for the new size was not kept: %+v", one.pngBox)
	}
	// Down to the smallest size, then the limit.
	for range 10 {
		ta.key("[")
	}
	ta.a.View()
	if ta.a.imgZoom != 25 || !strings.Contains(ta.a.status, "limit") {
		t.Errorf("zoom %d, status %q", ta.a.imgZoom, ta.a.status)
	}
	if want := (picBox{cols: 2, rows: 1, pw: 20, ph: 10, cw: 10, ch: 20}); logo.box != want || !logo.shown {
		t.Errorf("the logo at 25%%: %+v, shown %v", logo.box, logo.shown)
	}
	// Every ID on the terminal is in use by one picture.
	ids := map[int]bool{}
	for _, im := range v.imgs.imgs {
		if im.id != 0 && ids[im.id] {
			t.Errorf("two pictures have ID %d", im.id)
		}
		ids[im.id] = true
	}
}

// image_zoom gives the size at the start.
func TestViewerPicturesZoomConfig(t *testing.T) {
	ta, v, _ := pictureViewer(t, "web_images = \"always\"\nimage_zoom = 200\n", true, "")
	if logo := v.imgs.imgs[0]; ta.a.imgZoom != 200 || logo.box.pw != 160 || logo.box.cols != 16 || logo.box.rows != 4 {
		t.Errorf("zoom %d, logo %+v", ta.a.imgZoom, logo.box)
	}
	// Half blocks get larger too.
	tb, vb, _ := pictureViewer(t, "web_images = \"always\"\n", false, "")
	rows := pictureRows(t, vb, "[Image of Two]")
	tb.key("]")
	tb.a.View()
	if got := pictureRows(t, vb, "[Image of Two]"); got <= rows {
		t.Errorf("half blocks: %d lines at 150%%, %d at 100%%", got, rows)
	}
}

// sentPNG returns the PNG that was sent to the terminal with an ID.
func sentPNG(t *testing.T, raw string, id int) []byte {
	t.Helper()
	i := strings.LastIndex(raw, fmt.Sprintf("\x1b_Ga=T,U=1,f=100,q=2,i=%d,", id))
	if i < 0 {
		t.Fatalf("picture %d was not sent", id)
	}
	var b64 strings.Builder
	for _, chunk := range strings.SplitAfter(raw[i:], "\x1b\\") {
		head, body, ok := strings.Cut(strings.TrimSuffix(chunk, "\x1b\\"), ";")
		if !ok || !strings.HasPrefix(head, "\x1b_G") {
			break
		}
		b64.WriteString(body)
		if strings.HasSuffix(head, "m=0") {
			break
		}
	}
	data, err := base64.StdEncoding.DecodeString(b64.String())
	if err != nil {
		t.Fatalf("picture %d: %v", id, err)
	}
	return data
}

func decodePNG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestDataURI(t *testing.T) {
	want := testPNG(4, 4, color.Black)
	enc := base64.StdEncoding.EncodeToString(want)
	for _, s := range []string{"data:image/png;base64," + enc, "data:image/png;BASE64," + strings.TrimRight(enc, "="), "data:image/png;base64," + enc[:20] + " " + enc[20:]} {
		if got, err := dataURI(s); err != nil || !bytes.Equal(got, want) {
			t.Errorf("dataURI(%.40q): %v", s, err)
		}
	}
	for _, s := range []string{"data:image/png," + enc, "data:image/png;base64", "data:image/png;base64,***", "data:image/png;base64," + strings.Repeat("A", webimage.MaxBytes*2)} {
		if _, err := dataURI(s); err == nil {
			t.Errorf("dataURI(%.40q): no error", s)
		}
	}
}

// Pictures of one line stand side by side, with their lower edges in a
// line. When the screen is too narrow, the next one starts a new row.
func TestViewerPicturesSideBySide(t *testing.T) {
	ps0 := newPictureServer(t)
	extra := `<p>Three: <img src="` + ps0.URL + `/one.png" alt="A" width="160"> <img src="` + ps0.URL + `/two.png" alt="B" width="80"> <img src="` + ps0.URL + `/one.png" alt="C" width="160"></p>`
	ta, v, _ := pictureViewer(t, "web_images = \"always\"\n", true, extra)
	a, b, c := v.imgs.imgs[len(v.imgs.imgs)-4], v.imgs.imgs[len(v.imgs.imgs)-3], v.imgs.imgs[len(v.imgs.imgs)-2]
	// A and C: 160x120 pixels. B: 140x140, but the mail says 80 wide.
	if a.info.Alt != "A" || c.info.Alt != "C" || a.box.cols != 16 || a.box.rows != 6 || b.box.cols != 8 || b.box.rows != 4 || b.box.pw != 80 {
		t.Fatalf("boxes %+v %+v %+v", a.box, b.box, c.box)
	}
	if got := pictureRows(t, v, "Three: [A]"); got != 6 {
		t.Fatalf("%d picture lines, want 6 (one row of pictures)", got)
	}
	first := firstPicture(t, v, "Three: [A]")
	ra, rb := term.KittyRows(a.id, 16, 6), term.KittyRows(b.id, 8, 4)
	rc := term.KittyRows(c.id, 16, 6)
	if got, want := v.lines[first].text, "  "+ra[0]+"  "+strings.Repeat(" ", 8)+"  "+rc[0]; got != want {
		t.Errorf("first line %q, want %q", got, want)
	}
	if got, want := v.lines[first+5].text, "  "+ra[5]+"  "+rb[3]+"  "+rc[5]; got != want {
		t.Errorf("last line %q, want %q", got, want)
	}
	// 40 columns: A and B fit (2+16+2+8), C starts a new row.
	ta.msg(tea.WindowSizeMsg{Width: 40, Height: 30})
	ta.a.View()
	if got := pictureRows(t, v, "Three: [A]"); got != 12 {
		t.Errorf("%d picture lines at 40 columns, want 12 (two rows)", got)
	}
	for _, l := range v.lines {
		if l.kind == lkImage && lipgloss.Width(l.text) > 39 {
			t.Errorf("a picture line is %d columns wide", lipgloss.Width(l.text))
		}
	}
}

// Quit removes the pictures from the terminal before the screen goes.
func TestViewerPicturesQuit(t *testing.T) {
	ta, v, _ := pictureViewer(t, "", true, "")
	id := v.imgs.imgs[0].id
	if id == 0 {
		t.Fatal("the logo was not sent")
	}
	ta.raw = nil
	ta.key("q")
	if !ta.a.quitting {
		t.Fatal("Q did not quit")
	}
	if got := strings.Join(ta.raw, ""); !strings.Contains(got, fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id)) {
		t.Errorf("quit did not remove picture %d: %q", id, got)
	}
	if ta.a.ImageCleanup() != "" {
		t.Errorf("ImageCleanup has work after quit")
	}
}

// A mail with more image attachments than picture IDs: only the first
// ones are pictures, and no two pictures on the terminal share an ID.
func TestViewerPicturesIDs(t *testing.T) {
	a := &App{}
	set := &imageSet{}
	for range 150 {
		set.imgs = append(set.imgs, &vimage{})
	}
	seen := map[int]bool{}
	for round := range 5 {
		for i, im := range set.imgs {
			if round > 0 && i%3 == 0 {
				continue // this picture keeps its ID
			}
			delete(seen, im.id)
			im.id = a.nextImageID(set)
			if im.id < term.KittyMinID || im.id > term.KittyMaxID || seen[im.id] {
				t.Fatalf("round %d picture %d: ID %d (in use: %v)", round, i, im.id, seen[im.id])
			}
			seen[im.id] = true
		}
	}
	var parts []*msg.Part
	for range maxAttachPictures + 30 {
		parts = append(parts, &msg.Part{Type: "image/png", Filename: "x.png"})
	}
	if got := len(newImageSet(&msg.Parsed{Attachments: parts}).imgs); got != maxAttachPictures {
		t.Errorf("%d attachment pictures, want %d", got, maxAttachPictures)
	}
}

// Only the messages read last keep their picture data.
func TestPicturesKept(t *testing.T) {
	a := &App{}
	var sets []*imageSet
	for i := range maxPictureSets + 3 {
		set := &imageSet{imgs: []*vimage{{state: imgReady, png: make([]byte, 100)}, {state: imgHidden}}}
		sets = append(sets, set)
		a.keepImages(set)
		if i == 3 {
			a.keepImages(sets[0]) // the first one is used again
		}
	}
	for i, set := range sets {
		kept := set.imgs[0].state == imgReady && set.imgs[0].png != nil
		if want := i == 0 || i >= 4; kept != want {
			t.Errorf("message %d: kept %v, want %v", i, kept, want)
		}
		if set.imgs[1].state != imgHidden {
			t.Errorf("message %d: a hidden picture changed", i)
		}
	}
	big := &imageSet{imgs: []*vimage{{state: imgReady, data: make([]byte, maxPictureTotal+1)}}}
	a.keepImages(big)
	if len(a.imgSets) != 1 || a.imgSets[0] != big || big.imgs[0].state != imgReady {
		t.Errorf("a message over the limit: %d messages kept, its state %d", len(a.imgSets), big.imgs[0].state)
	}
}

// A message that is closed stops its loads: a load that still ends is
// ignored, and the picture loads again the next time.
func TestPicturesStop(t *testing.T) {
	set := &imageSet{imgs: []*vimage{{state: imgLoading}, {state: imgReady, png: []byte{1}}}}
	old := set.gen
	set.stop()
	if set.imgs[0].state != imgWait || set.imgs[1].state != imgReady {
		t.Fatalf("after stop: states %d %d", set.imgs[0].state, set.imgs[1].state)
	}
	set.imgs[0].state = imgLoading // the message is open again: a new load
	set.done(imageMsg{set: set, i: 0, gen: old, res: imageResult{err: context.Canceled}})
	if set.imgs[0].state != imgLoading {
		t.Fatalf("a load from before the stop changed the picture: state %d", set.imgs[0].state)
	}
	set.done(imageMsg{set: set, i: 0, gen: set.gen, res: imageResult{png: []byte{1, 2}, pw: 10, ph: 10}})
	if set.imgs[0].state != imgReady || set.size() != 3 {
		t.Fatalf("the new load: state %d, %d bytes kept", set.imgs[0].state, set.size())
	}
	set.done(imageMsg{set: set, i: 5, gen: set.gen}) // no such picture: ignored
}

// The default is always: the web pictures load when the message opens.
func TestViewerPicturesDefault(t *testing.T) {
	ta, v, ps := pictureViewer(t, "", false, "")
	if got := ta.a.cfg.General.WebImages; got != "always" {
		t.Fatalf("web_images is %q by default, want always", got)
	}
	if ps.count("/one.png") != 1 || ps.count("/two.png") != 1 || ps.count("/track.gif") != 0 {
		t.Errorf("requests: %v", ps.hits)
	}
	if pictureRows(t, v, "[Image of One]") == 0 || strings.Contains(viewerText(v), "web picture") {
		t.Errorf("the web pictures do not show without a key")
	}
}

// digestMail is a mail as a school sends it: a plain text part that
// names its pictures in Markdown form, and an HTML part with the same
// pictures as <img>.
func digestMail(web string) []byte {
	text := "Daily digest\r\n" + strings.Repeat("-", 40) + "\r\n\r\n1.   Bake sale on Friday\r\n\r\n" +
		" ![](" + web + "/one.png)\r\n" +
		"![](" + web + "/two.png)\r\n\r\n" +
		"To see the post, visit:\r\nhttps://example.org/feeds/1\r\n\r\n" +
		"In a line ![logo](" + web + "/one.png) with text.\r\n" +
		"![gone](" + web + "/none.png)\r\n" +
		"![a](" + web + "/one.png) ![b](" + web + "/two.png \"a title\")\r\n" +
		"> ![quoted](" + web + "/two.png)\r\n" +
		"![part](cid:x@example.org) ![file](picture.png)\r\n" +
		"The end.\r\n"
	html := `<html><body><p>Daily digest</p><p>1. Bake sale on Friday</p>
<p><img src="` + web + `/one.png" alt="Flyer"></p><p>The end of the HTML part.</p></body></html>`
	return []byte("From: School <school@example.org>\r\nTo: you@neopine.example\r\nSubject: pictures\r\n" +
		"Message-ID: <digest@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"alt\"\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + text +
		"--alt\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n--alt--\r\n")
}

// TestViewerPicturesMarkdown: a plain text part that names pictures as
// ![](https://...) shows them. A line that is only pictures gives its
// place to them; a line with other text, a picture that does not load, a
// quoted line and a picture that is not on the web keep their text.
func TestViewerPicturesMarkdown(t *testing.T) {
	ta, v, ps := mailViewer(t, "", true, digestMail)
	text := viewerText(v)
	if strings.Contains(text, "HTML part") {
		t.Fatalf("the HTML part is shown (html = prefer-text is the default):\n%s", text)
	}
	// 3 times one.png, 2 times two.png (not the quoted one), and the
	// picture that is not there.
	if ps.count("/one.png") != 3 || ps.count("/two.png") != 2 || ps.count("/none.png") != 1 {
		t.Fatalf("asked the server: one %d, two %d, none %d", ps.count("/one.png"), ps.count("/two.png"), ps.count("/none.png"))
	}
	for _, gone := range []string{" ![](" + ps.URL + "/one.png)", "\n![](" + ps.URL + "/two.png)", "![a](", "![b]("} {
		if strings.Contains(text, gone) {
			t.Errorf("the line %q is still on the screen:\n%s", gone, text)
		}
	}
	for _, stays := range []string{"In a line ![logo](" + ps.URL + "/one.png) with text.", "![gone](" + ps.URL + "/none.png)",
		"> ![quoted](" + ps.URL + "/two.png)", "![part](cid:x@example.org) ![file](picture.png)", "1.   Bake sale on Friday", "The end."} {
		if !strings.Contains(text, stays) {
			t.Errorf("the line %q is not on the screen:\n%s", stays, text)
		}
	}
	// The pictures are where their lines were: after the heading, before
	// "To see the post".
	head, post := rowOf(t, v, "Bake sale on Friday"), rowOf(t, v, "To see the post")
	pics := 0
	for _, l := range v.lines[head:post] {
		if l.kind == lkImage && strings.Contains(l.text, string(term.KittyPlaceholder)) {
			pics++
		}
	}
	// one.png is 160x120 = 6 rows of 20 pixels, two.png is 140x140 = 7.
	if pics != 13 {
		t.Errorf("%d picture rows between the heading and the next text, want 13", pics)
	}
	if n := pictureRows(t, v, "In a line"); n != 6 {
		t.Errorf("%d picture rows at the line with text, want 6", n)
	}
	if !strings.Contains(v.imageNote(ta.a), "1 picture did not load") {
		t.Errorf("note: %q", v.imageNote(ta.a))
	}
	// A reply quotes the text as the mail has it.
	if !strings.Contains(v.c.parsed.Text, "![]("+ps.URL+"/two.png)") {
		t.Error("the text of the message lost its Markdown line")
	}
}

// TestViewerPicturesMarkdownAsk: with web_images = ask the lines stay as
// text until Y; with never they stay for good.
func TestViewerPicturesMarkdownAsk(t *testing.T) {
	ta, v, ps := mailViewer(t, "web_images = \"ask\"", true, digestMail)
	if ps.total() != 0 {
		t.Fatalf("the web was asked before Y: %d", ps.total())
	}
	if text := viewerText(v); !strings.Contains(text, " ![]("+ps.URL+"/one.png)") || !strings.Contains(text, "6 web pictures are not shown. Y loads them") {
		t.Fatalf("before Y:\n%s", text)
	}
	ta.key("y")
	ta.a.View()
	if text := viewerText(v); strings.Contains(text, " ![]("+ps.URL+"/one.png)") || ps.count("/one.png") != 3 {
		t.Fatalf("after Y (%d loads):\n%s", ps.count("/one.png"), text)
	}

	_, v, ps = mailViewer(t, "web_images = \"never\"", true, digestMail)
	if text := viewerText(v); ps.total() != 0 || !strings.Contains(text, " ![]("+ps.URL+"/one.png)") {
		t.Fatalf("never: %d loads\n%s", ps.total(), text)
	}
}

// TestViewerPicturesMarkdownHTML: with html = prefer-html the HTML part
// is shown, with its own pictures.
func TestViewerPicturesMarkdownHTML(t *testing.T) {
	_, v, ps := mailViewer(t, "html = \"prefer-html\"", true, digestMail)
	text := viewerText(v)
	if !strings.Contains(text, "The end of the HTML part.") || strings.Contains(text, "![") {
		t.Fatalf("text:\n%s", text)
	}
	if ps.count("/one.png") != 1 || ps.total() != 1 {
		t.Fatalf("loads: %d of one.png, %d in all", ps.count("/one.png"), ps.total())
	}
}

// images = off: no picture in the text, nothing asked from the web, and
// the keys for pictures say why.
func TestViewerPicturesOff(t *testing.T) {
	for _, kitty := range []bool{false, true} {
		ta, v, ps := pictureViewer(t, "images = \"off\"\nweb_images = \"always\"\n", kitty, "")
		ta.a.inlineKitty = false // as App does with images = off
		v.rebuild()
		ta.a.View()
		for _, l := range v.lines {
			if l.kind == lkImage {
				t.Fatalf("kitty %v: a picture line with images = off: %q", kitty, l.text)
			}
		}
		if ps.total() != 0 {
			t.Errorf("kitty %v: requests with images = off: %v", kitty, ps.hits)
		}
		if strings.Contains(strings.Join(ta.raw, ""), "\x1b_G") {
			t.Errorf("kitty %v: a picture went to the terminal with images = off", kitty)
		}
		if !strings.Contains(viewerText(v), "[Shop logo]") {
			t.Errorf("kitty %v: the text of the picture (alt) is not there:\n%s", kitty, viewerText(v))
		}
		for _, k := range []string{"y", "]"} {
			ta.a.status = ""
			ta.key(k)
			if !strings.Contains(ta.a.status, "Pictures are off") {
				t.Errorf("kitty %v: key %q: status %q", kitty, k, ta.a.status)
			}
		}
		if ps.total() != 0 {
			t.Errorf("kitty %v: Y asked the web with images = off: %v", kitty, ps.hits)
		}
	}
}

// Setup, images: every value is in the list, off too, and the list goes
// round. A message below Setup gets its pictures back when off ends.
func TestSetupImagesCycle(t *testing.T) {
	ta, v, _ := pictureViewer(t, "images = \"off\"\nweb_images = \"never\"\n", false, "")
	a := ta.a
	var opt *option
	for i := range options {
		if options[i].name == "images" {
			opt = &options[i]
		}
	}
	if opt == nil {
		t.Fatal("Setup has no images option")
	}
	if got := opt.get(a.cfg); got != "off" || !slices.Contains(opt.choices, got) {
		t.Fatalf("images = %q, in the list: %v (%v)", got, slices.Contains(opt.choices, got), opt.choices)
	}
	cs := &ConfigScreen{}
	seen := map[string]bool{}
	for range opt.choices {
		ta.run(cs.change(a, opt))
		seen[opt.get(a.cfg)] = true
	}
	if len(seen) != len(opt.choices) || !seen["off"] || !seen["auto"] || opt.get(a.cfg) != "off" {
		t.Fatalf("the list does not go round through all values: %v, now %q", seen, opt.get(a.cfg))
	}
	// One step from off: the message shows the picture of the mail again.
	if pictureRows(t, v, "[Shop logo]") != 0 {
		t.Fatal("a picture with images = off")
	}
	ta.run(cs.change(a, opt))
	ta.msg(nil)
	a.View()
	if got := opt.get(a.cfg); got != "auto" {
		t.Fatalf("after off comes %q, want auto", got)
	}
	if pictureRows(t, v, "[Shop logo]") == 0 {
		t.Errorf("no picture after images = auto:\n%s", viewerText(v))
	}
}
