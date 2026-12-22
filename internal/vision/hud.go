package vision

import (
	"fmt"
	"image"
	"log"
	"math"
	"slices"
	"time"
)

// The in-match HUD read for who is still in. Along the bottom of a match
// each player has a portrait, a name label with an underline in the port's
// colour and, while they are still in, their damage as big numerals with a
// black outline (white at 0%, then yellow, orange, red). A player knocked
// out of a stock match keeps the portrait and the label but loses the
// numerals. Placements follow the order people went out, so the HUD tells
// two placements the ready page left unread apart: whoever kept their
// numerals longer placed better.
//
// Why: the last two players to leave the results screen often press on
// together, and the game goes on to the select screen before their columns
// show a numeral. The ready page is then read with two placements missing
// and nothing was recorded (2026-12-07 once, 2026-12-12 four times at
// 20:37, 20:44, 20:58, 21:09, all recorded by hand from the HUD).

// The HUD was measured on the office picture (the 95% picture inside the
// border, 1824x1026; see area.go) on 2026-11-23..12-16 frames of 2 to 8
// players. Everything below is in that picture's pixels and scaled to the
// frame.
const hudW, hudH = 1824.0, 1026.0

// hudEnds is the right end of each player's name-label underline, left to
// right; the numerals end just left of it. Two to four players stand at a
// fixed pitch near the middle, five or more spread over the whole width.
func hudEnds(n int) []float64 {
	switch n {
	case 2:
		return []float64{678, 1380}
	case 3:
		return []float64{448, 1039, 1630}
	case 4:
		return []float64{468, 856, 1243, 1632}
	}
	if n < 2 || n > 8 {
		return nil
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = 228 + float64(i)*(1812-228)/float64(n-1)
	}
	return out
}

// hudUnderlineY is the row of the name labels' underline: lower with five
// or more players.
func hudUnderlineY(n int) float64 {
	if n >= 5 {
		return 964
	}
	return 952
}

// hudDigits is where the numerals are looked for: from w left of the
// underline's end to just before it, and the lower part of their height,
// from y0 to y1. The series emblem behind them, in the port's colour,
// stands higher (2026-11-25 17:24:58: 5P's DK emblem over a dark backdrop
// read as numerals after the last knock-out), and the portrait further
// left. Measured row by row on frames of 2 to 8 players.
func hudDigits(n int) (w, y0, y1 float64) {
	if n >= 5 {
		return 190, 928, 956
	}
	return 170, 916, 948
}

// hudOutlined is how many outlined strokes a row of the numerals' region
// must cross, on average, for a player to count as still in (see
// hudStrokes). Measured on the testdata frames: 1.75 to 5.4 with numerals
// (149.4% in dark red the lowest), at most 1.21 without.
const hudOutlined = 1.5

// hudShown reports whether img shows the n-player HUD: the coloured
// underline over the dark bar at the end of most players' labels. A
// knock-out zoom, the victory screen and every menu show none.
func hudShown(img image.Image, n int) bool {
	ends := hudEnds(n)
	if ends == nil {
		return false
	}
	b := img.Bounds()
	sx, sy := float64(b.Dx())/hudW, float64(b.Dy())/hudH
	need := max(2, n-n/3)
	got := 0
	for _, e := range ends {
		x0, x1 := b.Min.X+int((e-60)*sx), b.Min.X+int((e-6)*sx)
		yc := b.Min.Y + int(hudUnderlineY(n)*sy)
		for y := yc - 2; y <= yc+2; y++ {
			if y < b.Min.Y || y >= b.Max.Y {
				continue
			}
			tot, sat := 0, 0
			for x := x0; x < x1; x++ {
				_, s, v := hsv(rgbAt(img, x, y))
				tot++
				if s >= 0.5 && v >= 0.4 {
					sat++
				}
			}
			if tot > 0 && float64(sat) >= 0.6*float64(tot) && hudLabel(img, x0, x1, y) {
				got++
				break
			}
		}
	}
	return got >= need
}

// hudLabel reports the name label's dark bar under an underline at row y
// (white name text on it, so not all of it): a knock-out zoom or a page
// of the results screen can be saturated where the underline would be,
// but not dark just under it.
func hudLabel(img image.Image, x0, x1, y int) bool {
	sy := float64(img.Bounds().Dy()) / hudH
	tot, dark := 0, 0
	for yy := y + int(4*sy); yy <= y+int(14*sy); yy += 3 {
		for x := x0; x < x1; x += 2 {
			tot++
			if luma(img, x, yy) < 90 {
				dark++
			}
		}
	}
	return tot > 0 && float64(dark) >= 0.5*float64(tot)
}

// hudIn tells, player by player left to right, who still shows damage
// numerals. ok is false when img does not show the n-player HUD.
func hudIn(img image.Image, n int) (in []bool, ok bool) {
	if !hudShown(img, n) {
		return nil, false
	}
	for i := range hudEnds(n) {
		in = append(in, hudStrokes(img, n, i) >= hudOutlined)
	}
	return in, true
}

