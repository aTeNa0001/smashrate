package vision

import (
	"image"
	"strings"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// The card page: in a 1-on-1 the results screen opens with each fighter
// on a big card (placement top right, caption, badge and name tag at the
// bottom) for about 1.2 s, before the cards turn into the usual panels.
// Players who skip the results screen skip the panels, which show for a
// fraction of a second and mostly while still moving (live at the office,
// 2026-11-21: 178 frames around a 1-on-1, not one panel frame recognised),
// but not the cards. Everything a match needs is on them.
//
// The page is told by its structure, not a learned picture: a placement
// numeral at the top right of both cards, a white caption above the badge
// band, and the band itself (port colour, CPU grey). It is only tried when
// no learned page matched.

// cardSlot is where one card's parts are, as fractions of the frame.
type cardSlot struct {
	Rank, Char, Name, Band config.Region
}

// cardSlots are the two cards of the 1-on-1 card page (measured on the
// live 2026-11-21 frames).
var cardSlots = []cardSlot{
	{
		Rank: config.Region{X: 0.34, Y: 0.03, W: 0.12, H: 0.21},
		Char: config.Region{X: 0.155, Y: 0.70, W: 0.22, H: 0.11},
		Name: config.Region{X: 0.205, Y: 0.83, W: 0.13, H: 0.055},
		Band: config.Region{X: 0.17, Y: 0.82, W: 0.15, H: 0.05},
	},
	{
		Rank: config.Region{X: 0.71, Y: 0.02, W: 0.13, H: 0.24},
		Char: config.Region{X: 0.545, Y: 0.70, W: 0.20, H: 0.12},
		Name: config.Region{X: 0.598, Y: 0.825, W: 0.13, H: 0.055},
		Band: config.Region{X: 0.56, Y: 0.815, W: 0.15, H: 0.05},
	},
}

// PageCards is the 1-on-1 card page.
const PageCards = "cards"

// detectCards reads img as the 1-on-1 card page, if it is one.
func (d *Detector) detectCards(img image.Image) (*Reading, bool) {
	layout, ok := d.cfg.Layout(2, "")
	if !ok || len(layout.Slots) != 2 {
		return nil, false
	}
	b := img.Bounds()
	r := &Reading{Players: 2, Layout: layout, Page: PageCards, Cards: true}
	seen := map[int]bool{}
	for i, c := range cardSlots {
		sr := SlotReading{Port: layout.Slots[i].Port, CaptionTop: -1}
		d.readRank(img, c.Rank, &sr)
		if sr.Rank < 1 || sr.Rank > 2 || seen[sr.Rank] {
			return nil, false
		}
		seen[sr.Rank] = true
		// a caption: white text in the black strip above the band
		if _, ok := whiteBox(img, Rect(b, c.Char)); !ok {
			return nil, false
		}
		grey, ok := cardBand(img, Rect(b, c.Band))
		if !ok {
			return nil, false
		}
		sr.Winner = sr.Rank == 1
		sr.CharRegion, sr.NameRegion = c.Char, c.Name
		sr.NameHash = TagHash(img, Rect(b, c.Name))
		if grey {
			sr.Placeholder, sr.GreyPanel = true, true
		} else if lbl, dist, ok := d.classify(KindName, sr.NameHash, d.cfg.NameThreshold); ok {
			sr.NameDist = dist
			if strings.HasPrefix(lbl, "#") {
				sr.Placeholder = true
			} else {
				sr.Name = lbl
			}
		} else {
			sr.NameDist = dist
		}
		sr.CharHash = DHash(img, Rect(b, c.Char))
		if lbl, dist, ok := d.classify(KindChar, sr.CharHash, d.cfg.CharThreshold); ok {
			sr.Char, sr.CharDist = lbl, dist
		} else {
			sr.CharDist = dist
		}
		r.Slots = append(r.Slots, sr)
	}
	return r, true
}

// cardBand looks at a card's badge band: ok when it is a solid band (a
// port colour, or CPU grey), grey when it is the grey of a CPU.
func cardBand(img image.Image, r image.Rectangle) (grey, ok bool) {
	var n, sat, mid int
	for y := r.Min.Y; y < r.Max.Y; y += 3 {
		for x := r.Min.X; x < r.Max.X; x += 3 {
			cr, cg, cb := rgbAt(img, x, y)
			_, s, v := hsv(cr, cg, cb)
			n++
			switch {
			case s >= 0.45 && v >= 0.35:
				sat++
			case s < 0.2 && v >= 0.35 && v <= 0.85:
				mid++
			}
		}
	}
	if n == 0 {
		return false, false
	}
	switch {
	case sat*2 >= n:
		return false, true
	case mid*2 >= n:
		return true, true
	}
	return false, false
}
