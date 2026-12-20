package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/term"
	"github.com/tenox7/neopine/internal/webimage"
)

// Pictures in the message text.
//
// A message can show three kinds of pictures:
//   - parts of the mail that its HTML names with a cid: link, and
//     pictures inside the HTML (data: links): shown at once;
//   - pictures on the web (http, https): loading one tells its server
//     that the mail was read, so the web_images setting decides: ask
//     (the Y key loads those of the open message), always or never;
//   - image attachments: shown after the text, with a caption.
//
// A picture is drawn in a box of text cells. On kitty and Ghostty the
// cells are Unicode placeholders and the terminal draws the real picture
// in them (term.KittyRows). On other terminals the cells are colored
// half blocks, which is coarse but needs no graphics protocol.
//
// Every picture is decoded with term.DecodeImage, which checks the size
// in the header first. Web pictures come only through internal/webimage.

const (
	imgWait    = iota // not loaded
	imgLoading        // a command loads it
	imgReady
	imgFailed
	imgHidden // too small to be a picture (a spacer), or not an image
)

// The smallest picture shown, in pixels: smaller ones are spacers.
const minPicture = 8

// maxPictureBytes is the most picture data kept for one message.
const maxPictureBytes = 48 << 20

// NeoPine keeps the pictures of the messages read last: at most
// maxPictureSets messages and maxPictureTotal bytes. An older message
// loads its pictures again when it is opened again.
const (
	maxPictureSets  = 6
	maxPictureTotal = 96 << 20
)

// maxAttachPictures is the most image attachments shown as pictures
// after the text. The others are in the list of parts only.
const maxAttachPictures = 20

// vimage is one picture of a message.
type vimage struct {
	info   msg.Image
	part   *msg.Part // the part that holds it; nil = a data: link or the web
	attach bool      // an attachment: after the text, with a caption
	state  int
	err    error
	pw, ph int // the size of the original in pixels
	// data is the picture as it came, for a picture from the web or a
	// data: link on a terminal with placeholders (a part has its own:
	// source). The picture is made again from it for each size.
	data []byte
	// png: with placeholders, the PNG the terminal gets for pngBox; on
	// other terminals a small copy of the picture, for the blocks.
	png    []byte
	pngBox picBox

	// On a terminal with placeholders:
	id    int    // picture ID there, 0 = not sent
	box   picBox // the box it was sent for
	shown bool   // the terminal has it: its cells can be drawn

	// On other terminals:
	blocks    []string // half-block lines for blocksBox
	blocksBox picBox
}

// source is the picture as it came.
func (im *vimage) source() []byte {
	if im.part != nil {
		return im.part.Body
	}
	return im.data
}

// picBox is the place of a picture on the screen: a box of cells. With
// placeholders it has the size of the picture in screen pixels too: the
// picture is at the top left of the box, one of its pixels on one pixel
// of the screen.
type picBox struct {
	cols, rows int // cells
	pw, ph     int // the picture in pixels (0 with half blocks)
	cw, ch     int // the cell size the box is for (0 with half blocks)
}

// zoomSteps are the picture sizes the [ and ] keys go through, in
// percent. image_zoom takes every value between the first and the last.
var zoomSteps = []int{25, 50, 75, 100, 150, 200, 300, 400}

// zoomStep returns the next size after z: dir 1 = larger, -1 = smaller.
func zoomStep(z, dir int) int {
	if dir > 0 {
		for _, v := range zoomSteps {
			if v > z {
				return v
			}
		}
		return zoomSteps[len(zoomSteps)-1]
	}
	for _, v := range slices.Backward(zoomSteps) {
		if v < z {
			return v
		}
	}
	return zoomSteps[0]
}

// blockPreview is the most pixels a side of the small copy has that the
// half blocks are made from (the largest box at the largest size).
const blockPreview = 400

// imageSet is the pictures of one message. The message cache keeps it,
// so a message that is opened again does not load its pictures again.
type imageSet struct {
	imgs   []*vimage
	asked  bool // the user asked for the web pictures (Y)
	cancel context.CancelFunc
	ctx    context.Context
	gen    int // counts the stops: a load from before a stop is ignored
}

