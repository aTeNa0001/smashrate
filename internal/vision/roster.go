package vision

import (
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aTeNa0001/smashrate/internal/characters"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// The roster is who plays which port, read from the character select
// screen before the match. Six or more people mash through the results
// screen (2026-11-25: of four 6-7 player matches, two showed only the
// READY FOR THE NEXT BATTLE page and two a results screen whose panels were
// each on a different page), so the names cannot come from it; the ready
// page still shows every port's placement for seconds. The select screen
// shows, per port from the left, the fighter's name in katakana over the
// portrait and the player's name tag in a pale box with a black outline.

// KindRosterName is the template kind of the select screen's name boxes,
// kept apart from the results screen's tags (another crop, another look).
const KindRosterName = "roster-name"

// KindRosterText is the select screen's name boxes again, hashed by their
// text alone (textHash). The box hash also sees the box's pale fill and
// the fighter name's black edge dipping into its top, which change with
// the fighter: a one-letter tag (「あ」) is mostly fill, and on 2026-11-30
// its box was unread under R.O.B. and King K. Rool and once taken for
// いけす's, its own box hash 13 bits from every one of its 184 templates.
// The text hash came out the same under every fighter.
const KindRosterText = "roster-text"

// textThreshold is how near a text hash must be to a learned one. One tag
// measured 14 apart between two layouts (the glyph lands on other pixels),
// 0-2 within one; different people's tags were 23 or more apart (but see
// textSure: on 2026-12-02 five people's lay within 7-10 of けんちゃな's).
const textThreshold = 10

// textSure is how near a text hash decides alone; nearer than
// textThreshold but farther than this, OCR may overrule it (rosterName).
const textSure = 4

// RosterEntry is one port of the select screen.
type RosterEntry struct {
	Port int
	Name string // "" when unread
	CPU  bool   // a default tag (CPU, プレイヤー3): not a person
	Char string // character key, "" when unread (a Mii shows its own name)
	// portraits are the hashes of the portrait on the frames read (newest
	// first, empty boxes left out), for learning the fighter once the
	// results screen names it
	portraits []uint64
	// hashes and texts are the name box's box and text hashes on the frames
	// read, for forgetting the templates that named it wrongly once the
	// results screen settles who it was
	hashes, texts []uint64
}

// selectBanner is the yellow mode banner (通常戦) at the top of the select
// screen.
func selectBanner(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	n, yellow := 0, 0
	for gy := 0; gy < 4; gy++ {
		y := b.Min.Y + h*(20+gy*13)/1000
		for gx := 0; gx < 24; gx++ {
			x := b.Min.X + w*(200+gx*12)/1000
			n++
			r, g, bl := rgbAt(img, x, y)
			if r > 190 && g > 170 && bl < 110 {
				yellow++
			}
		}
	}
	return yellow*10 >= n*6
}

// nameBoxes finds the select screen's name boxes, left to right (port 1
// first): pale boxes outlined in black, all of one width and evenly
// spaced. A box partly hidden under a cursor (they are often left there
// when the match starts) is placed from its neighbours' spacing when some
// of its outline shows. It returns nil unless two to eight boxes are found.
func nameBoxes(img image.Image) []image.Rectangle {
	boxes, _ := findNameBoxes(img)
	return boxes
}

// findNameBoxes is nameBoxes, also telling which boxes were placed from
// the spacing (partly hidden: their text is not to be read).
func findNameBoxes(img image.Image) (boxes []image.Rectangle, hidden []bool) {
	for _, dy := range nameBoxRows {
		if boxes, hidden = findNameBoxesAt(img, dy); boxes != nil {
			return boxes, hidden
		}
	}
	return nil, nil
}

// nameBoxRows are the heights the name boxes are looked for at, as shifts
// from where three to eight players' boxes sit. Two players get wider
// panels and their boxes sit higher (top outline at 0.858, bottom at
// 0.915; 2026-11-27 22:25-22:44: the select screen was never seen between
// みね's and いけす's matches, and five of them went unrecorded).
var nameBoxRows = []float64{0, -0.008}

// findNameBoxesAt is findNameBoxes with the boxes' rows shifted by dy.
func findNameBoxesAt(img image.Image, dy float64) (boxes []image.Rectangle, hidden []bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	at := func(f float64) int { return b.Min.Y + int((f+dy)*float64(h)) }
	light := func(x, y int) bool { return luma(img, x, y) > 165 }
	darkIn := func(x int, from, to float64) (int, bool) {
		for y := at(from); y <= at(to); y++ {
			if luma(img, x, y) < 45 {
				return y, true
			}
		}
		return 0, false
	}
	// starts are, per column, the rows of the top band where a dark stretch
	// begins (not the band's first row: that one comes from above). See the
	// top edge below.
	bandTop, bandBottom := at(0.860), at(0.882)
	starts := make([][]int, w)
	// outlined: the box's black top and bottom edges at this column
	outlined := make([]bool, w)
	type run struct{ x0, x1, top, bottom int }
	var runs []run
	cur := run{x0: -1}
	for i := 0; i <= w; i++ {
		x := b.Min.X + i
		ok := false
		var top, bottom int
		if i < w {
			var okT, okB bool
			top, okT = darkIn(x, 0.860, 0.882)
			// (down to 0.928 and no further: the port panel's black frame
			// begins at 0.930, lower beside the box, and with a dark portrait
			// above and pale panel between, the columns beside a box passed
			// for more of it. The box came out 15 px taller and wider than it
			// is, no text was found in it, and its shape alone matched
			// whoever's box had been learned that way: on 2026-12-10 22:43
			// and 23:36 はるか on Donkey Kong was read as かねこ, one match
			// recorded under his name and one, with かねこ "twice", not at
			// all.)
			bottom, okB = darkIn(x, 0.920, 0.928)
			outlined[i] = okT && okB
			if outlined[i] {
				dark := true // the row above the band counts as dark: no start on the first row
				for y := bandTop; y <= bandBottom; y++ {
					d := luma(img, x, y) < 45
					if d && !dark {
						starts[i] = append(starts[i], y)
					}
					dark = d
				}
			}
			// pale above or below the text (a glyph may cross one of the rows)
			ok = outlined[i] && (light(x, at(0.884)) || light(x, at(0.918)))
		}
		switch {
		case ok && cur.x0 < 0:
			cur = run{x0: i, x1: i + 1, top: top, bottom: bottom}
		case ok && i-cur.x1 <= w/150: // a glyph touching a row: same box
			cur.x1 = i + 1
		case !ok && cur.x0 >= 0 && i-cur.x1 > w/150:
			runs = append(runs, cur)
			cur = run{x0: -1}
		}
	}
	if cur.x0 >= 0 {
		runs = append(runs, cur)
	}
	var long []run
	for _, r := range runs {
		if r.x1-r.x0 >= w*7/100 {
			long = append(long, r)
		}
	}
	if len(long) < 2 {
		return nil, nil
	}
	widths := make([]int, len(long))
	for i, r := range long {
		widths[i] = r.x1 - r.x0
	}
	sort.Ints(widths)
	bw := widths[len(widths)/2]
	var full []run // whole boxes; shorter runs are boxes under a cursor
	for _, r := range long {
		if d := r.x1 - r.x0 - bw; d*5 <= bw && -d*5 <= bw {
			full = append(full, r)
		}
	}
	if len(full) < 2 {
		return nil, nil
	}
	// The top edge: the row where the outline begins on most of the box's
	// columns. The first dark row of the band at the box's first column was
	// taken for it, and the fighter's name stands right above the box: the
	// black around its letters, or a dark portrait, reaches into the band,
	// and a box in four came out up to 15 px taller than it is (its portrait
	// and its box hash then taken 15 px off). The outline is a straight
	// line under all of that. Where everything above runs into it on every
	// column, the first column's reading stands as before.
	for k := range full {
		r := &full[k]
		votes := map[int]int{}
		for i := r.x0; i < r.x1; i++ {
			for _, y := range starts[i] {
				votes[y]++
			}
		}
		best, n := 0, 0
		for y, v := range votes {
			if v > n || (v == n && y > best) {
				best, n = y, v
			}
		}
		if n*5 >= r.x1-r.x0 {
			r.top = best
		}
	}

	// the spacing: the median of the steps between boxes, at their left and
	// at their right edges. A box a cursor cuts short still counts as a box,
	// but one of its edges is off (2026-11-26: 4P cut by 3P's cursor made the
	// smallest step 256 for 290, and 2P-6P were all taken for boxes under
	// cursors, a newcomer among them left unnamed). A step over a box not
	// found counts as two.
	rough := w
	for i := 1; i < len(full); i++ {
		rough = min(rough, full[i].x0-full[i-1].x0)
	}
	var steps []int
	for i := 1; i < len(full); i++ {
		for _, d := range []int{full[i].x0 - full[i-1].x0, full[i].x1 - full[i-1].x1} {
			k := max(1, (d+rough/2)/max(1, rough))
			steps = append(steps, d/k)
		}
	}
	sort.Ints(steps)
	pitch := steps[(len(steps)-1)/2]
	if pitch < bw {
		return nil, nil // overlapping "boxes": not the select screen
	}
	ref := full[0]
	shows := func(x0 int) bool { // enough of a box's outline at x0
		if x0 < 0 || x0+bw > w*96/100 {
			return false
		}
		n := 0
		for i := x0; i < x0+bw; i++ {
			if outlined[i] {
				n++
			}
		}
		return n*4 >= bw
	}
	// An empty seat ("4P なし" between players) shows enough of an outline
	// there to pass for a box under a cursor, but nothing is written in it:
	// a name box holds text (a name or a default tag) even with a cursor
	// over part of it. Counted as a box, it made the select screen one
	// player more than the match and the roster went unused (2026-11-27
	// 00:10 and 00:19: two 4-player matches seen only on the ready page were
	// not recorded).
	// With no outline at all it is flat panel there (one grey, measured
	// 98-121), and is skipped too instead of ending the row as a hole
	// (2026-11-27: 4P empty between 3P and 5P, the select screen refused
	// for every match of the night).
	seat := func(x0 int) (empty, flat bool) {
		if x0 < 0 || x0+bw > w {
			return false, false
		}
		y := (ref.top + ref.bottom) / 2
		n, dark, lo, hi := 0, 0, 255, 0
		// inside the seat only: a box before it placed from the spacing (under
		// a cursor) leaves the step unsnapped, and a few pixels' drift put the
		// next panel's edge in (2026-11-29 21:08:03: 5P under its cursor, 7P
		// empty taken for a hole, and the select screen not seen at all)
		for i := x0 + bw/8; i < x0+bw-bw/8; i += 2 {
			n++
			l := luma(img, b.Min.X+i, y)
			if l < 45 {
				dark++
			}
			lo, hi = min(lo, l), max(hi, l)
		}
		return dark*100 < n*3, hi-lo <= 50
	}
	empty := func(x0 int) bool { e, _ := seat(x0); return e }
	emptySeat := func(x0 int) bool { e, f := seat(x0); return e && f }
	for x0 := ref.x0 - pitch*((ref.x0)/pitch); x0+bw <= w; x0 += pitch {
		var found *run
		for k := range full {
			if d := full[k].x0 - x0; d*6 < pitch && -d*6 < pitch {
				found = &full[k]
			}
		}
		switch {
		case found != nil:
			x0 = found.x0 // the next one is a pitch from here: no drift
			boxes = append(boxes, image.Rect(b.Min.X+found.x0, found.top, b.Min.X+found.x1, found.bottom))
			hidden = append(hidden, false)
		case shows(x0) && empty(x0):
			// an empty seat: no player here, and not a hole either
		case shows(x0):
			boxes = append(boxes, image.Rect(b.Min.X+x0, ref.top, b.Min.X+x0+bw, ref.bottom))
			hidden = append(hidden, true)
		case len(boxes) > 0 && x0 < full[len(full)-1].x0 && emptySeat(x0):
			// an empty seat without an outline: skipped, not a hole
		case len(boxes) > 0 && x0 < full[len(full)-1].x0:
			return nil, nil // a hole between boxes: not evenly spaced boxes
		}
	}
	if len(boxes) < 2 || len(boxes) > 8 {
		return nil, nil
	}
	return boxes, hidden
}

// IsCharacterSelect reports whether img is the character select screen
// with at least two players' boxes visible.
func IsCharacterSelect(img image.Image) bool {
	return selectBanner(img) && nameBoxes(img) != nil
}

// nameCrop is the inside of a name box.
func nameCrop(box image.Rectangle) image.Rectangle {
	m := max(3, box.Dy()/10)
	return image.Rect(box.Min.X+m, box.Min.Y+m, box.Max.X-m, box.Max.Y-m)
}

// fighterCrop is where the fighter's name sits above a name box: white
// katakana outlined in black over the portrait, right-aligned, sometimes
// wider than the box.
func fighterCrop(img image.Image, box image.Rectangle) image.Rectangle {
	b := img.Bounds()
	bw := box.Dx()
	r := image.Rect(box.Min.X-bw/10, b.Min.Y+b.Dy()*800/1000, box.Max.X+bw/5, box.Min.Y-2)
	return r.Intersect(b)
}

// KindRosterChar is the template kind of the select screen's portraits,
// labelled with character keys. The fighter's name over the portrait is
// white katakana outlined in black on a busy picture, and Windows OCR reads
// it seldom (2026-11-28: one 6-player evening, two names out of six a
// match); the portrait itself is the same picture every time.
const KindRosterChar = "roster-char"

// portraitRect is the fighter's portrait above a name box, between the box
// row's top edge and the fighter's name.
func portraitRect(img image.Image, box image.Rectangle) image.Rectangle {
	b := img.Bounds()
	h := b.Dy()
	return image.Rect(box.Min.X, box.Min.Y-h*22/100, box.Max.X, box.Min.Y-h*75/1000).Intersect(b)
}

// minPortraitDetail is the least detail (percent of neighbouring cells
// that differ, see portraitDetail) a portrait must show. An empty box (no
// fighter picked: two flat colours and the player's cursor) measured 6-30
// on 2026-11-28 and the same in every box, a fighter's portrait 36-72;
// a portrait fading in on a new pick 10-19.
const minPortraitDetail = 34

// portraitDetail is the percent of a 32x16 grid's horizontal neighbours
// differing by more than 12 levels of grey.
func portraitDetail(img image.Image, r image.Rectangle) int {
	g := grayGrid(img, r, 32, 16)
	n := 0
	for y := 0; y < 16; y++ {
		for x := 0; x+1 < 32; x++ {
			if d := g[y*32+x] - g[y*32+x+1]; d > 12 || d < -12 {
				n++
			}
		}
	}
	return n * 100 / (31 * 16)
}

// portraitHash is the portrait's hash, ok false for a box showing no
// fighter (nothing to learn or match there).
func portraitHash(img image.Image, box image.Rectangle) (h uint64, ok bool) {
	r := portraitRect(img, box)
	if r.Dx() < 16 || r.Dy() < 16 || portraitDetail(img, r) < minPortraitDetail {
		return 0, false
	}
	return DHash(img, r), true
}

// portraitThreshold: one fighter's portrait measured 0-10 bits apart
// between frames (a cursor over part of it), different fighters 12 or
// more; a match must also be portraitMargin closer than any other fighter.
const (
	portraitThreshold = 8
	portraitMargin    = 4
)

// classifyPortrait is the fighter a portrait hash shows, if a learned one
// is close and no other fighter nearly as close.
func (d *Detector) classifyPortrait(h uint64) (string, bool) {
	best, bestDist, second := "", 65, 65
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.templates[KindRosterChar] {
		dist := Hamming(t.Hash, h)
		switch {
		case dist < bestDist:
			if t.Label != best {
				second = bestDist
			}
			best, bestDist = t.Label, dist
		case t.Label != best && dist < second:
			second = dist
		}
	}
	return best, best != "" && bestDist <= portraitThreshold && second-bestDist >= portraitMargin
}

// resolveFighter turns an OCR'd fighter name into a character key: the
// exact Japanese name, else the one name a single character away (OCR
// drops or swaps a kana), else "" (a Mii shows its own name).
func resolveFighter(text string) string {
	n := ocr.NormalizeName(text)
	if n == "" {
		return ""
	}
	if c, ok := characters.ResolveExact(n); ok {
		return c.Key
	}
	if koopaJrName(n) {
		return "bowser_jr"
	}
	best, bestD, ties := "", 99, 0
	for _, c := range characters.All {
		d := ocr.Levenshtein(n, ocr.NormalizeName(c.NameJA))
		switch {
		case d < bestD:
			best, bestD, ties = c.Key, d, 1
		case d == bestD:
			ties++
		}
	}
	limit := 1
	if len([]rune(n)) >= 6 {
		limit = 2
	}
	if bestD <= limit && ties == 1 {
		return best
	}
	return ""
}

// koopaJrName: クッパJr.'s name read with its "Jr." half there ("クッパJ",
// "クッパジr"). Without this the one kana-or-letter away rule made it
// クッパ, a single character from "クッパJ" (2026-12-03 #220: ぱん's
// Bowser Jr. read as Bowser on the select screen, and two of his portraits
// learned as Bowser's). A trailing digit is OCR noise (ルキナ1), not "Jr.".
func koopaJrName(n string) bool {
	rest, ok := strings.CutPrefix(n, "クッパ")
	rest = strings.TrimRight(rest, "0123456789")
	return ok && rest != "" && strings.ContainsAny(string([]rune(rest)[0]), "JjＪｊジ丿")
}

// readRoster reads the select screen from the latest frames that show it
// (newest last): the box count most of them agree on is the player count,
// and each port's name and fighter come from the frames with that count,
// the newest first (people change their minds until the match starts). A
// box half under a cursor is not read on that frame (2026-11-25: けんちゃな
// read as "けん" twice there, and registered). A box under a cursor on every
// one of them is read from uncovered, by port: earlier frames that showed
// it uncovered (a default tag read there is no answer: the name may have
// been chosen since). Runs on the record worker: it may OCR.
//
// want, when not 0, is the match's player count: frames with that many
// boxes are taken whatever most frames show (2026-11-27 00:10: おつき left
// the select screen at its end, three of the four frames kept showed five
// players, and a 4-player match went unrecorded).
func (w *Watcher) readRoster(frames []image.Image, uncovered [][]image.Image, want int) []RosterEntry {
	type seen struct {
		img    image.Image
		boxes  []image.Rectangle
		hidden []bool
	}
	byCount := map[int][]seen{}
	for k := len(frames) - 1; k >= 0; k-- {
		if bx, hid := findNameBoxes(frames[k]); bx != nil {
			byCount[len(bx)] = append(byCount[len(bx)], seen{frames[k], bx, hid})
		}
	}
	if want > 0 && len(byCount[want]) == 0 {
		// no settled frame shows them all: one player's box was the colour
		// menu (「カラー4」) to the end, and only "READY TO FIGHT" showed
		// every box (2026-12-07 23:26: 3 players, 2 boxes on every settled
		// frame, the match not recorded). The frames kept by port have it.
		done := map[image.Image]bool{}
		for _, fs := range uncovered {
			for k := len(fs) - 1; k >= 0; k-- {
				if done[fs[k]] {
					continue
				}
				done[fs[k]] = true
				if bx, hid := findNameBoxes(fs[k]); len(bx) == want {
					byCount[want] = append(byCount[want], seen{fs[k], bx, hid})
				}
			}
		}
	}
	n, most := 0, 0
	for k, v := range byCount {
		if len(v) > most || (len(v) == most && k > n) {
			n, most = k, len(v)
		}
	}
	if len(byCount[want]) > 0 {
		n = want
	}
	if n == 0 {
		return nil
	}
	out := make([]RosterEntry, n)
	shows := make([][]image.Image, n) // what shows of boxes beside a cursor
	for i := 0; i < n; i++ {
		var crops, hiddenCrops, chars []image.Image
		var hashes, texts, portraits []uint64
		var portraitOK []bool
		for _, s := range byCount[n] {
			box := s.boxes[i]
			chars = append(chars, Crop(s.img, fighterCrop(s.img, box)))
			ph, ok := portraitHash(s.img, box)
			portraits, portraitOK = append(portraits, ph), append(portraitOK, ok)
			if c, ok := uncoveredText(s.img, box); ok {
				shows[i] = append(shows[i], c)
			}
			if s.hidden[i] {
				hiddenCrops = append(hiddenCrops, Crop(s.img, nameCrop(box)))
				continue
			}
			crops = append(crops, Crop(s.img, nameCrop(box)))
			hashes = append(hashes, boxHash(s.img, box))
			texts = append(texts, textHash(s.img, box))
		}
		e := RosterEntry{Port: i + 1}
		earlier := false
		if len(crops) == 0 && len(uncovered) == n {
			for k := len(uncovered[i]) - 1; k >= 0; k-- {
				img := uncovered[i][k]
				if bx, hid := findNameBoxes(img); len(bx) == n && !hid[i] {
					crops = append(crops, Crop(img, nameCrop(bx[i])))
					hashes = append(hashes, boxHash(img, bx[i]))
					texts = append(texts, textHash(img, bx[i]))
					earlier = true
				}
			}
		}
		if k := len(crops); k > 0 {
			if crops, hashes, texts = sameTag(crops, hashes, texts); len(crops) < k {
				log.Printf("vision: select screen: P%d's box showed another tag on %d of %d frames: the newest tag is read", i+1, k-len(crops), k)
			}
		}
		switch {
		case len(crops) > 0:
			e.Name, e.CPU = w.rosterName(crops, hashes, texts)
			if earlier && e.CPU {
				e.Name, e.CPU = w.knownNameIn(hiddenCrops), false
			}
		default:
			// under a cursor on every frame (2026-11-25: 6P all through two
			// matches): what shows of it may name a known player, never a
			// new one
			e.Name = w.knownNameIn(hiddenCrops)
		}
		e.hashes, e.texts = hashes, texts
		e.Char = w.rosterFighter(chars, portraits, portraitOK)
		for k, ok := range portraitOK {
			if ok {
				e.portraits = append(e.portraits, portraits[k])
			}
		}
		out[i] = e
	}
	// a box left unnamed with a cursor over it: what shows beside the hand
	// names it, among the people not seated elsewhere (see uncoveredText)
	for i := range out {
		if out[i].Name != "" || out[i].CPU || len(shows[i]) == 0 {
			continue
		}
		var taken []string
		for k := range out {
			if k != i && !out[k].CPU {
				taken = append(taken, out[k].Name)
			}
		}
		if name := w.coveredNameIn(shows[i], taken); name != "" {
			log.Printf("vision: select screen: P%d's box is under a cursor: %s, from what shows of it", i+1, name)
			out[i].Name = name
		}
	}
	return out
}

// rosterName resolves a name box (crops newest first, with their box and
// text hashes): a learned text first, then a learned box, else OCR (a
// known player, a default tag, or a new player when two readings agree).
// A box match the text contradicts (the label's learned texts all far from
// this one) is not taken: that is how 「あ」 became いけす. A text two
// people's learned texts are both near decides nothing (2026-12-01: a
// text of りょっぴ's learned as おつき, 1 bit from his box against 4 from
// his own, named him おつき all night). A text only near its label (more
// than textSure bits) is asked of OCR first: when OCR reads another known
// player there, the text decides nothing (2026-12-02 23:33: けんちゃな's
// text, before any of his own was learned, lay 7 bits from おつき's and
// within 10 of three more people's, and he was recorded as おつき; OCR,
// which reads his tag, was never asked). A tag OCR cannot read (「あ」)
// is still known by its text. Whatever resolves the box, its texts are
// learned under the answer.
func (w *Watcher) rosterName(crops []image.Image, hashes, texts []uint64) (name string, cpu bool) {
	answer := func(lbl string) (string, bool) {
		for _, t := range texts {
			w.learnText(lbl, t)
		}
		if strings.HasPrefix(lbl, "#") {
			return "", true
		}
		return lbl, false
	}
	ocrName, ocrDone := "", false
texts:
	for _, t := range texts {
		lbl, d, ok := w.det.classifyUnique(KindRosterText, t, textThreshold)
		if !ok {
			continue
		}
		if d > textSure {
			if !ocrDone {
				ocrName, ocrDone = w.knownNameIn(crops), true
			}
			if ocrName != "" && ocrName != lbl {
				log.Printf("vision: select screen: the box's text is near %s's (%d bits), OCR reads %s: not taken", lbl, d, ocrName)
				break texts
			}
		}
		return answer(lbl)
	}
	for _, h := range hashes {
		if lbl, _, ok := w.det.classify(KindRosterName, h, w.cfg.NameThreshold); ok && !w.textDenies(lbl, texts) {
			return answer(lbl)
		}
	}
	name, created, placeholder := w.readTagAs(KindRosterName, crops, hashes, 2)
	if created {
		log.Printf("vision: select screen: new player %q", name)
	}
	switch {
	case placeholder:
		return answer(PlaceholderLabel)
	case name != "":
		return answer(name)
	}
	return "", false
}

// sameTag keeps, of one seat's frames (newest first), the ones whose box
// shows the tag the newest shows, going by the text hashes: a seat changes
// hands, or its player picks another name from the list, while the select
// screen is up, and the earlier frames then show someone else's tag. Read
// together, the first frame OCR could read named the seat, and every
// frame's text was learned under that name (2026-12-15 18:43: one frame of
// あへ・っく's tag in the seat たいし took, and that text was たいし's too
// from then on; 23:10: 「あ」's and ぱん's texts learned as はま). Frames
// with no text found go too; with none found on any frame they all stay.
func sameTag(crops []image.Image, hashes, texts []uint64) ([]image.Image, []uint64, []uint64) {
	ref := uint64(0)
	for _, t := range texts {
		if t != 0 {
			ref = t
			break
		}
	}
	if ref == 0 || len(crops) != len(texts) || len(hashes) != len(texts) {
		return crops, hashes, texts
	}
	var c []image.Image
	var h, x []uint64
	for k, t := range texts {
		if t != 0 && Hamming(t, ref) <= textThreshold {
			c, h, x = append(c, crops[k]), append(h, hashes[k]), append(x, t)
		}
	}
	return c, h, x
}

// learnText remembers a box's text hash under a label unless that label
// has it already (a text of its own within the threshold), or it is
// another label's: one text is one person's. Until 2026-12-17 the nearest
// template alone was asked, so a text two people had was stored again at
// every match (たいし's 29 times), and nothing stopped the second name: a
// box hash's guess put たいし's text under はるか and かねこ (12-04), and
// such a text names nobody (see rosterName). The first name stays until
// the results screen and OCR overrule it (checkRoster) or `vision drop`.
// A default tag's text stands in nobody's way: a person's learned beside
// it is what takes it out (uncontestedPlaceholders).
func (w *Watcher) learnText(label string, t uint64) {
	if t == 0 {
		return
	}
	other, otherDist := "", 65
	w.det.mu.RLock()
	for _, tp := range w.det.templates[KindRosterText] {
		d := Hamming(tp.Hash, t)
		switch {
		case tp.Label == label && d <= textThreshold:
			w.det.mu.RUnlock()
			return
		case tp.Label != label && !strings.HasPrefix(tp.Label, "#") && d < otherDist:
			other, otherDist = tp.Label, d
		}
	}
	w.det.mu.RUnlock()
	if otherDist <= textSure {
		log.Printf("vision: select screen: a box read as %s shows a text of %s's (%d bits): not learned as %s's", label, other, otherDist, label)
		return
	}
	w.learn(KindRosterText, label, t)
}

// textDenies reports whether the boxes' texts rule out label: the label
// has learned texts and every text read here is far from all of them.
func (w *Watcher) textDenies(label string, texts []uint64) bool {
	near, known, read := false, false, false
	w.det.mu.RLock()
	defer w.det.mu.RUnlock()
	for _, t := range texts {
		if t == 0 {
			continue
		}
		read = true
		for _, tp := range w.det.templates[KindRosterText] {
			if tp.Label != label {
				continue
			}
			known = true
			if Hamming(tp.Hash, t) <= 2*textThreshold {
				near = true
			}
		}
	}
	return read && known && !near
}

// rosterFighter is the fighter in one select box, its frames newest first
// (crops: the fighter's name; portraits and ok: the portrait's hash, and
// whether it shows a fighter at all). A learned portrait answers first, on
// the newest frame that has one (people change their minds until the match
// starts). Else OCR of the name: the newest reading, provided another frame
// reads the same (one frame alone put はるか on Ness, three ports to the
// left, on 2026-11-25; a fighter left unread is better than a wrong one),
// and the portraits on the frames that read it are learned as that
// fighter's.
func (w *Watcher) rosterFighter(crops []image.Image, portraits []uint64, ok []bool) string {
	for k := range portraits {
		if ok[k] {
			if key, hit := w.det.classifyPortrait(portraits[k]); hit {
				return key
			}
		}
	}
	if w.ocr == nil {
		return ""
	}
	// a bare クッパ asks the other variants too: クッパJr.'s "Jr." is lost
	// on some of them (see koopaJrName); and a Bowser Jr. read on any frame
	// makes the Bowsers of the others his (Bowser's box never says Jr.)
	reads := make([]string, len(crops))
	for i, c := range crops {
		for _, v := range ocr.Variants(c) {
			k := resolveFighter(w.recognize(v))
			if k == "" {
				continue
			}
			if reads[i] == "" || k == "bowser_jr" {
				reads[i] = k
			}
			if k != "bowser" {
				break
			}
		}
	}
	if slices.Contains(reads, "bowser_jr") {
		for i, k := range reads {
			if k == "bowser" {
				reads[i] = "bowser_jr"
			}
		}
	}
	for i, k := range reads {
		if k == "" || !slices.Contains(reads[i+1:], k) {
			continue
		}
		for j, r := range reads {
			if r == k && j < len(portraits) && ok[j] {
				w.learn(KindRosterChar, k, portraits[j])
			}
		}
		return k
	}
	return ""
}

// learnPortraits remembers a select box's portrait as the fighter the
// results screen showed for that port, when the portrait held still on
// every frame read (a fighter picked at the last moment shows another on
// the earlier ones) and is not already known as that fighter.
func (w *Watcher) learnPortraits(e RosterEntry, char string) {
	if char == "" || len(e.portraits) < 2 || (e.Char != "" && e.Char != char) {
		// a select screen read as another fighter: what it showed was
		// not the last pick (2026-11-26 #39: two Dededes read as Ryu and
		// Donkey Kong there)
		return
	}
	for _, h := range e.portraits[1:] {
		if Hamming(h, e.portraits[0]) > portraitThreshold {
			return
		}
	}
	if _, hit := w.det.classifyPortrait(e.portraits[0]); hit {
		return // known already (as this fighter: e.Char said so)
	}
	w.learn(KindRosterChar, char, e.portraits[0])
}

// rosterSamples is how many select-screen frames are kept for the roster,
// and rosterGap how far apart: the last moments before the match, when the
// cursors have moved off the boxes.
const (
	rosterSamples = 4
	rosterGap     = 700 * time.Millisecond
	// a select screen seen again after this long is a new one
	rosterNew = 20 * time.Second
	// the select screen is looked for this often (the check is cheap but
	// not free)
	rosterCheck = 250 * time.Millisecond
	// rosterSettle: the select screen's last second is the way into the
	// match ("READY TO FIGHT", then the flash); its frames are left out when
	// there are earlier ones (2026-11-26: a 6-player match read again from
	// the 1 fps ring named all six; live, from its last frames, three)
	rosterSettle = time.Second
	// frames kept: the samples, and the ones the settling leaves out
	rosterKeep = rosterSamples + 2
	// rosterSeen is how many frames showing each name box uncovered are
	// kept (two readings must agree to register a newcomer)
	rosterSeen = 2
)

// selFrame is one select-screen frame and when it was seen.
type selFrame struct {
	img image.Image
	at  time.Time
}

// noteSelect keeps the latest frames of the character select screen, and
// by port the latest that showed its name box uncovered. Capture goroutine
// only.
func (w *Watcher) noteSelect(img image.Image, now time.Time) {
	if now.Sub(w.selCheck) < rosterCheck {
		return
	}
	w.selCheck = now
	if !IsCharacterSelect(img) {
		return
	}
	if now.Sub(w.selAt) > rosterNew {
		w.selFrames, w.selSeen = nil, nil
		w.selBoxes, w.selList = nil, nil
	}
	w.selAt, w.selSlept, w.selArea = now, 0, img.Bounds()
	w.noteNameLists(img, now)
	if len(w.selFrames) > 0 && now.Sub(w.selAdded) < rosterGap {
		w.selFrames[len(w.selFrames)-1] = selFrame{img, now} // the newest stays the newest
		return
	}
	w.selFrames = append(w.selFrames, selFrame{img, now})
	if len(w.selFrames) > rosterKeep {
		w.selFrames = w.selFrames[1:]
	}
	w.selAdded = now
	if bx, hid := findNameBoxes(img); bx != nil {
		if len(bx) != len(w.selSeen) {
			w.selSeen = make([][]selFrame, len(bx)) // people came or went
		}
		for i := range bx {
			if !hid[i] {
				w.selSeen[i] = append(w.selSeen[i], selFrame{img, now})
				if len(w.selSeen[i]) > rosterSeen+2 {
					w.selSeen[i] = w.selSeen[i][1:]
				}
			}
		}
	}
}

// noteNameLists notes, by port, when a name list was open over its box (the
// boxes placed from the latest frame without one: the list hides the box it
// is opened on, and that frame finds one box fewer).
func (w *Watcher) noteNameLists(img image.Image, now time.Time) {
	open := false
	for i, box := range w.selBoxes {
		if nameListOver(img, (box.Min.X+box.Max.X)/2) {
			open = true
			if len(w.selList) != len(w.selBoxes) {
				w.selList = make([]time.Time, len(w.selBoxes))
			}
			w.selList[i] = now
		}
	}
	if open {
		return
	}
	if bx, _ := findNameBoxes(img); bx != nil {
		if len(bx) != len(w.selBoxes) {
			w.selList = nil // people came or went
		}
		w.selBoxes = bx
	}
}

// nameListOver tells whether a name list is open over column cx of the
// select screen: the menu a player opens on their name box to pick another
// name, a column of pale grey rows, one per name, over the portrait. Rows
// pale across the column are counted in runs; the list made 9 of them
// (2026-11-29 21:08:01), and no portrait, box or cursor that evening one
// more than 1 (a silver Samus, a white Mewtwo and the colour menu among
// them).
func nameListOver(img image.Image, cx int) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	half := w * 3 / 100
	if cx-half < b.Min.X || cx+half >= b.Max.X {
		return false
	}
	runs, in := 0, false
	for y := b.Min.Y + h*58/100; y < b.Min.Y+h*86/100; y += max(1, h/500) {
		n, pale := 0, 0
		for x := cx - half; x <= cx+half; x += max(1, w/450) {
			n++
			r, g, bl := rgbAt(img, x, y)
			lo, hi := min(r, g, bl), max(r, g, bl)
			if lo > 200 && hi-lo < 25 {
				pale++
			}
		}
		row := pale*100 >= n*85
		if row && !in {
			runs++
		}
		in = row
	}
	return runs >= 4
}

