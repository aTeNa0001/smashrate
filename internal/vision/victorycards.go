package vision

import (
	"fmt"
	"image"
	"log"
	"math"
	"path/filepath"
	"strings"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// The victory screen of a match of three or more shows every placement
// but the winner's on cards along the bottom, left to right from 2nd: each
// card is painted in its player's port colour (a CPU's grey), with a dark
// tab of the same colour at its bottom right that holds the port label
// ("4P", "CP"), and the placement numeral at its top left. When the Switch
// goes to sleep on that screen there is no results screen and no ready
// page (2026-12-03 21:51 5p, 2026-12-05 10:15 4p: both recorded by hand),
// but the screen holds the whole result: the winner is the one seat no
// card shows, and the numerals tell ties (two 6th, two 4th on the 7-player
// testdata screens).
//
// The cards sit in a fixed place for each player count and get smaller
// with more players. Measured on 3, 4, 6 and 7-player screens (2026-11-24,
// 11-25 and the testdata 7-player ones); 5 and 8 players are not known (no
// frame of either was kept) and are not read.

// victoryCardTabY is the band the tabs are read in, above the cards'
// bottom outline (y 0.963): the tab's top edge slants, and higher up a
// small card's fighter shows (Little Mac's grey shirt on a 2P card).
var victoryCardTabY = [2]float64{0.944, 0.958}

// victoryCardSpot is one card: right is the inside of its right outline in
// the tab band, numeral the box its placement numeral fills.
type victoryCardSpot struct {
	right   float64
	numeral config.Region
}

func numeralBox(x0, x1, y0, y1 float64) config.Region {
	const pad = 0.012 // a glyph cut by its box gives no signature
	return config.Region{X: x0 - pad, Y: y0 - pad, W: x1 - x0 + 2*pad, H: y1 - y0 + 2*pad}
}

// victoryCardLayouts are the cards 2nd..Nth by player count.
var victoryCardLayouts = map[int][]victoryCardSpot{
	3: {
		{0.332, numeralBox(0.047, 0.118, 0.624, 0.760)},
		{0.607, numeralBox(0.359, 0.419, 0.697, 0.799)},
	},
	4: {
		{0.332, numeralBox(0.047, 0.118, 0.624, 0.760)},
		{0.607, numeralBox(0.359, 0.419, 0.697, 0.799)},
		{0.814, numeralBox(0.620, 0.663, 0.760, 0.833)},
	},
	6: {
		{0.293, numeralBox(0.038, 0.115, 0.619, 0.760)},
		{0.542, numeralBox(0.321, 0.381, 0.687, 0.780)},
		{0.729, numeralBox(0.556, 0.592, 0.751, 0.824)},
		{0.867, numeralBox(0.737, 0.768, 0.780, 0.843)},
		{0.976, numeralBox(0.872, 0.899, 0.794, 0.853)},
	},
	7: {
		{0.280, numeralBox(0.036, 0.107, 0.619, 0.760)},
		{0.505, numeralBox(0.307, 0.351, 0.682, 0.770)},
		{0.671, numeralBox(0.524, 0.556, 0.746, 0.819)},
		{0.802, numeralBox(0.683, 0.713, 0.765, 0.833)},
		{0.898, numeralBox(0.805, 0.828, 0.790, 0.848)},
		{0.973, numeralBox(0.899, 0.921, 0.799, 0.853)},
	},
}

// victoryCardOrder is the order the layouts are tried in: the 4-player
// one before the 3-player one, whose two cards it shares.
var victoryCardOrder = []int{7, 6, 4, 3}

// victoryCards is what a victory screen of three or more shows: ports[i]
// and ranks[i] are the (i+2)th card's port (0 for a CPU) and placement.
type victoryCards struct {
	players int
	ports   []int
	ranks   []int
}

// readVictoryCards reads the cards of a victory screen of three or more
// players. ok is false unless every card of one known layout reads: its
// colour, and a numeral that is the next placement or the one before it
// (a tie).
func (d *Detector) readVictoryCards(img image.Image) (victoryCards, bool) {
	for _, n := range victoryCardOrder {
		if v, ok := d.readCardLayout(img, n); ok {
			return v, true
		}
	}
	return victoryCards{}, false
}

func (d *Detector) readCardLayout(img image.Image, n int) (victoryCards, bool) {
	lay := victoryCardLayouts[n]
	v := victoryCards{players: n}
	prev := 0.0
	for i, c := range lay {
		port, ok := cardTabColour(img, c.right, c.right-prev)
		prev = c.right
		if !ok {
			return victoryCards{}, false
		}
		var sr SlotReading
		d.readRank(img, c.numeral, &sr)
		rank := 2
		if i > 0 {
			if rank, ok = cardRank(img, c.numeral, sr.RankHash, v.ranks[i-1], i+2); !ok {
				return victoryCards{}, false
			}
		} else if sr.RankHash == 0 || Hamming(sr.RankHash, victoryCardTwo) > 8 {
			return victoryCards{}, false
		}
		v.ports = append(v.ports, port)
		v.ranks = append(v.ranks, rank)
	}
	return v, true
}

// cardNumerals are the glyph signatures (ocr.GlyphSignature) of the
// silver numerals on the cards, measured on the testdata screens at every
// card size they were seen at. "3" is bronze and gives no signature (the
// glyph reader takes bright ink only): it is told by its colour.
var cardNumerals = map[int][]uint64{
	2: {victoryCardTwo, 0x3c7f270f3c70ff07, 0x7cff270f3c70ff07, 0x7cff270f3ef0ff0f, 0x7eff270f3e70ff07},
	4: {0x1c3c7e6eeeff0f06, 0x1c3c7c6eeeff0f06, 0x1c3c3c6ceeff0f06, 0x1c3c3c6eeeff0f06},
	5: {0xfcfee0fe26277f3e, 0xfcfee0fe27277f3e, 0xf8fee0fe67077f3e},
	6: {0x78fec4fcf663771e, 0x787ee47c7763771f, 0x78fec0fcfe677f1e, 0x7cfee0fc7763371f},
	7: {0xfe7f0e0e1c1c1c1c},
}

// cardNumeralNear is how far a numeral's signature may be from its digit's
// and cardNumeralGap how much nearer it must be than the other choice's.
const (
	cardNumeralNear = 10
	cardNumeralGap  = 4
)

// cardRank settles a card's placement between the two it can be: tied
// with the card before (prev) or the next place (next). ok is false when
// the numeral is clearly neither.
func cardRank(img image.Image, box config.Region, sig uint64, prev, next int) (int, bool) {
	if prev == next {
		return next, true
	}
	dist := func(digit int) int {
		if digit == 3 {
			// bronze ink in the box, and no silver numeral: the bronze
			// gives no signature, or a stray one when the card behind is
			// bright (a 3P card's yellow); an orange 5P card behind a
			// silver "4" has the bronze's colour, but the 4's signature
			if bronzeNumeral(img, Rect(img.Bounds(), box)) && silverDist(sig) > 16 {
				return 0
			}
			return 64
		}
		best := 64
		if sig == 0 {
			return best
		}
		for _, h := range cardNumerals[digit] {
			best = min(best, Hamming(sig, h))
		}
		return best
	}
	dp, dn := dist(prev), dist(next)
	switch {
	case dn <= cardNumeralNear && dn+cardNumeralGap <= dp:
		return next, true
	case dp <= cardNumeralNear && dp+cardNumeralGap <= dn:
		return prev, true
	}
	return 0, false
}

// silverDist is how far sig is from the nearest silver numeral's.
func silverDist(sig uint64) int {
	best := 64
	if sig == 0 {
		return best
	}
	for _, hs := range cardNumerals {
		for _, h := range hs {
			best = min(best, Hamming(sig, h))
		}
	}
	return best
}

// bronzeNumeral reports whether r holds a fair amount of the bronze of a
// "3" (orange, bright).
func bronzeNumeral(img image.Image, r image.Rectangle) bool {
	n, total := 0, 0
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			cr, cg, cb := rgbAt(img, x, y)
			h, s, v := hsv(cr, cg, cb)
			total++
			if h >= 22 && h <= 45 && s > 0.55 && v > 0.55 {
				n++
			}
		}
	}
	return total > 0 && n*8 >= total
}

