package vision

import (
	"image"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// The ready page read column by column. Each player leaves the results
// screen on their own: their panel flips to READY FOR THE NEXT BATTLE, a
// black column with only the placement numeral at the top, while the
// others may still show the results or the detail page. Such a mixed
// screen matches no whole-screen template, and with six or more players it
// is almost all that is seen (2026-11-25). A column is ready when the band
// under its numeral is black and the numeral reads; the frame is the ready
// page of the layout whose columns read so, with no placement beyond the
// player count. The numerals are matched by shape (the built-in and learned
// signatures), so nothing has to be taught first.

// readyDark is how much of the band under a ready column's numeral is
// black (gameplay, the select screen and the results page show far less).
const readyDark = 0.75

// readyMinShare is the share of a layout's columns that must read as ready
// for the frame to count: a wrong layout's columns straddle the real ones
// and read a numeral here and there at most.
const readyMinShare = 0.6

// readyColumn reports whether slot's column shows the ready page's black
// band under the numeral.
func readyColumn(img image.Image, slot config.Slot) bool {
	b := img.Bounds()
	c := slot.Char // spans the panel's width
	r := Rect(b, config.Region{X: c.X + c.W*0.15, Y: 0.25, W: c.W * 0.7, H: 0.07})
	n, dark := 0, 0
	for y := r.Min.Y; y < r.Max.Y; y += 4 {
		for x := r.Min.X; x < r.Max.X; x += 4 {
			n++
			if luma(img, x, y) < 40 {
				dark++
			}
		}
	}
	return n > 0 && float64(dark) >= readyDark*float64(n)
}

// detectReadyColumns reads a ready page, whole or mixed with other pages.
func (d *Detector) detectReadyColumns(img image.Image) (*Reading, bool) {
	// a cheap look first: most of the band across the frame is black
	b := img.Bounds()
	y, dark := b.Min.Y+b.Dy()*285/1000, 0
	for i := 0; i < 32; i++ {
		if luma(img, b.Min.X+(2*i+1)*b.Dx()/64, y) < 40 {
			dark++
		}
	}
	if dark < 12 {
		return nil, false
	}
	var best *Reading
	bestRead := 0
	for _, layout := range d.cfg.Layouts {
		if layout.Mode != "" {
			continue // a team battle's ready page looks the same: read as free-for-all
		}
		need := max(2, int(readyMinShare*float64(layout.Players)+0.999))
		dark := 0
		for _, s := range layout.Slots {
			if readyColumn(img, s) {
				dark++
			}
		}
		if dark < need {
			continue
		}
		r := &Reading{Players: layout.Players, Layout: layout, Page: PageReady}
		read, valid := 0, true
		for _, s := range layout.Slots {
			sr := SlotReading{Port: s.Port, CaptionTop: -1}
			if readyColumn(img, s) {
				d.readRank(img, readyRankRegion(s), &sr)
			}
			if sr.Rank > layout.Players {
				valid = false
			}
			if sr.Rank > 0 {
				read++
			}
			r.Slots = append(r.Slots, sr)
		}
		if !valid || read < need {
			continue
		}
		if read > bestRead || (read == bestRead && best != nil && layout.Players < best.Players) {
			best, bestRead = r, read
		}
	}
	if best == nil {
		return nil, false
	}
	fillMissingRank(best)
	return best, true
}