// selectShot is the select screen kept for one match: its latest settled
// frames (oldest first) and, by port, the latest settled frames that showed
// that port's name box uncovered. listed tells the ports whose name list
// was opened, and fresh holds, for those, the frames seen after it closed,
// the settling second included (the name was picked at the last moment).
type selectShot struct {
	frames    []image.Image
	uncovered [][]image.Image
	listed    []bool
	fresh     [][]image.Image
	hud       map[int][]hudLook // the match's HUD name labels by player count (see hudname.go)
}

// rosterMaxAge is how long before the results the select screen may have
// been seen to count for this match: a long stock match plus the screens
// around it. Time the Switch spent asleep in between does not count, nor
// time the capture showed another machine (see noteAway).
const rosterMaxAge = 20 * time.Minute

// noteAway counts the time the capture shows another machine's picture as
// time away from the select screen, like the time asleep: the console's
// picture sits inside a black border (see area.go) and this one fills the
// frame. now is a frame that is not No Signal. The time between two such
// frames counts whole (the capture pauses on a still desktop). A console
// set to fill the frame is never away: everything counts, as before.
// (2026-12-16: a team battle's select screen at 18:00, the Switch asleep on
// its victory screen at 18:04, the input on someone's Mac for two hours of
// the three until the 21:17 wake; the ready page was then read with the
// select screen thrown away as too old.) Capture goroutine only.
func (w *Watcher) noteAway(now time.Time) {
	bordered := !w.selArea.Empty() && w.selArea != w.area.size
	if w.selAt.IsZero() || !bordered || !w.area.whole {
		w.awayAt = time.Time{}
		return
	}
	if !w.awayAt.IsZero() {
		w.selSlept += now.Sub(w.awayAt)
	}
	w.awayAt = now
}