// cardTabColour reads the tab of the card whose right outline is expected
// at right (a card width wide): port 1-8, 0 for a CPU's grey. ok is false
// when the tab is not clearly one colour. The fighter's art can reach into
// a small card's tab: the colours are voted, not averaged.
func cardTabColour(img image.Image, right, width float64) (port int, ok bool) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	y0 := b.Min.Y + int(victoryCardTabY[0]*h)
	y1 := b.Min.Y + int(victoryCardTabY[1]*h)
	xr := b.Min.X + int(right*w)
	// the outline: the black run nearest the expected place (the tab
	// itself is dark too, luma 30-40)
	if x, found := cardOutline(img, xr, (y0+y1)/2, int(0.012*w)); found {
		xr = x
	}
	tw := int(math.Min(0.035, 0.4*width) * w)
	x0, x1 := xr-tw, xr-int(0.004*w)
	var votes [9]int
	grey, total := 0, 0
	for y := y0; y < y1; y += 2 {
		for x := x0; x < x1; x += 2 {
			r, g, bl := rgbAt(img, x, y)
			hh, s, v := hsv(r, g, bl)
			total++
			if s < 0.18 && v > 0.2 && v < 0.85 {
				grey++
			}
			if s < 0.35 || v < 0.2 {
				continue
			}
			votes[portOfTabHue(hh)]++
		}
	}
	best := 0
	for p := 1; p <= 8; p++ {
		if votes[p] > votes[best] || best == 0 {
			best = p
		}
	}
	second := 0
	for p := 1; p <= 8; p++ {
		if p != best {
			second = max(second, votes[p])
		}
	}
	vb := votes[best]
	switch {
	case total == 0:
		return 0, false
	case vb*100 >= total*35 && vb >= 3*second && vb > grey:
		return best, true
	case grey*2 >= total && vb*100 < total*15:
		return 0, true
	}
	return 0, false
}