func newImageSet(p *msg.Parsed) *imageSet {
	set := &imageSet{}
	if p == nil {
		return set
	}
	inline := map[*msg.Part]bool{}
	for _, im := range p.Images {
		v := &vimage{info: im}
		if cid := im.CID(); cid != "" {
			v.part = p.PartByCID(cid)
			if v.part == nil {
				v.state = imgHidden // the mail does not have the part
			}
			inline[v.part] = true
		}
		set.imgs = append(set.imgs, v)
	}
	shown := 0
	for _, at := range p.Attachments {
		if at.IsImage() && !inline[at] {
			if shown++; shown > maxAttachPictures {
				break
			}
			set.imgs = append(set.imgs, &vimage{part: at, attach: true,
				info: msg.Image{Alt: at.Name(), Line: math.MaxInt, TextLine: math.MaxInt}})
		}
	}
	return set
}

// size is the picture data the set keeps, in bytes.
func (set *imageSet) size() int {
	n := 0
	for _, im := range set.imgs {
		n += len(im.data) + len(im.png)
	}
	return n
}

// count returns how many pictures are in a state; web = only those on
// the web.
func (set *imageSet) count(state int, web bool) int {
	n := 0
	for _, im := range set.imgs {
		if im.state == state && (!web || im.info.Web()) {
			n++
		}
	}
	return n
}

// stop ends the loads that run: the message is not shown any more. A
// picture whose load was stopped is loaded again the next time.
func (set *imageSet) stop() {
	if set.cancel != nil {
		set.cancel()
		set.cancel, set.ctx = nil, nil
	}
	set.gen++
	for _, im := range set.imgs {
		if im.state == imgLoading {
			im.state = imgWait
		}
	}
}

// release frees the picture data. The pictures load again the next time
// the message is shown.
func (set *imageSet) release() {
	set.stop()
	for _, im := range set.imgs {
		if im.state == imgReady || im.state == imgFailed {
			im.state, im.err = imgWait, nil
		}
		im.png, im.data, im.blocks, im.pngBox = nil, nil, nil, picBox{}
	}
}

// keepImages notes that the pictures of a message are in use now, and
// frees those of the messages used longest ago (trimImages).
func (a *App) keepImages(set *imageSet) {
	if i := slices.Index(a.imgSets, set); i >= 0 {
		a.imgSets = slices.Delete(a.imgSets, i, i+1)
	}
	a.imgSets = append(a.imgSets, set)
	a.trimImages()
}

// trimImages keeps the picture data in its limits. The message used
// last always keeps its pictures.
func (a *App) trimImages() {
	total := 0
	for _, set := range a.imgSets {
		total += set.size()
	}
	for len(a.imgSets) > 1 && (len(a.imgSets) > maxPictureSets || total > maxPictureTotal) {
		total -= a.imgSets[0].size()
		a.imgSets[0].release()
		a.imgSets = a.imgSets[1:]
	}
}

type imageResult struct {
	data   []byte // see vimage
	png    []byte
	pngBox picBox
	pw, ph int
	hidden bool
	err    error
}

// imageMsg is a picture that was loaded (or not).
type imageMsg struct {
	set *imageSet
	i   int
	gen int // set.gen when the load began
	res imageResult
}

// imagesSentMsg: the terminal has these pictures now.
type imagesSentMsg struct {
	set  *imageSet
	ids  []int
	made []madePicture // pictures made again for a new size
}

// madePicture is the PNG of a picture for a box.
type madePicture struct {
	im  *vimage
	png []byte
	box picBox
}

// done keeps the result of a load.
func (set *imageSet) done(m imageMsg) {
	if m.i < 0 || m.i >= len(set.imgs) || m.gen != set.gen {
		return // from before a stop: the picture waits, or loads again
	}
	im := set.imgs[m.i]
	if im.state != imgLoading {
		return
	}
	switch {
	case m.res.err != nil:
		im.state, im.err = imgFailed, m.res.err
	case m.res.hidden:
		im.state = imgHidden
	case set.size()+len(m.res.data)+len(m.res.png) > maxPictureBytes:
		im.state, im.err = imgFailed, errors.New("too much picture data in one message")
	default:
		im.state, im.pw, im.ph = imgReady, m.res.pw, m.res.ph
		im.data, im.png, im.pngBox = m.res.data, m.res.png, m.res.pngBox
	}
}

// picturesOn reports whether pictures show in the text: the terminal can
// show them (as cells with colors), and the user did not turn them off
// (images = off). When it is false, no picture is loaded either.
func (a *App) picturesOn() bool {
	return !a.th.VT && a.th.Color && a.cfg.General.Images != "off"
}