// selectFrames is a copy of the select screen kept when it was seen before
// start and recently enough to be this match's, else nil. Capture
// goroutine only.
func (w *Watcher) selectFrames(start time.Time) *selectShot {
	if len(w.selFrames) == 0 || w.selAt.After(start) || start.Sub(w.selAt)-w.selSlept > rosterMaxAge {
		return nil
	}
	cut := w.selAt.Add(-rosterSettle)
	settled := func(fs []selFrame, keep int) []image.Image {
		var out []image.Image
		for _, f := range fs {
			if !f.at.After(cut) {
				out = append(out, f.img)
			}
		}
		if len(out) == 0 { // a select screen this short: all of it
			for _, f := range fs {
				out = append(out, f.img)
			}
		}
		if len(out) > keep {
			out = out[len(out)-keep:]
		}
		return out
	}
	s := &selectShot{frames: settled(w.selFrames, rosterSamples), hud: w.hudLooksAfter(w.selAt, start)}
	for _, f := range w.selSeen {
		s.uncovered = append(s.uncovered, settled(f, rosterSeen))
	}
	if len(w.selList) == len(w.selBoxes) {
		for _, t := range w.selList {
			var fresh []image.Image
			if !t.IsZero() {
				for _, f := range w.selFrames {
					if f.at.After(t) {
						fresh = append(fresh, f.img)
					}
				}
			}
			s.listed = append(s.listed, !t.IsZero())
			s.fresh = append(s.fresh, fresh)
		}
	}
	return s
}