// hudStrokes is how many numeral strokes a row of the i-th player's
// numerals region crosses, on average: a run of fill with the black
// outline on both sides, as thin as a stroke. A series emblem behind the
// numerals is in the port's colour too, but has no black outline: over a
// dark backdrop it once had black on one side and read as numerals
// (2026-11-25 17:24:56, 5P's DK emblem after the last knock-out).
func hudStrokes(img image.Image, n, i int) float64 {
	b := img.Bounds()
	sx, sy := float64(b.Dx())/hudW, float64(b.Dy())/hudH
	e := hudEnds(n)[i]
	w, dy0, dy1 := hudDigits(n)
	x0, x1 := b.Min.X+int((e-w)*sx), b.Min.X+int((e-8)*sx)
	y0, y1 := b.Min.Y+int(dy0*sy), b.Min.Y+int(dy1*sy)
	rows, strokes := 0, 0
	for y := y0; y < y1; y += 2 {
		rows++
		strokes += hudRowStrokes(img, x0, x1, y)
	}
	if rows == 0 {
		return 0
	}
	return float64(strokes) / float64(rows)
}

// hudRowStrokes counts the numeral strokes along row y from x0 to x1: black
// outline, fill as wide as a stroke, black outline.
func hudRowStrokes(img image.Image, x0, x1, y int) int {
	sx := float64(img.Bounds().Dx()) / hudW
	edge := max(1, int(math.Round(5*sx)))    // outline to fill: anti-aliasing
	minFill := max(2, int(math.Round(3*sx))) // a stroke's width, at least
	maxFill := int(math.Round(60 * sx))      // and at most (wider is a backdrop)
	// classes along the row: 'D' outline black, 'F' fill, 'o' other
	cls := make([]byte, 0, max(0, x1-x0))
	for x := x0; x < x1; x++ {
		switch {
		case luma(img, x, y) < 40:
			cls = append(cls, 'D')
		case hudFill(rgbAt(img, x, y)):
			cls = append(cls, 'F')
		default:
			cls = append(cls, 'o')
		}
	}
	strokes := 0
	for x := 0; x < len(cls); {
		if cls[x] != 'D' {
			x++
			continue
		}
		for x < len(cls) && cls[x] == 'D' {
			x++
		}
		// after black: at most edge pixels of other, then fill
		s := x
		for x < len(cls) && cls[x] == 'o' && x-s < edge {
			x++
		}
		f := x
		for x < len(cls) && (cls[x] == 'F' || cls[x] == 'o' && (x+1 < len(cls) && cls[x+1] == 'F' || x+2 < len(cls) && cls[x+2] == 'F')) {
			x++
		}
		fill := x - f
		if fill == 0 {
			continue
		}
		// then at most edge pixels of other, then black again
		s = x
		for x < len(cls) && cls[x] == 'o' && x-s < edge {
			x++
		}
		if x < len(cls) && cls[x] == 'D' && fill >= minFill && fill <= maxFill {
			strokes++
		}
	}
	return strokes
}

// hudFill is the numerals' fill: white at 0%, then yellow, orange, red and
// dark red as damage grows.
func hudFill(r, g, b uint8) bool {
	if r > 200 && g > 190 && b > 150 && int(r)-int(b) < 80 {
		return true // white, a little cream in the JPEG
	}
	return r > 90 && r >= g && int(r)-int(b) > 60 && (int(g)+25 >= int(b) || int(r)-int(g) > 60)
}

// hudMark is one look at the HUD: when, for how many players, and who
// still showed numerals (bit i: the i-th player from the left).
type hudMark struct {
	at    time.Time
	n     int
	still uint8
}

const (
	hudEvery     = time.Second      // how often the HUD is looked at
	hudKeep      = 15 * time.Minute // how much of it is kept
	hudMatchGap  = 20 * time.Second // a longer stretch without it ends a match
	hudStale     = 3 * time.Minute  // the match ended at most this long before its ready page
	hudMinMarks  = 30               // a match shows it at least this often
	hudSeparated = 3 * time.Second  // two players went out at least this far apart
	hudSlack     = 2 * time.Second  // read placements may disagree with the HUD by this much
	hudWindow    = 8                // looks a player is judged in or out over ...
	hudWindowIn  = 5                // ... of which this many must show them in
)