// noPictures is the status line of a picture key when picturesOn is false.
func (a *App) noPictures() {
	if a.cfg.General.Images == "off" {
		a.Status("Pictures are off: images in Setup > Config")
		return
	}
	a.Status("This terminal cannot show pictures in the text")
}

// cellSize is the size of a character cell in pixels.
func (a *App) cellSize() (w, h int) {
	if a.cellW > 0 && a.cellH > 0 {
		return a.cellW, a.cellH
	}
	if w, h = term.CellSize(); w <= 0 || h <= 0 {
		return 10, 20
	}
	return w, h
}

// zoom is the size of the pictures in percent.
func (a *App) zoom() int {
	return max(zoomSteps[0], min(a.imgZoom, zoomSteps[len(zoomSteps)-1]))
}

// picSpace is the room the pictures of this viewer have: columns and
// text lines. The preview pane has less than the screen.
func (s *ViewerScreen) picSpace(a *App) (w, bodyH int) {
	if s.picW > 0 && s.picH > 0 {
		return s.picW, s.picH
	}
	return a.w, a.bodyHeight()
}

// setPicSpace gives the viewer the room of its pane. A new size lays
// the pictures out again.
func (s *ViewerScreen) setPicSpace(w, bodyH int) {
	if s.picW == w && s.picH == bodyH {
		return
	}
	s.picW, s.picH = w, bodyH
	if s.imgs != nil {
		s.rebuild()
	}
}

// boxOf is the box of a picture in this viewer, now.
func (s *ViewerScreen) boxOf(a *App, im *vimage) picBox {
	cw, ch := a.cellSize()
	w, bodyH := s.picSpace(a)
	return pictureBox(im, w, bodyH, cw, ch, a.inlineKitty, a.zoom())
}

// bodyHeight is the number of lines a screen has for its text.
func (a *App) bodyHeight() int { return max(3, a.h-5) }

// pictureBox returns the box of a picture for a screen of w columns
// with bodyH text lines, cells of cw x ch pixels, and a size of zoom
// percent.
//
// With placeholders (kitty) at 100 percent, one pixel of the picture is
// one pixel of the screen: nothing is made larger, so nothing is coarse
// or soft. A picture for which the mail gives a smaller size is made
// that small, as in a web page. The screen is the limit.
//
// Half blocks show 2 pixels in a cell. There a picture gets one column
// for 4 pixels of its width, and at 100 percent 48 x 14 cells at most.
func pictureBox(im *vimage, w, bodyH, cw, ch int, kitty bool, zoom int) picBox {
	if im.pw <= 0 || im.ph <= 0 || cw <= 0 || ch <= 0 {
		return picBox{}
	}
	z := float64(zoom) / 100
	pw, ph := float64(im.pw), float64(im.ph)
	// The size the mail gives, as a part of the size of the picture.
	given := 1.0
	switch {
	case im.info.W > 0:
		given = float64(im.info.W) / pw
	case im.info.H > 0:
		given = float64(im.info.H) / ph
	}
	if kitty {
		maxCols := max(1, min(w-4, term.KittyMaxCells))
		maxRows := max(1, min(bodyH-2, term.KittyMaxCells))
		scale := min(given, 1) * z
		scale = min(scale, float64(maxCols*cw)/pw, float64(maxRows*ch)/ph)
		b := picBox{cw: cw, ch: ch}
		b.pw = max(1, min(maxCols*cw, int(math.Round(pw*scale))))
		b.ph = max(1, min(maxRows*ch, int(math.Round(ph*scale))))
		b.cols, b.rows = (b.pw+cw-1)/cw, (b.ph+ch-1)/ch
		return b
	}
	maxCols := max(1, min(w-4, int(48*z)))
	maxRows := max(1, min(int(14*z), max(14, bodyH-2)))
	aspect := ph / pw / 2 // rows for one column
	cols := max(1, min(maxCols, int(math.Ceil(pw*given/4*z))))
	rows := int(math.Ceil(float64(cols) * aspect))
	if rows > maxRows {
		rows = maxRows
		cols = max(1, min(maxCols, int(float64(rows)/aspect)))
	}
	return picBox{cols: cols, rows: max(1, rows)}
}