// rereadListed names again the ports whose name list was opened on the
// select screen, from the frames after it closed only: the name their box
// showed before is the one being changed (2026-11-29 21:08: 5P picked
// やくしんじ instead of みね one second before the match, the frames read
// were older, and みね was recorded in his place). A box under a cursor
// there names a known player at most, and nothing named leaves the port
// unnamed: a match not recorded rather than recorded for someone else.
func (w *Watcher) rereadListed(roster []RosterEntry, s *selectShot) {
	if len(s.listed) != len(roster) {
		return
	}
	for i, listed := range s.listed {
		if !listed {
			continue
		}
		var crops, hidden []image.Image
		var hashes, texts []uint64
		for k := len(s.fresh[i]) - 1; k >= 0; k-- {
			img := s.fresh[i][k]
			bx, hid := findNameBoxes(img)
			if len(bx) != len(roster) || nameListOver(img, (bx[i].Min.X+bx[i].Max.X)/2) {
				continue
			}
			if hid[i] {
				hidden = append(hidden, Crop(img, nameCrop(bx[i])))
				continue
			}
			crops = append(crops, Crop(img, nameCrop(bx[i])))
			hashes = append(hashes, boxHash(img, bx[i]))
			texts = append(texts, textHash(img, bx[i]))
		}
		name, cpu := "", false
		if len(crops) > 0 {
			crops, hashes, texts = sameTag(crops, hashes, texts)
			name, cpu = w.rosterName(crops, hashes, texts)
		} else {
			name = w.knownNameIn(hidden)
		}
		if name != roster[i].Name || cpu != roster[i].CPU {
			log.Printf("vision: P%d picked a name from the list on the select screen: %q, not %q", i+1, name, roster[i].Name)
		}
		roster[i].Name, roster[i].CPU = name, cpu
	}
}