// cardOutline finds the left end of the black run (a card's outline)
// nearest x on row y, within reach.
func cardOutline(img image.Image, x, y, reach int) (int, bool) {
	b := img.Bounds()
	dark := func(x int) bool {
		if x < b.Min.X || x >= b.Max.X {
			return false
		}
		n := 0
		for dy := -4; dy <= 4; dy += 2 {
			if luma(img, x, y+dy) < 20 {
				n++
			}
		}
		return n >= 4
	}
	minRun := max(3, b.Dx()/400)
	best, bestD := 0, reach+1
	for s := x - reach; s <= x+reach; s++ {
		if !dark(s) || dark(s-1) {
			continue
		}
		run := 0
		for dark(s + run) {
			run++
		}
		if run < minRun {
			continue
		}
		if d := abs(s - x); d < bestD {
			best, bestD = s, d
		}
	}
	return best, bestD <= reach
}

// portTabHues are the colours of the card tabs, 1P-8P: darker than the
// results panels' (portHues), 2P's bluer, 5P's yellower and 6P's greener.
// Measured on the testdata screens; 8P's purple was never seen on a card
// and is the panels'.
var portTabHues = [8]float64{354, 213, 50, 122, 29, 179, 331, 260}

// portOfTabHue is the port whose tab colour hue is, 0 when none clearly.
func portOfTabHue(hue float64) int {
	best, second := 0, math.Inf(1)
	bestD := math.Inf(1)
	for i, h := range portTabHues {
		d := hueDist(hue, h)
		switch {
		case d < bestD:
			second, bestD, best = bestD, d, i+1
		case d < second:
			second = d
		}
	}
	if bestD > portHueNear || second < bestD+portHueGap {
		return 0
	}
	return best
}