// renderPicture makes the PNG the terminal gets for a picture in a box:
// the picture in its size there, and around it nothing, up to the edges
// of the box. The terminal fits a picture to its box, so only a PNG
// with the size of the box in pixels keeps every pixel as it is.
func renderPicture(img image.Image, b picBox) ([]byte, error) {
	pic := term.Scale(img, b.pw, b.ph)
	if pic == nil {
		return nil, errors.New("no picture of that size")
	}
	if w, h := b.cols*b.cw, b.rows*b.ch; w != b.pw || h != b.ph {
		canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(canvas, image.Rect(0, 0, b.pw, b.ph), pic, pic.Bounds().Min, draw.Src)
		pic = canvas
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, pic); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// loadImage returns the command that loads picture i of a set, for a
// place of w columns and bodyH text lines.
func (a *App) loadImage(set *imageSet, i, w, bodyH int) tea.Cmd {
	im := set.imgs[i]
	im.state, im.err = imgLoading, nil
	if set.ctx == nil {
		set.ctx, set.cancel = context.WithCancel(context.Background())
	}
	if a.imgSem == nil {
		a.imgSem = make(chan struct{}, 4)
	}
	a.imgLoads = set
	ctx, sem, client, gen := set.ctx, a.imgSem, a.webimg, set.gen
	info, part, attach := im.info, im.part, im.attach
	kitty, zoom := a.inlineKitty, a.zoom()
	cw, ch := a.cellSize()
	return func() tea.Msg {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return nil // stopped: set.stop made the picture wait again
		}
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		res := loadPicture(ctx, client, info, part, attach, w, bodyH, cw, ch, kitty, zoom)
		return imageMsg{set: set, i: i, gen: gen, res: res}
	}
}

// loadPicture gets the bytes of a picture, decodes it and makes it ready
// for the screen. It runs in a command, not in the UI.
func loadPicture(ctx context.Context, client *webimage.Client, info msg.Image, part *msg.Part, attach bool, w, bodyH, cw, ch int, kitty bool, zoom int) imageResult {
	var data []byte
	switch {
	case part != nil:
		data = part.Body
	case strings.HasPrefix(info.Src, "data:"):
		var err error
		if data, err = dataURI(info.Src); err != nil {
			return imageResult{err: err}
		}
	case info.Web():
		if client == nil {
			return imageResult{err: errors.New("no web access")}
		}
		var err error
		if data, err = client.Get(ctx, info.Src); err != nil {
			return imageResult{err: err}
		}
	default:
		return imageResult{hidden: true}
	}
	img, _, err := term.DecodeImage(data) // refuses a picture bomb by its header
	if err != nil {
		if attach || part != nil {
			return imageResult{hidden: true} // not a format NeoPine shows: no picture, no error
		}
		return imageResult{err: fmt.Errorf("not a PNG, JPEG or GIF picture")}
	}
	b := img.Bounds()
	v := &vimage{info: info, attach: attach, pw: b.Dx(), ph: b.Dy()}
	if v.pw < minPicture || v.ph < minPicture {
		return imageResult{hidden: true}
	}
	res := imageResult{pw: v.pw, ph: v.ph}
	if kitty {
		// The PNG for the box the picture has now. For another size
		// (the [ and ] keys, a new window size) it is made again from
		// the picture as it came.
		res.pngBox = pictureBox(v, w, bodyH, cw, ch, true, zoom)
		if part == nil {
			res.data = data
		}
		res.png, err = renderPicture(img, res.pngBox)
	} else {
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		err = enc.Encode(&buf, term.Fit(img, blockPreview, blockPreview))
		res.png = buf.Bytes()
	}
	if err != nil {
		return imageResult{err: err}
	}
	return res
}

// dataURI decodes a "data:image/...;base64,..." link.
func dataURI(s string) ([]byte, error) {
	head, body, ok := strings.Cut(s, ",")
	if !ok || !strings.HasSuffix(strings.ToLower(head), ";base64") {
		return nil, errors.New("a data: picture that is not base64")
	}
	if len(body) > webimage.MaxBytes*4/3+4 {
		return nil, webimage.ErrTooLarge
	}
	body = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, body)
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(body, "=")); err != nil {
			return nil, errors.New("a data: picture with broken base64")
		}
	}
	return data, nil
}