// keepSelect saves the select screen a roster was read from into the
// burst's folder when it left someone unnamed, to see why later.
func (w *Watcher) keepSelect(dir string, s *selectShot) {
	if dir == "" || s == nil {
		return
	}
	sub := filepath.Join(dir, "select")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return
	}
	for k, img := range s.frames {
		_ = writeJPEG(filepath.Join(sub, fmt.Sprintf("%02d.jpg", k+1)), img, 85)
	}
	for i, fs := range s.uncovered {
		for k, img := range fs {
			_ = writeJPEG(filepath.Join(sub, fmt.Sprintf("p%d-%d.jpg", i+1, k+1)), img, 85)
		}
	}
}

// ReadRoster reads the select screen in frames (the `vision roster` command).
func (w *Watcher) ReadRoster(frames []image.Image) []RosterEntry {
	return w.readRoster(frames, nil, 0)
}

// SetClock replaces the watcher's clock (`vision simulate` replays saved
// frames at their own times).
func (w *Watcher) SetClock(now func() time.Time) { w.now = now }

// knownNameIn reads name boxes partly hidden under a cursor: a reading
// that is a known player's name, or the start (two characters or more) of
// exactly one known player's name, names them; nothing else counts.
func (w *Watcher) knownNameIn(crops []image.Image) string {
	if w.ocr == nil {
		return ""
	}
	players, _ := w.core.Players()
	names := make([]string, 0, len(players))
	for _, p := range players {
		names = append(names, p.Name)
	}
	for _, c := range crops {
		for _, v := range ocr.Variants(c) {
			text := ocr.NormalizeName(w.recognize(v))
			if text == "" || ocr.IsPlaceholder(text) {
				continue
			}
			if m := ocr.MatchName(text, names); m != "" {
				return m
			}
			if m := uniquePrefix(text, names); m != "" {
				return m
			}
		}
	}
	return ""
}

