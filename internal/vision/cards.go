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
// live 2026-11-21 frames; as fractions of the picture, which there was 95%
// of the frame, see area.go).
var cardSlots = []cardSlot{
	{
		Rank: config.Region{X: 0.332, Y: 0.005, W: 0.126, H: 0.221},
		Char: config.Region{X: 0.137, Y: 0.711, W: 0.232, H: 0.116},
		Name: config.Region{X: 0.189, Y: 0.847, W: 0.137, H: 0.058},
		Band: config.Region{X: 0.153, Y: 0.837, W: 0.158, H: 0.053},
	},
	{
		Rank: config.Region{X: 0.721, Y: 0, W: 0.137, H: 0.247},
		Char: config.Region{X: 0.547, Y: 0.711, W: 0.211, H: 0.126},
		Name: config.Region{X: 0.603, Y: 0.842, W: 0.137, H: 0.058},
		Band: config.Region{X: 0.563, Y: 0.832, W: 0.158, H: 0.053},
	},
}

// cardSlots3 are the three cards of the 3-player card page (measured on
// the office's 2026-11-22 20:12 frames, which stayed on it for a minute):
// equal cards at a pitch of 0.326, placement at the top right (the
// winner's, behind its laurels, reaches further left and higher), caption
// over the black strip, badge and name tag under it.
var cardSlots3 = func() []cardSlot {
	var out []cardSlot
	for _, l := range []float64{0.015, 0.342, 0.668} {
		out = append(out, cardSlot{
			Rank: config.Region{X: l + 0.19, Y: 0, W: 0.135, H: 0.235},
			Char: config.Region{X: l + 0.005, Y: 0.715, W: 0.20, H: 0.115},
			Name: config.Region{X: l + 0.06, Y: 0.83, W: 0.15, H: 0.07},
			Band: config.Region{X: l + 0.14, Y: 0.84, W: 0.05, H: 0.04},
		})
	}
	return out
}()

// cardPages are the card pages by player count.
var cardPages = map[int][]cardSlot{2: cardSlots, 3: cardSlots3}

// PageCards is the card page (1-on-1 and 3 players).
const PageCards = "cards"

// detectCards reads img as a card page, if it is one.
func (d *Detector) detectCards(img image.Image) (*Reading, bool) {
	for _, n := range []int{2, 3} {
		if r, ok := d.detectCardsOf(img, n); ok {
			return r, true
		}
	}
	return nil, false
}

// detectCardsOf reads img as the n-player card page.
func (d *Detector) detectCardsOf(img image.Image, n int) (*Reading, bool) {
	slots := cardPages[n]
	layout, ok := d.cfg.Layout(n, "")
	if !ok || len(layout.Slots) != n || len(slots) != n {
		return nil, false
	}
	b := img.Bounds()
	r := &Reading{Players: n, Layout: layout, Page: PageCards, Cards: true}
	seen := map[int]bool{}
	unread := 0
	// the cheap checks first, on every card: this runs on every frame, and
	// reading the numerals (most of its cost) is wasted on gameplay
	// (the band's colour, sampled every third pixel, before the caption,
	// which reads every pixel of its region: both must hold)
	greys := make([]bool, len(slots))
	for i, c := range slots {
		grey, ok := cardBand(img, Rect(b, c.Band))
		if !ok {
			return nil, false
		}
		greys[i] = grey
	}
	for _, c := range slots {
		// a caption: white text in the black strip above the band
		if _, ok := whiteBox(img, Rect(b, c.Char)); !ok {
			return nil, false
		}
	}
	for i, c := range slots {
		sr := SlotReading{Port: layout.Slots[i].Port, CaptionTop: -1}
		d.readRank(img, c.Rank, &sr)
		switch {
		case sr.Rank == 0 && n >= 3 && sr.RankHash != 0 && unread == 0:
			// a numeral is there but not one known in this font: with
			// three cards one can be inferred from the other two (below)
			unread++
		case sr.Rank < 1 || sr.Rank > n || seen[sr.Rank]:
			return nil, false
		default:
			seen[sr.Rank] = true
		}
		grey := greys[i]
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
	if n >= 3 && d.numeralBetweenCards(img, slots) {
		return nil, false
	}
	if unread > 0 {
		fillMissingRank(r)
		for i := range r.Slots {
			if r.Slots[i].Rank == 0 {
				return nil, false
			}
			r.Slots[i].Winner = r.Slots[i].Rank == 1
		}
	}
	return r, true
}

// numeralBetweenCards reports a placement numeral where this page has
// none: left of a card's own numeral, over its portrait. The card page of
// five to eight players has narrower cards, and two or three of them can
// stand where this page's bands, captions and numerals are: live on
// 2026-12-08 22:52 a 7-player card page read as the 3-player one (its 3rd
// and 2nd places under two of the numerals, the one between "inferred"),
// and that one frame, a page with headers, outvoted twenty frames of the
// 7-player ready page, so the match was not recorded. Those pages show
// the other cards' numerals in between; this one never does. (Only asked
// of three cards: beside the two of a 1-on-1 the blurred backdrop shows.)
func (d *Detector) numeralBetweenCards(img image.Image, slots []cardSlot) bool {
	left := 0.0
	for _, c := range slots {
		if w := c.Rank.X - left; w > 0.05 {
			var sr SlotReading
			d.readRank(img, config.Region{X: left, Y: 0, W: w, H: c.Rank.H}, &sr)
			if sr.Rank > 0 {
				return true
			}
		}
		left = c.Rank.X + c.Rank.W
	}
	return false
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