// victoryCardRanks settles the placements of a reading made from a
// victory screen of three or more with the select screen's seats. The
// seats run in port order and are taken as ports 1..N: a card of a port
// above N (an empty seat between players) does not fit, and is refused.
// A CPU's card is grey: the CPUs' placements go to the CPU seats in seat
// order. ok is false when the cards and the seats do not fit together.
func victoryCardRanks(r *Reading, roster []RosterEntry) bool {
	n := len(r.VictoryCards)
	if len(roster) != n+1 || len(r.Slots) != n+1 || len(r.VictoryRanks) != n {
		return false
	}
	ranks := make([]int, n+1)
	var greyRanks []int
	for i, p := range r.VictoryCards {
		switch {
		case p == 0:
			greyRanks = append(greyRanks, r.VictoryRanks[i])
		case p > n+1 || roster[p-1].CPU || ranks[p-1] != 0:
			return false
		default:
			ranks[p-1] = r.VictoryRanks[i]
		}
	}
	var cpus, open []int // CPU seats; people's seats no card shows
	for i, e := range roster {
		switch {
		case e.CPU:
			cpus = append(cpus, i)
		case ranks[i] == 0:
			open = append(open, i)
		}
	}
	switch {
	case len(open) == 1 && len(greyRanks) == len(cpus):
		if r.VictoryBadge > 0 && r.VictoryBadge != open[0]+1 {
			return false // the badge is another port's: an empty seat put the seats off
		}
		ranks[open[0]] = 1
	case len(open) == 0 && len(greyRanks) == len(cpus)-1:
		greyRanks = append([]int{1}, greyRanks...)
	default:
		return false
	}
	for k, i := range cpus {
		ranks[i] = greyRanks[k]
	}
	for i := range r.Slots {
		r.Slots[i].Rank = ranks[i]
	}
	return true
}

// victoryBadge reads the winner's port badge at the top left: the port
// whose colour most of it is, 0 when that is unclear. A CPU's grey badge
// lets the sky through (it read as 2P's blue on the testdata 7-player
// screen), so the badge is only a check on a person's win.
func victoryBadge(img image.Image) int {
	r := Rect(img.Bounds(), config.Region{X: 0.045, Y: 0.10, W: 0.09, H: 0.11})
	var votes [9]int
	total := 0
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			cr, cg, cb := rgbAt(img, x, y)
			h, s, v := hsv(cr, cg, cb)
			total++
			if s < 0.35 || v < 0.2 {
				continue
			}
			votes[portOfHue(h)]++
		}
	}
	best, second := 0, 0
	for p := 1; p <= 8; p++ {
		if votes[p] > votes[best] || best == 0 {
			best = p
		}
	}
	for p := 1; p <= 8; p++ {
		if p != best {
			second = max(second, votes[p])
		}
	}
	if votes[best]*100 >= total*35 && votes[best] >= 3*second {
		return best
	}
	return 0
}

// victoryCardsAsleep records a match of three or more from the victory
// screen the Switch went to sleep on (see victoryAsleep). Capture
// goroutine only.
func (w *Watcher) victoryCardsAsleep(v *victorySeen) {
	c := v.cards
	layout, ok := w.cfg.Layout(c.players, "")
	if !ok || len(layout.Slots) != c.players {
		return
	}
	r := &Reading{Players: c.players, Layout: layout, Page: PageReady, FromVictory: true,
		VictoryCards: c.ports, VictoryRanks: c.ranks, VictoryBadge: v.badge}
	for _, s := range layout.Slots {
		r.Slots = append(r.Slots, SlotReading{Port: s.Port, CaptionTop: -1, Rank: 1})
	}
	var cards []string
	for i, p := range c.ports {
		who := fmt.Sprintf("%dP", p)
		if p == 0 {
			who = "CPU"
		}
		cards = append(cards, fmt.Sprintf("%d位 %s", c.ranks[i], who))
	}
	what := strings.Join(cards, ", ")
	log.Printf("vision: the Switch went to sleep on a %d-player victory screen (%s; cards %s) with nothing recorded: recording it from that screen", c.players, v.start.Format("15:04:05"), what)
	b := &burst{start: v.start, last: v.seen, frames: 1, readings: map[string]*burstEntry{}}
	dir := w.burstDir(b)
	if dir != "" {
		_ = writeJPEG(filepath.Join(dir, "victory.jpg"), v.img, 85)
		burstLogDir(dir, fmt.Sprintf("%d-player victory screen, cards %s, the Switch asleep after it", c.players, what))
	}
	w.dispatch(&recordJob{dir: dir, img: v.img, merged: r, vote: "victory screen", start: v.start, sel: w.selectFrames(v.start)})
}