// uniquePrefix is the one name starting with text (two characters or
// more, kana folded), "" when none or several do.
func uniquePrefix(text string, names []string) string {
	t := ocr.FoldKana(ocr.NormalizeName(text))
	if len([]rune(t)) < 2 {
		return ""
	}
	found := ""
	for _, n := range names {
		if strings.HasPrefix(ocr.FoldKana(ocr.NormalizeName(n)), t) {
			if found != "" {
				return ""
			}
			found = n
		}
	}
	return found
}

// boxHash hashes a name box's inside. The box is pale with dark text, so
// the results tags' white-text hash sees next to nothing in it; the
// gradient hash sees the text whatever its colour.
func boxHash(img image.Image, box image.Rectangle) uint64 { return DHash(img, nameCrop(box)) }

// tagTextBox is the bounding box of the dark text inside a name box, in
// frame coordinates (see maskBox); ok is false when too little shows.
func tagTextBox(img image.Image, box image.Rectangle) (image.Rectangle, bool) {
	r := nameCrop(box).Intersect(img.Bounds())
	if r.Empty() {
		return r, false
	}
	w, h := r.Dx(), r.Dy()
	mask := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			mask[y*w+x] = luma(img, r.Min.X+x, r.Min.Y+y) < tagTextLuma
		}
	}
	tb, ok := maskBox(mask, w, h)
	if ok && tb.Min.X <= 1 && tb.Max.X >= w-1 {
		// dark from edge to edge: a cursor's outline over the box, not a
		// name, which sits centred with fill on both sides
		return image.Rectangle{}, false
	}
	return tb.Add(r.Min), ok
}