// noteHUD looks at a frame that is not a results screen once a second and
// remembers who showed damage numerals, for every player count whose HUD
// it shows.
func (w *Watcher) noteHUD(img image.Image, now time.Time) {
	if !w.hudAt.IsZero() && now.Sub(w.hudAt) < hudEvery {
		return
	}
	w.hudAt = now
	w.noteHUDNames(img, now)
	var marks []hudMark
	for n := 3; n <= 8; n++ { // a 1-on-1 leaves no two placements to decide
		in, ok := hudIn(img, n)
		if !ok {
			continue
		}
		m := hudMark{at: now, n: n}
		for i, v := range in {
			if v {
				m.still |= 1 << i
			}
		}
		marks = append(marks, m)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	cut := 0
	for cut < len(w.hudMarks) && now.Sub(w.hudMarks[cut].at) > hudKeep {
		cut++
	}
	if cut > 0 {
		w.hudMarks = append(w.hudMarks[:0], w.hudMarks[cut:]...)
	}
	w.hudMarks = append(w.hudMarks, marks...)
}

// hudOut gives, for the n-player match that ended last before t, when each
// player (left to right) was last seen in (see hudWindow);
// ok is false when no such match was seen, or not all of it.
func (w *Watcher) hudOut(n int, t time.Time) (last []time.Time, ok bool) {
	w.mu.Lock()
	var run []hudMark // newest first
	for i := len(w.hudMarks) - 1; i >= 0; i-- {
		m := w.hudMarks[i]
		if m.n != n || !m.at.Before(t) {
			continue
		}
		if len(run) == 0 && t.Sub(m.at) > hudStale {
			break
		}
		if len(run) > 0 && run[len(run)-1].at.Sub(m.at) > hudMatchGap {
			break
		}
		run = append(run, m)
	}
	w.mu.Unlock()
	if len(run) < hudMinMarks {
		return nil, false
	}
	// oldest first; a look can be wrong either way (a backdrop that reads
	// as numerals, numerals flashing on a hit or hidden by a knock-out
	// zoom), so a player counts as in at a look when most of the looks up
	// to it showed them in
	slices.Reverse(run)
	last = make([]time.Time, n)
	for p := 0; p < n; p++ {
		in := 0
		for k, m := range run {
			if m.still&(1<<p) != 0 {
				in++
			}
			if k >= hudWindow && run[k-hudWindow].still&(1<<p) != 0 {
				in--
			}
			if m.still&(1<<p) != 0 && in >= hudWindowIn {
				last[p] = m.at
			}
		}
	}
	for _, l := range last {
		if l.IsZero() {
			return nil, false // someone never seen in: not the whole match
		}
	}
	return last, true
}

// hudPlacements fills the two placements a ready page left unread from the
// HUD of the match before it (t: when the ready page appeared). It decides
// only when every placement that was read agrees with the order the HUD
// shows people going out, and the two went out clearly apart; a time
// match (everyone in to the end), a tie (teams) or a HUD read wrong
// leaves it undecided.
func (w *Watcher) hudPlacements(r *Reading, t time.Time) bool {
	n := len(r.Slots)
	var missing []int
	seen := map[int]bool{}
	for i, s := range r.Slots {
		switch {
		case s.Rank == 0:
			missing = append(missing, i)
		case s.Rank > n || seen[s.Rank]:
			return false
		default:
			seen[s.Rank] = true
		}
	}
	if len(missing) != 2 {
		return false
	}
	var left []int
	for p := 1; p <= n; p++ {
		if !seen[p] {
			left = append(left, p)
		}
	}
	last, ok := w.hudOut(n, t)
	if !ok {
		log.Printf("vision: %d-player ready page with 2 placements unread: no whole match on the HUD before it", n)
		return false
	}
	for i, a := range r.Slots {
		for j, b := range r.Slots {
			if a.Rank > 0 && b.Rank > 0 && a.Rank < b.Rank && last[i].Add(hudSlack).Before(last[j]) {
				log.Printf("vision: %d-player ready page with 2 placements unread: the HUD disagrees with the placements read (%d. out %s, %d. out %s); not decided", n, a.Rank, last[i].Format("15:04:05"), b.Rank, last[j].Format("15:04:05"))
				return false
			}
		}
	}
	i, j := missing[0], missing[1]
	for _, m := range missing {
		for k := range r.Slots {
			if k != m && last[m].Sub(last[k]).Abs() < hudSeparated {
				// out together: maybe a shared placement (the ready page
				// shows two 6th and no 7th), maybe the HUD a look late
				log.Printf("vision: %d-player ready page with 2 placements unread: P%d and P%d went out within %s of each other on the HUD; not decided", n, r.Slots[m].Port, r.Slots[k].Port, hudSeparated)
				return false
			}
		}
	}
	gap := last[i].Sub(last[j])
	if gap < 0 {
		i, j = j, i
	}
	for k, rank := range map[int]int{i: left[0], j: left[1]} {
		r.Slots[k].Rank, r.Slots[k].Inferred, r.Slots[k].FromHUD = rank, true, true
	}
	log.Printf("vision: %d-player ready page: P%d %d. (in until %s) and P%d %d. (until %s) taken from the HUD", n, r.Slots[i].Port, left[0], last[i].Format("15:04:05"), r.Slots[j].Port, left[1], last[j].Format("15:04:05"))
	return true
}

// String shows a mark for logs and tests: "A" in, "." out.
func (m hudMark) String() string {
	s := make([]byte, m.n)
	for i := range s {
		s[i] = '.'
		if m.still&(1<<i) != 0 {
			s[i] = 'A'
		}
	}
	return fmt.Sprintf("%s %s", m.at.Format("15:04:05"), s)
}
