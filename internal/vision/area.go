package vision

import (
	"image"
	"image/color"
)

// The picture inside a black border. A console can be set to shrink its
// output (the Switch's 画面サイズの調整, 95-100%); the office's is, and every
// region measured on a full-size picture was then a few percent off: the
// 3-player results screen was taken for the 2-player one or not seen at
// all, and nothing was recorded for a day (2026-11-22, picture at x 48-1872,
// y 27-1053 of 1920x1080: 95%). Frames are read through a view of the
// active area, so the regions are fractions of the picture, not of the
// signal.

// borderLuma is the brightness below which a pixel counts as border black
// (JPEG and the capture's limited range leave black a little above 0).
const borderLuma = 40

// maxBorder is the widest margin looked for, as a fraction of the side: a
// 90% picture leaves 5% on each side.
const maxBorder = 0.06

// ActiveArea finds the picture inside a black border. ok is false when the
// frame does not tell (a dark scene, a frame black on one side only): the
// margins must be symmetric and the picture scaled the same both ways, as a
// console's shrunk output is.
func ActiveArea(img image.Image) (image.Rectangle, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 64 || h < 64 {
		return b, false
	}
	maxX, maxY := int(float64(w)*maxBorder)+1, int(float64(h)*maxBorder)+1
	left, right, top, bottom := margins(img)
	if left == maxX || right == maxX || top == maxY || bottom == maxY {
		return b, false // black beyond any border: a dark scene
	}
	// The shrunk picture is centred and keeps its aspect: the side margins
	// are equal and the top one follows from them. The bottom only has to
	// be at least as dark: many screens end in a black strip of their own
	// (the results panels' bottom row), which is picture, not border.
	tolX, tolY := w/200+2, h/200+2
	if left <= tolX && right <= tolX && top <= tolY {
		// at most a sliver (or a dark edge of the picture): 1% does not
		// move a region off its text
		return b, true
	}
	if abs(left-right) > tolX {
		return b, false
	}
	scale := float64(w-left-right) / float64(w)
	wantTop := int(float64(h) * (1 - scale) / 2)
	if abs(top-wantTop) > tolY || bottom < top-tolY {
		return b, false
	}
	return image.Rect(b.Min.X+left, b.Min.Y+top, b.Max.X-right, b.Max.Y-top), true
}

// margins measures the black border on each side, up to maxBorder.
func margins(img image.Image) (left, right, top, bottom int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	maxX, maxY := int(float64(w)*maxBorder)+1, int(float64(h)*maxBorder)+1
	// a column (row) is border when every sampled pixel along it is black;
	// samples span the middle 80% of the other axis
	colBlack := func(x int) bool {
		for i := 0; i < 32; i++ {
			y := b.Min.Y + h/10 + i*(h*8/10)/32
			if luma(img, x, y) >= borderLuma {
				return false
			}
		}
		return true
	}
	rowBlack := func(y int) bool {
		for i := 0; i < 48; i++ {
			x := b.Min.X + w/10 + i*(w*8/10)/48
			if luma(img, x, y) >= borderLuma {
				return false
			}
		}
		return true
	}
	for left < maxX && colBlack(b.Min.X+left) {
		left++
	}
	for right < maxX && colBlack(b.Max.X-1-right) {
		right++
	}
	for top < maxY && rowBlack(b.Min.Y+top) {
		top++
	}
	for bottom < maxY && rowBlack(b.Max.Y-1-bottom) {
		bottom++
	}
	return
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func luma(img image.Image, x, y int) int {
	r, g, bl := rgbAt(img, x, y)
	return (299*int(r) + 587*int(g) + 114*int(bl)) / 1000
}

// framed is a view of the active area of a frame: Bounds is the picture,
// pixels keep their coordinates in the frame.
type framed struct {
	img image.Image
	r   image.Rectangle
}

func (f *framed) ColorModel() color.Model { return f.img.ColorModel() }
func (f *framed) Bounds() image.Rectangle { return f.r }
func (f *framed) At(x, y int) color.Color { return f.img.At(x, y) }
func (f *framed) RGBAt(x, y int) (r, g, b uint8) {
	return rgbAt(f.img, x, y)
}

// inArea returns img seen through the area r (img itself when r is the
// whole frame).
func inArea(img image.Image, r image.Rectangle) image.Image {
	if f, ok := img.(*framed); ok {
		img = f.img
	}
	if r.Empty() || r == img.Bounds() || !r.In(img.Bounds()) {
		return img
	}
	return &framed{img: img, r: r}
}

// Normalize returns img seen through its active area when it has a border
// (see ActiveArea); for a single frame with nothing before it, as `vision
// test` and replays read them. The watcher keeps the area found on earlier
// frames for frames that do not tell (see Watcher.frame).
func Normalize(img image.Image) image.Image {
	if r, ok := ActiveArea(img); ok {
		return inArea(img, r)
	}
	return img
}

// areaTracker keeps the active area across frames: a new area is taken
// once it has been measured on areaConfirm frames in a row (a single frame
// can look bordered by chance: a dark scene with a bright centre).
type areaTracker struct {
	size      image.Rectangle // the frame bounds the area was measured on
	area      image.Rectangle // zero until known
	candidate image.Rectangle
	seen      int
	whole     bool // the latest frame had picture at a side edge of the frame
}

const areaConfirm = 5

// frame returns img seen through the tracked active area.
func (t *areaTracker) frame(img image.Image) image.Image {
	if b := img.Bounds(); b != t.size {
		*t = areaTracker{size: b}
	}
	// picture up to the left or the right edge: no console's border (a
	// desktop's dark side bar or menu bar may make the other sides black)
	left, right, _, _ := margins(img)
	t.whole = left <= img.Bounds().Dx()/200+2 || right <= img.Bounds().Dx()/200+2
	if r, ok := ActiveArea(img); ok {
		if near(r, t.candidate) {
			t.seen++
		} else {
			t.candidate, t.seen = r, 1
		}
		if t.area.Empty() || (t.seen >= areaConfirm && !near(r, t.area)) {
			t.area = r
		}
	}
	if t.area.Empty() {
		return img
	}
	return inArea(img, t.area)
}

// near: two areas within two pixels on every side.
func near(a, b image.Rectangle) bool {
	return abs(a.Min.X-b.Min.X) <= 2 && abs(a.Min.Y-b.Min.Y) <= 2 && abs(a.Max.X-b.Max.X) <= 2 && abs(a.Max.Y-b.Max.Y) <= 2
}