// tagTextLuma: darker than this is the tag's text (the box is pale, 165+).
const tagTextLuma = 110

// textHash hashes a name box by its text alone: an 8x8 grid over the
// text's own bounding box, a cell set when more of it is ink than the
// text's average. 0 when no text is found.
func textHash(img image.Image, box image.Rectangle) uint64 {
	tb, ok := tagTextBox(img, box)
	if !ok {
		return 0
	}
	var ink [64]float64
	var total float64
	cw, ch := float64(tb.Dx())/8, float64(tb.Dy())/8
	for gy := 0; gy < 8; gy++ {
		for gx := 0; gx < 8; gx++ {
			x0, x1 := tb.Min.X+int(float64(gx)*cw), tb.Min.X+int(float64(gx+1)*cw)
			y0, y1 := tb.Min.Y+int(float64(gy)*ch), tb.Min.Y+int(float64(gy+1)*ch)
			x1, y1 = max(x1, x0+1), max(y1, y0+1)
			n, on := 0, 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					if luma(img, x, y) < tagTextLuma {
						on++
					}
					n++
				}
			}
			ink[gy*8+gx] = float64(on) / float64(n)
			total += ink[gy*8+gx]
		}
	}
	mean := total / 64
	var h uint64
	for _, v := range ink {
		h <<= 1
		if v > mean {
			h |= 1
		}
	}
	return h
}
