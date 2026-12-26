package vision

import (
	"fmt"
	"image"
	"image/draw"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// The in-match HUD names every player too: their name tag in white on the
// dark bar under the coloured underline, the same for everyone wherever a
// cursor sat on the select screen. A box under a cursor on every select
// frame left a port unnamed and the match unrecorded (superpc-139: 12-06
// 21:55, 12-08 22:40, 12-12 17:19, 12-15 19:09); the HUD of the match
// showed every one of those names whole.

// hudNameRegion is where the i-th of n players' name text is looked for, in
// frame pixels: under the underline, from past the portrait's slanted edge
// to the label's end. Measured on the testdata frames of 2 to 8 players:
// the text is centred about 70 px (five or more players) or 90 px (fewer)
// left of the underline's end and 12 or 18 px high.
func hudNameRegion(b image.Rectangle, n, i int) image.Rectangle {
	ends := hudEnds(n)
	if i < 0 || i >= len(ends) {
		return image.Rectangle{}
	}
	sx, sy := float64(b.Dx())/hudW, float64(b.Dy())/hudH
	e, uy := ends[i], hudUnderlineY(n)
	x0, y0, y1 := e-150, uy+4, uy+22
	if n < 5 {
		x0, y0, y1 = e-178, uy+4, uy+30
	}
	r := image.Rect(b.Min.X+int(x0*sx), b.Min.Y+int(y0*sy), b.Min.X+int((e-6)*sx), b.Min.Y+int(y1*sy))
	return r.Intersect(b)
}

// hudInk is the name text's white: bright and grey (the bar under it is
// dark, a portrait or stage showing through it is darkened or coloured).
func hudInk(img image.Image, x, y int) bool {
	r, g, b := rgbAt(img, x, y)
	lo, hi := min(r, g, b), max(r, g, b)
	return lo > 175 && int(hi)-int(lo) < 50
}

// hudNameBox is the bounding box of the name text in the i-th of n
// players' label; ok is false when too little shows or it runs into the
// region's edge (a fighter or an item in front of the label, the portrait
// of a pale fighter).
func hudNameBox(img image.Image, n, i int) (image.Rectangle, bool) {
	r := hudNameRegion(img.Bounds(), n, i)
	if r.Dx() < 20 || r.Dy() < 8 {
		return image.Rectangle{}, false
	}
	w, h := r.Dx(), r.Dy()
	mask := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			mask[y*w+x] = hudInk(img, r.Min.X+x, r.Min.Y+y)
		}
	}
	tb, ok := maskBox(mask, w, h)
	if !ok || tb.Min.X <= 1 || tb.Max.X >= w-1 || tb.Dy() < h/3 {
		return image.Rectangle{}, false
	}
	return tb.Add(r.Min), true
}

// hudNameHash hashes the i-th of n players' name text over its own bounding
// box: a 16x4 grid (the text is four times as wide as high, 11 px high with
// five or more players), a cell set when it is brighter than the text's
// average, by the darker channel's level, not a cut (the glyphs' edges land
// on other pixels at each label's position). 0 when no text is found.
// Measured on the testdata HUD frames of 2, 6, 7 and 8 players: one
// person's text 0-12 bits apart across player counts, different people's
// 18 or more (an 8x8 grid of cut pixels: up to 21, and 18 too).
func hudNameHash(img image.Image, n, i int) uint64 {
	tb, ok := hudNameBox(img, n, i)
	if !ok {
		return 0
	}
	const gw, gh = 16, 4
	var cells [gw * gh]float64
	var total float64
	cw, ch := float64(tb.Dx())/gw, float64(tb.Dy())/gh
	for gy := 0; gy < gh; gy++ {
		for gx := 0; gx < gw; gx++ {
			x0, x1 := tb.Min.X+int(float64(gx)*cw), tb.Min.X+int(float64(gx+1)*cw)
			y0, y1 := tb.Min.Y+int(float64(gy)*ch), tb.Min.Y+int(float64(gy+1)*ch)
			x1, y1 = max(x1, x0+1), max(y1, y0+1)
			var on float64
			k := 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, b := rgbAt(img, x, y)
					on += min(1, max(0, (float64(min(r, g, b))-100)/120))
					k++
				}
			}
			cells[gy*gw+gx] = on / float64(k)
			total += cells[gy*gw+gx]
		}
	}
	mean := total / (gw * gh)
	var h uint64
	for _, v := range cells {
		h <<= 1
		if v > mean {
			h |= 1
		}
	}
	return h
}