// startImages starts the loads of the pictures that may be loaded now.
func (s *ViewerScreen) startImages(a *App) tea.Cmd {
	set := s.imgs
	if set == nil || !a.picturesOn() {
		return nil
	}
	mode := a.cfg.General.WebImages
	w, bodyH := s.picSpace(a)
	var cmds []tea.Cmd
	web := 0
	for i, im := range set.imgs {
		if im.state != imgWait || (s.preview && im.attach) {
			continue // the preview does not show the attachments
		}
		if im.info.Web() && !im.attach {
			if mode == "never" || (mode != "always" && !set.asked) {
				continue
			}
			web++
		}
		cmds = append(cmds, a.loadImage(set, i, w, bodyH))
	}
	if web > 0 {
		a.Status("Loading %s from the web...", plural2(web, "1 picture", "%d pictures"))
		a.imgStatus = a.statusSeq
	}
	return tea.Batch(cmds...)
}

// askImages is the Y key: load the web pictures of this message.
func (s *ViewerScreen) askImages(a *App) tea.Cmd {
	set := s.imgs
	switch {
	case set == nil || s.c == nil:
		return nil
	case !a.picturesOn():
		a.noPictures()
		return nil
	case set.count(imgWait, true)+set.count(imgFailed, true) == 0:
		a.Status("No web pictures to load in this message")
		return nil
	case a.cfg.General.WebImages == "never":
		a.Status("Web pictures are off: web-images in Setup > Config")
		return nil
	}
	set.asked = true
	for _, im := range set.imgs {
		if im.state == imgFailed && im.info.Web() {
			im.state = imgWait // Y again: try the ones that failed once more
		}
	}
	s.rebuild()
	return s.startImages(a)
}

// hintBlocks says once why the pictures are coarse: the terminal can
// show real pictures, but the images setting does not let it.
func (a *App) hintBlocks(set *imageSet) {
	if a.blockHint || a.inlineKitty || !a.caps.Placeholders || !a.picturesOn() || set.count(imgReady, false) == 0 {
		return
	}
	a.blockHint = true
	a.Status("Pictures are coarse: images = %q. Setup > Config: images = auto shows the real pictures", a.cfg.General.Images)
}

// zoomImages is the [ and ] keys: smaller and larger pictures.
func (s *ViewerScreen) zoomImages(a *App, dir int) tea.Cmd {
	if !a.picturesOn() {
		a.noPictures()
		return nil
	}
	next := zoomStep(a.zoom(), dir)
	if next == a.zoom() {
		a.Status("Pictures: %d%% is the limit", next)
		return nil
	}
	a.imgZoom = next
	a.Status("Pictures: %d%%", next)
	s.rebuild()
	return nil // Fetch sends the pictures in their new size
}

