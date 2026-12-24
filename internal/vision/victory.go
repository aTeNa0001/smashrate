package vision

import (
	"image"
	"log"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// The victory screen (the winner's big portrait, a gold "1" with laurels at
// the top left and every other placement on cards along the bottom) comes
// right before the results screen: a match ended. When no match is
// recorded after it, that is a miss, and it is said so (see shadow.go).
//
// Until 2026-11-27 every frame around it was also saved under
// data/victory/<time>/, for building a reader of skipped results screens.
// The ready page and the select screen are read now, the one-a-second ring
// keeps the stretch for three hours, and those captures were no longer
// looked at: the saving (a JPEG encode of every frame for seconds at a
// time) is gone.
//
// It is recognised by its two fixed numerals: the gold "1" at the top left,
// read like a placement, and the "2" on the first card at the bottom left,
// which is drawn differently from the placement numerals and is matched
// against its own shape (taken from the live screens; identical on both).
// The "1" alone is not enough: the ready page and some results screens
// have a gold "1" there too.

var (
	victoryOne = config.Region{X: 0.17, Y: 0.0, W: 0.18, H: 0.30}
	victoryTwo = config.Region{X: 0.03, Y: 0.60, W: 0.07, H: 0.16}
	// The first card is larger with fewer players, its "2" further right
	// (2 players, live at the office: x 0.10-0.18); the regions are tried
	// in turn.
	victoryTwos = []config.Region{
		victoryTwo,                           // 7 players
		{X: 0.06, Y: 0.60, W: 0.10, H: 0.17}, // in between
		{X: 0.03, Y: 0.60, W: 0.10, H: 0.18}, // 3-4 players (x 0.047-0.118)
		{X: 0.09, Y: 0.60, W: 0.12, H: 0.18}, // 2 players
	}
)

// victoryCardTwo is the glyph signature of the first card's "2".
const victoryCardTwo uint64 = 0x3e7f270f3e70ff0f

const (
	victoryCheckEvery = 6               // look for the screen every n-th frame (5 a second)
	victoryAfter      = 6 * time.Second // the same screen within this long is the same victory
)

// IsVictory reports whether img is the victory screen.
func (d *Detector) IsVictory(img image.Image) bool {
	var one, two SlotReading
	d.readRank(img, victoryOne, &one)
	if one.Rank != 1 {
		return false
	}
	for _, r := range victoryTwos {
		two = SlotReading{}
		d.readRank(img, r, &two)
		if two.RankHash != 0 && Hamming(two.RankHash, victoryCardTwo) <= 8 {
			return true
		}
	}
	return false
}

// victory looks for the victory screen. It returns true on the frame a new
// one is first seen (a victory screen seen again within victoryAfter of
// the last sighting is the same one).
func (w *Watcher) victory(img image.Image, now time.Time) (started bool) {
	w.vFrames++
	if w.vFrames%victoryCheckEvery != 0 || w.burst != nil || !w.det.IsVictory(img) {
		return false
	}
	started = w.vSeen.IsZero() || now.Sub(w.vSeen) > victoryAfter
	w.vSeen = now
	w.noteVictory(img, now, started)
	if started {
		log.Printf("vision: victory screen")
		w.mu.Lock()
		w.kitVictoryAt = now
		w.mu.Unlock()
	}
	return started
}

// halfSize scales img to half its width and height (nearest pixel).
func halfSize(img image.Image) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()/2, b.Dy()/2))
	for y := 0; y < out.Rect.Dy(); y++ {
		o := out.PixOffset(0, y)
		for x := 0; x < out.Rect.Dx(); x++ {
			r, g, bl := rgbAt(img, b.Min.X+2*x, b.Min.Y+2*y)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = r, g, bl, 255
			o += 4
		}
	}
	return out
}