// hudNameCrop is a copy of the i-th of n players' name text with a margin,
// for OCR; nil when no text is found.
func hudNameCrop(img image.Image, n, i int) image.Image {
	tb, ok := hudNameBox(img, n, i)
	if !ok {
		return nil
	}
	m := max(4, tb.Dy()/2)
	r := tb.Inset(-m).Intersect(img.Bounds())
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

// KindHUDName is the template kind of the HUD's name texts (hudNameHash),
// learned from every match recorded with all its people named.
const KindHUDName = "hud-name"

// One person's text hashes 0-12 bits from itself across player counts and
// ports, different people's 18 or more apart (see hudNameHash); within one
// match the looks at one port mostly agree within 3 (a fighter or an item
// in front of the label moves a few by 13 or more). Every person collects
// a template per place their label has stood, so the threshold need not
// span player counts.
const (
	hudNameThreshold = 7  // a template this near names the text
	hudNameMargin    = 8  // and the nearest other person's is this much farther
	hudNameAgree     = 3  // looks this near each other show the same text
	hudNameMinLooks  = 3  // a port's text needs this many agreeing looks
	hudNameKeep      = 40 // looks kept per player count (one a second)
)

// hudLook is one look at the HUD's name labels for n players: their text
// hashes left to right (0 where none showed) and crops of the text for OCR.
type hudLook struct {
	at     time.Time
	hashes []uint64
	crops  []image.Image
}

// noteHUDNames keeps the name labels of every player count whose HUD img
// shows (capture goroutine only; called once a second by noteHUD).
func (w *Watcher) noteHUDNames(img image.Image, now time.Time) {
	for n := 2; n <= 8; n++ {
		if !hudShown(img, n) {
			continue
		}
		l := hudLook{at: now, hashes: make([]uint64, n), crops: make([]image.Image, n)}
		for i := 0; i < n; i++ {
			if l.hashes[i] = hudNameHash(img, n, i); l.hashes[i] != 0 {
				l.crops[i] = hudNameCrop(img, n, i)
			}
		}
		if w.hudLooks == nil {
			w.hudLooks = map[int][]hudLook{}
		}
		ls := append(w.hudLooks[n], l)
		if len(ls) > hudNameKeep {
			ls = ls[len(ls)-hudNameKeep:]
		}
		w.hudLooks[n] = ls
	}
}

// hudLooksAfter is a copy of the looks taken after the select screen at
// sel and before start, by player count (capture goroutine only).
func (w *Watcher) hudLooksAfter(sel, start time.Time) map[int][]hudLook {
	out := map[int][]hudLook{}
	for n, ls := range w.hudLooks {
		for _, l := range ls {
			if l.at.After(sel) && l.at.Before(start) {
				out[n] = append(out[n], l)
			}
		}
	}
	return out
}

// hudConsensus is the i-th player's text as most looks show it: the hash
// the most looks lie within hudNameAgree of, how many do, and their crops.
func hudConsensus(looks []hudLook, i int) (h uint64, support int, crops []image.Image) {
	for _, a := range looks {
		if i >= len(a.hashes) || a.hashes[i] == 0 {
			continue
		}
		k := 0
		for _, b := range looks {
			if i < len(b.hashes) && b.hashes[i] != 0 && Hamming(a.hashes[i], b.hashes[i]) <= hudNameAgree {
				k++
			}
		}
		if k > support {
			h, support = a.hashes[i], k
		}
	}
	if support == 0 {
		return 0, 0, nil
	}
	for _, l := range looks {
		if i < len(l.hashes) && l.hashes[i] != 0 && Hamming(l.hashes[i], h) <= hudNameAgree && l.crops[i] != nil {
			crops = append(crops, l.crops[i])
		}
	}
	return h, support, crops
}

// hudTemplateName is the person a HUD text hash is theirs: the nearest
// template within hudNameThreshold, every other person's hudNameMargin
// farther; "" when none or unsure.
func (d *Detector) hudTemplateName(h uint64) string {
	best, bestDist, second := "", 65, 65
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.templates[KindHUDName] {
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
	if best == "" || bestDist > hudNameThreshold || second-bestDist < hudNameMargin {
		return ""
	}
	return best
}

// hudNearOther is another person than name with a HUD text template within
// hudNameThreshold+hudNameMargin of h ("" when none): learning h for name
// would leave the two unsure.
func (d *Detector) hudNearOther(h uint64, name string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.templates[KindHUDName] {
		if t.Label != name && Hamming(t.Hash, h) < hudNameThreshold+hudNameMargin {
			return t.Label
		}
	}
	return ""
}

// hudOCRName reads a HUD text's crops and names the known player among
// names it reads as: at once when a reading is their name exactly (kana
// folded), else when two crops read as them and none as anyone else.
func (w *Watcher) hudOCRName(crops []image.Image, names []string) string {
	if w.ocr == nil || len(crops) == 0 || len(names) == 0 {
		return ""
	}
	if len(crops) > 4 {
		crops = crops[len(crops)-4:]
	}
	votes := map[string]int{}
	for _, c := range crops {
		for _, v := range ocr.Variants(c) {
			text := ocr.NormalizeName(w.recognize(v))
			if text == "" || ocr.IsPlaceholder(text) {
				continue
			}
			for _, n := range names {
				if ocr.FoldKana(ocr.NormalizeName(n)) == ocr.FoldKana(text) {
					return n
				}
			}
			if m := ocr.MatchName(text, names); m != "" {
				votes[m]++
				break // one vote a crop
			}
			log.Printf("vision: HUD name reads %q: no one known", text)
		}
	}
	if len(votes) != 1 {
		return ""
	}
	for n, k := range votes {
		if k >= 2 {
			return n
		}
	}
	return ""
}

// nameFromHUD names the roster's ports the select screen left unnamed (not
// CPUs) from the name labels on the HUD of the match: a learned text first,
// else OCR of it, and only someone not seated elsewhere. Ports it names
// are learned. Named ports whose HUD text is someone else's are logged
// (no change: the select screen and the results tags decide them).
func (w *Watcher) nameFromHUD(roster []RosterEntry, looks []hudLook) {
	if len(looks) == 0 {
		return
	}
	var taken []string
	for _, e := range roster {
		if e.Name != "" {
			taken = append(taken, e.Name)
		}
	}
	for i := range roster {
		e := &roster[i]
		if e.CPU {
			continue
		}
		h, support, crops := hudConsensus(looks, i)
		if support < hudNameMinLooks {
			if e.Name == "" {
				log.Printf("vision: P%d unnamed on the select screen; its HUD name showed on %d of %d looks: not read", e.Port, support, len(looks))
			}
			continue
		}
		if e.Name != "" {
			if t := w.det.hudTemplateName(h); t != "" && t != e.Name {
				log.Printf("vision: P%d %s on the select screen, its HUD name is %s's", e.Port, e.Name, t)
			}
			continue
		}
		name, how := w.det.hudTemplateName(h), "learned"
		if name == "" {
			players, _ := w.core.Players()
			var names []string
			for _, p := range players {
				if p.Name != core.CPUName && !slices.Contains(taken, p.Name) {
					names = append(names, p.Name)
				}
			}
			name, how = w.hudOCRName(crops, names), "OCR"
		}
		if name == "" || slices.Contains(taken, name) {
			log.Printf("vision: P%d unnamed on the select screen, and its HUD name (%016x, %d looks) names no one free", e.Port, h, support)
			continue
		}
		e.Name = name
		taken = append(taken, name)
		if how == "OCR" {
			w.learn(KindHUDName, name, h)
		}
		log.Printf("vision: P%d unnamed on the select screen: %s from the match's HUD (%s, %d looks)", e.Port, name, how, support)
	}
}

// learnHUDNames learns the HUD text of every person in a recorded match,
// left to right as the entries are (one per port, in port order).
func (w *Watcher) learnHUDNames(in core.MatchInput, looks []hudLook) {
	var learned []string
	for i, e := range in.Entries {
		if e.CPU || e.Player == "" || e.Player == core.CPUName {
			continue
		}
		h, support, _ := hudConsensus(looks, i)
		if support < hudNameMinLooks {
			continue
		}
		if t := w.det.hudTemplateName(h); t == e.Player {
			continue // known already
		} else if o := w.det.hudNearOther(h, e.Player); o != "" {
			log.Printf("vision: P%d %s's HUD name is near %s's learned one: not learned", e.Port, e.Player, o)
			continue
		}
		w.learn(KindHUDName, e.Player, h)
		learned = append(learned, fmt.Sprintf("P%d %s", e.Port, e.Player))
	}
	if len(learned) > 0 {
		log.Printf("vision: HUD names learned: %s", strings.Join(learned, ", "))
	}
}