// syncImages sends the pictures that are ready to the terminal, for the
// boxes they have on this screen. Only with placeholders.
func (s *ViewerScreen) syncImages(a *App) tea.Cmd {
	set := s.imgs
	if set == nil || !a.inlineKitty || !a.picturesOn() {
		return nil
	}
	type job struct {
		im  *vimage
		id  int
		box picBox
		png []byte // nil: made from src
		src []byte
	}
	var jobs []job
	var gone []int
	for _, im := range set.imgs {
		if im.state != imgReady {
			continue
		}
		if s.preview && im.attach {
			continue
		}
		box := s.boxOf(a, im)
		if box.cols == 0 || (im.id != 0 && im.box == box) {
			continue
		}
		if im.id != 0 {
			// The terminal has it for another place (the same message in
			// the preview pane and on the whole screen): the lines drawn
			// for that place are old.
			gone = append(gone, im.id)
			s.rebuild()
		}
		im.id, im.box, im.shown = a.nextImageID(set), box, false
		j := job{im: im, id: im.id, box: box}
		if im.png != nil && im.pngBox == box {
			j.png = im.png
		} else {
			j.src = im.source()
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return nil
	}
	a.imgShown = set
	tmux := a.caps.Tmux
	var ids []int
	var made []madePicture
	send := func() tea.Msg {
		// Pictures for a new size are made here, not in the UI: a big
		// photo takes a moment.
		var wg sync.WaitGroup
		limit := make(chan struct{}, max(1, runtime.NumCPU()))
		for i := range jobs {
			if jobs[i].png != nil {
				continue
			}
			wg.Add(1)
			go func(j *job) {
				defer wg.Done()
				limit <- struct{}{}
				defer func() { <-limit }()
				if img, _, err := term.DecodeImage(j.src); err == nil {
					j.png, _ = renderPicture(img, j.box)
				}
			}(&jobs[i])
		}
		wg.Wait()
		var seq strings.Builder
		seq.WriteString(term.KittyDelete(gone...))
		for _, j := range jobs {
			if j.png == nil {
				continue // it does not decode any more: its place stays empty
			}
			seq.WriteString(term.KittySend(j.png, j.id, j.box.cols, j.box.rows))
			ids = append(ids, j.id)
			if j.src != nil {
				made = append(made, madePicture{im: j.im, png: j.png, box: j.box})
			}
		}
		out := seq.String()
		if tmux {
			out = term.TmuxPass(out)
		}
		return tea.RawMsg{Msg: out}
	}
	// The cells of a picture are drawn only after the terminal has it.
	return tea.Sequence(send, func() tea.Msg { return imagesSentMsg{set: set, ids: ids, made: made} })
}

// imagesSent runs when pictures went to the terminal: their cells can
// be drawn now.
func (a *App) imagesSent(m imagesSentMsg) tea.Cmd {
	for _, p := range m.made {
		if p.im.state == imgReady && p.im.box == p.box {
			p.im.png, p.im.pngBox = p.png, p.box // the next time it is ready
		}
	}
	var stale []int
	for _, id := range m.ids {
		i := slices.IndexFunc(m.set.imgs, func(im *vimage) bool { return im.id == id })
		if i < 0 {
			// The picture has another size or left the screen while this
			// one was made: the terminal does not keep it.
			stale = append(stale, id)
			continue
		}
		m.set.imgs[i].shown = true
	}
	a.trimImages()
	if seq := term.KittyDelete(stale...); seq != "" {
		if a.caps.Tmux {
			seq = term.TmuxPass(seq)
		}
		return tea.Raw(seq)
	}
	return nil
}

// nextImageID gives picture IDs in a circle, without those the message
// uses now. A message has fewer pictures than there are IDs (maxImages
// in msg, maxAttachPictures here).
func (a *App) nextImageID(set *imageSet) int {
	for range term.KittyMaxID {
		if a.imgID < term.KittyMinID || a.imgID >= term.KittyMaxID {
			a.imgID = term.KittyMinID - 1
		}
		a.imgID++
		if !slices.ContainsFunc(set.imgs, func(im *vimage) bool { return im.id == a.imgID }) {
			break
		}
	}
	return a.imgID
}

// dropImages runs after each update. When no viewer shows the pictures
// that are on the terminal any more, it removes them there and stops
// the loads of that message.
func (a *App) dropImages() tea.Cmd {
	set := a.imgShown
	if n := a.execs.Load(); n != a.execsSeen {
		// The terminal can have lost the pictures: the viewer sends them
		// again (Fetch, right after this), with new IDs.
		a.execsSeen = n
		if set != nil {
			a.imgShown = nil
			seq := a.forgetImages(set)
			a.rebuildViewers(set) // their lines have the old IDs
			if seq != "" {
				return tea.Raw(seq)
			}
		}
		return nil
	}
	// A viewer in the stack shows its pictures. The preview pane shows
	// them only while the index is the screen the user sees: the
	// terminal holds the pictures of one message.
	shown := func(set *imageSet) bool {
		return slices.ContainsFunc(a.stack, func(sc Screen) bool {
			switch sc := sc.(type) {
			case *ViewerScreen:
				return sc.imgs == set
			case *IndexScreen:
				return sc.pv != nil && sc.pv.imgs == set && a.top() == Screen(sc)
			}
			return false
		})
	}
	if a.imgLoads != nil && !shown(a.imgLoads) {
		a.imgLoads.stop()
		a.imgLoads = nil
	}
	if set == nil || shown(set) {
		return nil
	}
	a.imgShown = nil
	seq := a.forgetImages(set)
	a.rebuildViewers(set) // a preview under another screen: its lines have the old IDs
	if seq != "" {
		return tea.Raw(seq)
	}
	return nil
}

// rebuildViewers lays out again every viewer that has the pictures of a
// set: the viewers in the stack, and the preview panes.
func (a *App) rebuildViewers(set *imageSet) {
	for _, sc := range a.stack {
		switch sc := sc.(type) {
		case *ViewerScreen:
			if sc.imgs == set {
				sc.rebuild()
			}
		case *IndexScreen:
			if sc.pv != nil && sc.pv.imgs == set {
				sc.pv.rebuild()
			}
		}
	}
}

// forgetImages returns the escape codes that remove the pictures of a
// set from the terminal.
func (a *App) forgetImages(set *imageSet) string {
	var ids []int
	for _, im := range set.imgs {
		if im.id != 0 {
			ids = append(ids, im.id)
		}
		im.id, im.box, im.shown = 0, picBox{}, false
	}
	seq := term.KittyDelete(ids...)
	if seq != "" && a.caps.Tmux {
		seq = term.TmuxPass(seq)
	}
	return seq
}

// ImageCleanup returns the escape codes that remove NeoPine's pictures
// from the terminal. main writes them after the UI ends.
func (a *App) ImageCleanup() string {
	if a.imgShown == nil {
		return ""
	}
	set := a.imgShown
	a.imgShown = nil
	return a.forgetImages(set)
}

// pictureBlock returns the cells of one picture: its width in columns
// and its lines. A picture that the terminal does not have yet gives
// empty lines, which keep its place.
func (s *ViewerScreen) pictureBlock(a *App, im *vimage, w int) (int, []string) {
	b := s.boxOf(a, im)
	if a.inlineKitty {
		if im.shown && im.id != 0 && im.box == b {
			return b.cols, term.KittyRows(im.id, b.cols, b.rows)
		}
		return b.cols, make([]string, b.rows)
	}
	if im.blocks == nil || im.blocksBox != b {
		im.blocks, im.blocksBox = nil, b
		if img, _, err := term.DecodeImage(im.png); err == nil {
			im.blocks = term.HalfBlocks(img, b.cols, b.rows)
		}
	}
	cols := 0
	for _, l := range im.blocks {
		cols = max(cols, lipgloss.Width(l))
	}
	return cols, im.blocks
}

// pictureLines returns the lines of the pictures that belong to one
// line of the mail. They stand side by side while they fit, with their
// lower edges in a line, as in a web page. An attachment stands alone
// under a caption. A picture that is not loaded gives nothing.
func (s *ViewerScreen) pictureLines(a *App, group []*vimage, w int) []vline {
	type block struct {
		cols  int
		lines []string
	}
	var out []vline
	var row []block
	width := 0
	flush := func() {
		h := 0
		for _, b := range row {
			h = max(h, len(b.lines))
		}
		for r := range h {
			var sb strings.Builder
			for i, b := range row {
				sb.WriteString("  ")
				text := ""
				if k := r - (h - len(b.lines)); k >= 0 {
					text = b.lines[k]
				}
				sb.WriteString(text)
				if i < len(row)-1 {
					sb.WriteString(strings.Repeat(" ", max(0, b.cols-lipgloss.Width(text))))
				}
			}
			out = append(out, vline{kind: lkImage, text: sb.String()})
		}
		row, width = nil, 0
	}
	for _, im := range group {
		if im.state != imgReady {
			continue
		}
		cols, lines := s.pictureBlock(a, im, w)
		if cols == 0 || len(lines) == 0 {
			continue
		}
		if im.attach {
			flush()
			how := "shows it full size"
			if a.imageProto == "" {
				how = "opens it in " + a.viewerFor(true)
			}
			out = append(out, vline{kind: lkBody}, vline{kind: lkPart,
				text: fmt.Sprintf("  [ %s  %dx%d  -  V then Return %s ]", im.info.Alt, im.pw, im.ph, how)})
		} else if len(row) > 0 && width+2+cols > w-1 {
			flush()
		}
		row = append(row, block{cols, lines})
		width += 2 + cols
		if im.attach {
			flush()
		}
	}
	flush()
	return out
}

// imageNote is the line above the text that says what is not shown.
func (s *ViewerScreen) imageNote(a *App) string {
	set := s.imgs
	if set == nil || !a.picturesOn() {
		return ""
	}
	wait, failed := set.count(imgWait, true), set.count(imgFailed, false)
	switch mode := a.cfg.General.WebImages; {
	case wait > 0 && mode == "ask" && !set.asked && s.preview:
		// The preview has no Y key: its own note says Return (previewHead).
	case wait > 0 && mode == "ask" && !set.asked:
		if wait == 1 {
			return "[ 1 web picture is not shown. Y loads it from the web ]"
		}
		return fmt.Sprintf("[ %d web pictures are not shown. Y loads them from the web ]", wait)
	case failed > 0:
		var first error
		for _, im := range set.imgs {
			if im.state == imgFailed {
				first = im.err
				break
			}
		}
		return fmt.Sprintf("[ %s not load: %v ]", plural2(failed, "1 picture did", "%d pictures did"), first)
	}
	return ""
}
