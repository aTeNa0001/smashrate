package vision

import (
	"fmt"
	"image"
	"log"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/aTeNa0001/smashrate/internal/characters"
	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// One appearance of the results screen goes through up to three pages, all
// with the same panel per player in the same column:
//
//   - results: the stat rows 全滅/撃墜/落下/自滅 and the placement numeral
//     on each panel. Names, characters and placements can all be read.
//   - detail: the next page (落とした数/落とされた数/与えたダメージ...). The
//     headers (caption, badge, name tag) are the same, the numerals are
//     gone: names and characters can be read, placements cannot.
//   - ready: a panel whose player pressed OK flips to "READY FOR THE NEXT
//     BATTLE" with only its placement numeral left at the top. Placements
//     can be read, names and characters cannot.
//
// A skipped screen may show the results page for a few frames only; the
// appearance is the union of every page seen, merged per column (see
// mergeBurst), so names can come from one page and placements from another.
const (
	PageResults = "results"
	PageDetail  = "detail"
	PageReady   = "ready"
)

// Pages lists the page kinds, in the order they are tried.
var Pages = []string{PageResults, PageDetail, PageReady}

// pageLabel is the template label of a layout's page ("results:4",
// "detail:4:team", ...).
func pageLabel(layout config.Layout, page string) string {
	return strings.Replace(layout.ScreenLabel(), PageResults, page, 1)
}

// pageRegions are the two regions hashed to recognise a page: the first
// panel's text and the same band across the whole frame. The results and
// detail pages are told by their stat-row labels (same place, different
// words); the ready page by the READY FOR THE NEXT BATTLE plates, which
// sit higher. A blank frame hashes to zero in every region, which is far
// from any of these, so a black screen is never taken for a page.
func pageRegions(layout config.Layout, page string) (screen, band config.Region) {
	if page != PageReady {
		return layout.Screen, layout.Band
	}
	panelW := layout.Screen.W / 0.3 // the stat-label region is 30% of the first panel
	return config.Region{X: layout.Screen.X, Y: 0.36, W: panelW, H: 0.22},
		config.Region{X: 0, Y: 0.36, W: 1, H: 0.22}
}

// pageHashes hashes the two regions of a page.
func pageHashes(img image.Image, layout config.Layout, page string) (panel, band uint64) {
	b := img.Bounds()
	s, bd := pageRegions(layout, page)
	return WhiteHash(img, Rect(b, s), 8, 8), WhiteHash(img, Rect(b, bd), 32, 2)
}

// readyRankRegion is where slot's numeral sits on the ready page: at the
// top of the column. On the wide panels (2-4 players) that is where it
// always is; on the narrow ones it moves up from the portrait.
func readyRankRegion(slot config.Slot) config.Region {
	if slot.Rank.Y < 0.1 {
		return slot.Rank
	}
	c := slot.Char // spans the panel's width
	return config.Region{X: c.X + c.W*0.35, Y: 0, W: c.W * 0.65, H: 0.22}
}

// screenPage reports which page of layout's results screen img is, if any:
// both the first panel's text and the full-width band must match a
// template learned for that page of this layout.
//
// It runs for every layout on every frame, so the hashes are taken through
// memo (one frame's hashes by region: the results and detail pages hash the
// same regions, and every layout's ready page the same band), and the band
// only once the panel has matched (2026-11-27: these hashes were half of
// the capture loop's time, almost all of it on frames that match nothing).
func (d *Detector) screenPage(img image.Image, layout config.Layout, memo whiteMemo) (string, bool) {
	b := img.Bounds()
	for _, page := range Pages {
		want := pageLabel(layout, page)
		s, bd := pageRegions(layout, page)
		ph := memo.hash(img, Rect(b, s), 8, 8)
		if label, _, ok := d.classify(KindScreen, ph, d.cfg.ScreenThreshold); !ok || label != want {
			continue
		}
		bh := memo.hash(img, Rect(b, bd), 32, 2)
		if label, _, ok := d.classify(KindBand, bh, d.cfg.BandThreshold); ok && label == want {
			return page, true
		}
	}
	return "", false
}

// whiteMemo keeps one frame's WhiteHashes by region and grid.
type whiteMemo map[whiteKey]uint64

type whiteKey struct {
	r          image.Rectangle
	cols, rows int
}

func (m whiteMemo) hash(img image.Image, r image.Rectangle, cols, rows int) uint64 {
	k := whiteKey{r, cols, rows}
	if h, ok := m[k]; ok {
		return h
	}
	h := WhiteHash(img, r, cols, rows)
	m[k] = h
	return h
}

// readRank reads the numeral in region r.
func (d *Detector) readRank(img image.Image, r config.Region, sr *SlotReading) {
	rect := Rect(img.Bounds(), r)
	if !anyNumeralInk(img, rect) {
		// nothing bright enough to be a numeral: what GlyphSignature would
		// find too, without copying and labelling the crop (the dark frames
		// between screens pass every ready column's test, and every column
		// of every layout was read on each of them)
		sr.RankDist = 64
		return
	}
	sig, ok := ocr.GlyphSignature(Crop(img, rect))
	if !ok {
		sr.RankDist = 64
		return
	}
	sr.RankHash = sig
	lbl, dist, ok := d.classifyRank(sig)
	sr.RankDist = dist
	if ok {
		sr.Rank, _ = strconv.Atoi(lbl)
	}
}

// anyNumeralInk reports whether r holds a pixel of numeral ink (bright,
// not laurel green: ocr's isNumeralInk), looking at every third pixel. A
// placement numeral is tens of pixels tall and wide, its strokes far wider
// than three, so one is never missed.
func anyNumeralInk(img image.Image, r image.Rectangle) bool {
	for y := r.Min.Y; y < r.Max.Y; y += 3 {
		for x := r.Min.X; x < r.Max.X; x += 3 {
			cr, cg, cb := rgbAt(img, x, y)
			if (299*int(cr)+587*int(cg)+114*int(cb))/1000 < 120 {
				continue
			}
			if !(int(cg) > int(cr)*115/100 && int(cg) > int(cb)*3/2) {
				return true
			}
		}
	}
	return false
}

// readDroppingRank looks for a numeral that has not landed yet. On the
// narrow 5-8 player panels the placements drop in from above, and when the
// results screen is skipped at once the only frame seen can show them
// still on their way (2026-11-21 04:29: 1P's 7 and 2P's 6 a tenth of the
// screen above their place, unread, so the match was not recorded). The
// same window is tried a step higher at a time; the first numeral that
// matches is taken. Measured on 21 settled panels, a raised window never
// matched a wrong numeral (it reads the right one or none).
func (d *Detector) readDroppingRank(img image.Image, r config.Region, sr *SlotReading) {
	for k := 1; k <= 7; k++ {
		up := r
		up.Y -= 0.02 * float64(k)
		if up.Y < 0 {
			return
		}
		var t SlotReading
		d.readRank(img, up, &t)
		if t.Rank > 0 {
			sr.Rank, sr.RankHash, sr.RankDist = t.Rank, t.RankHash, t.RankDist
			return
		}
	}
}

// PageSelect names the character select screen for TeachPage.
const PageSelect = "select"

// teachSelect stores the select screen's name boxes as their players'
// (existing players only; "" skips a box). For a tag OCR cannot read at
// all: Windows OCR returns nothing for a lone character, and 「あ」's
// matches went unrecorded all evening on 2026-11-27.
//
// chars, when given, teaches the portraits the same way: one fighter per
// box ("" skips one), for a fighter whose name over the portrait OCR does
// not read.
func teachSelect(c *core.Core, img image.Image, names, chars []string) (err error) {
	boxes, hidden := findNameBoxes(img)
	if boxes == nil {
		return fmt.Errorf("no name boxes: not the select screen")
	}
	if len(names) == 0 && len(chars) == 0 {
		return fmt.Errorf("give -names or -chars, one per box")
	}
	if len(names) != 0 && len(names) != len(boxes) {
		return fmt.Errorf("%d name boxes, %d names given (one per box, \"\" to skip)", len(boxes), len(names))
	}
	if len(chars) != 0 && len(chars) != len(boxes) {
		return fmt.Errorf("%d boxes, %d fighters given (one per box, \"\" to skip)", len(boxes), len(chars))
	}
	keys := make([]string, len(chars))
	hashes := make([]uint64, len(chars))
	for i, ch := range chars {
		if ch = strings.TrimSpace(ch); ch == "" {
			continue
		}
		k, ok := characters.Resolve(ch)
		if !ok {
			return fmt.Errorf("unknown fighter %q", ch)
		}
		h, ok := portraitHash(img, boxes[i])
		if !ok {
			return fmt.Errorf("box %d shows no fighter's portrait: take a frame where it does", i+1)
		}
		keys[i], hashes[i] = k.Key, h
	}
	defer func() {
		// after the names checked out
		for i, k := range keys {
			if k != "" && err == nil {
				err = c.AddTemplate(KindRosterChar, k, hashes[i])
			}
		}
	}()
	players, err := c.Players()
	if err != nil {
		return err
	}
	for i, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if hidden[i] {
			return fmt.Errorf("box %d is under a cursor: take a frame where it shows", i+1)
		}
		if !slices.ContainsFunc(players, func(p core.Player) bool { return p.Name == n }) {
			return fmt.Errorf("no player %q (register them first)", n)
		}
		if err := c.AddTemplate(KindRosterName, n, boxHash(img, boxes[i])); err != nil {
			return err
		}
		if t := textHash(img, boxes[i]); t != 0 {
			// a taught name is the truth: the same text under another
			// person's name was learned wrong, and would keep this one
			// from deciding anything (see learnText)
			ts, err := c.Templates(KindRosterText)
			if err != nil {
				return err
			}
			for _, tp := range ts {
				if tp.Label != n && !strings.HasPrefix(tp.Label, "#") && Hamming(tp.Hash, t) <= textSure {
					if err := c.DeleteTemplate(tp.ID); err != nil {
						return err
					}
					log.Printf("vision: teach: box %d is %s's: forgot its text learned as %s's (template %d)", i+1, n, tp.Label, tp.ID)
				}
			}
			if err := c.AddTemplate(KindRosterText, n, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// TeachPage registers a page of a layout's results screen from a known
// frame (see Teach for the arguments). The ready page teaches the screen
// and the numerals; the detail page the screen, captions and name tags.
// The select screen (page "select") teaches the name boxes, left to right,
// as names' players.
func TeachPage(c *core.Core, cfg config.VisionConfig, img image.Image, players int, mode, page string, chars, ranks, names []string) error {
	if page == PageSelect {
		return teachSelect(c, img, names, chars)
	}
	layout, ok := cfg.Layout(players, mode)
	if !ok {
		return fmt.Errorf("no layout for %d players (mode %q)", players, mode)
	}
	if page == PageResults {
		return Teach(c, cfg, img, players, mode, chars, ranks, names)
	}
	ph, bh := pageHashes(img, layout, page)
	label := pageLabel(layout, page)
	if bits.OnesCount64(ph) < minScreenBits {
		return fmt.Errorf("nothing where the %s page has its text: not that page", label)
	}
	if err := c.AddTemplate(KindScreen, label, ph); err != nil {
		return err
	}
	if err := c.AddTemplate(KindBand, label, bh); err != nil {
		return err
	}
	b := img.Bounds()
	for i, slot := range layout.Slots {
		switch page {
		case PageReady:
			if i < len(ranks) && strings.TrimSpace(ranks[i]) != "" {
				lbl, err := NormalizeLabel(KindRank, ranks[i])
				if err != nil {
					return err
				}
				sig, ok := ocr.GlyphSignature(Crop(img, Rect(b, readyRankRegion(slot))))
				if !ok {
					return fmt.Errorf("column %d: no numeral found at the top of the ready page", i+1)
				}
				if err := c.AddTemplate(KindRank, lbl, sig); err != nil {
					return err
				}
			}
		case PageDetail:
			charRegion, nameRegion, _ := SlotRegions(img, layout, i, false)
			if i < len(chars) && strings.TrimSpace(chars[i]) != "" {
				lbl, err := NormalizeLabel(KindChar, chars[i])
				if err != nil {
					return err
				}
				if err := c.AddTemplate(KindChar, lbl, DHash(img, Rect(b, charRegion))); err != nil {
					return err
				}
			}
			if i < len(names) && strings.TrimSpace(names[i]) != "" {
				p, err := c.GetOrCreatePlayer(names[i])
				if err != nil {
					return err
				}
				if h := TagHash(img, Rect(b, nameRegion)); !tagSeen(h) {
					log.Printf("vision: teach: column %d shows no name tag text; its name is not learned", i+1)
				} else if err := c.AddTemplate(KindName, p.Name, h); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unknown page %q (results, detail or ready)", page)
		}
	}
	return nil
}

// mergeBurst combines every reading of one appearance into one, column by
// column: the placement most often read on the results and ready pages,
// the name and character most often read on the results and detail pages.
// identity is the most frequent entry of a page that shows the headers
// (results or detail): its frames are the ones to OCR new name tags from
// and to keep as evidence. A burst seen only on the ready page has no
// identity and cannot be recorded.
func mergeBurst(b *burst) (merged *Reading, identity *burstEntry) {
	refused := outvotedCounts(b)
	for _, k := range b.order {
		e := b.readings[k]
		if e.reading.Page == PageReady || refused[e.reading.Players] {
			continue
		}
		// the results page wins over the detail page whatever the counts:
		// it is the page that shows everything (and the one people expect
		// as evidence), and the panel colours that tell CPUs and teams
		// apart were measured on it
		better := identity == nil
		if !better {
			eRes, iRes := e.reading.Page == PageResults, identity.reading.Page == PageResults
			switch {
			case eRes != iRes:
				better = eRes
			default:
				better = e.count > identity.count || (e.count == identity.count && e.last.After(identity.last))
			}
		}
		if better {
			identity = e
		}
	}
	readyOnly := identity == nil
	if readyOnly {
		// only the ready page was seen: the placements are all there is, and
		// the names come from the select screen (see roster.go); the most
		// frequent reading decides the player count
		for _, k := range b.order {
			e := b.readings[k]
			if e.reading.Page != PageReady && refused[e.reading.Players] {
				continue
			}
			if identity == nil || e.count > identity.count {
				identity = e
			}
		}
	}
	if identity == nil {
		return nil, nil
	}
	base := identity.reading
	m := *base
	m.Slots = append([]SlotReading(nil), base.Slots...)
	type votes map[string]int
	for i := range m.Slots {
		ranks, names, chars := votes{}, votes{}, votes{}
		seen := 0 // frames of a page that shows the tags
		rankSlot := map[string]SlotReading{}
		nameSlot := map[string]SlotReading{}
		charSlot := map[string]SlotReading{}
		for _, k := range b.order {
			e := b.readings[k]
			r := e.reading
			if r.Players != base.Players || r.Team != base.Team || i >= len(r.Slots) {
				continue
			}
			s := r.Slots[i]
			if r.Page != PageDetail && s.Rank > 0 && !s.Inferred {
				key := strconv.Itoa(s.Rank)
				ranks[key] += e.count
				rankSlot[key] = s
			}
			if r.Page != PageReady {
				seen += e.count
				switch {
				case s.Placeholder:
					names["#"] += e.count
					nameSlot["#"] = s
				case s.Name != "":
					names[s.Name] += e.count
					nameSlot[s.Name] = s
				}
				if s.Char != "" {
					chars[s.Char] += e.count
					charSlot[s.Char] = s
				}
			}
		}
		s := &m.Slots[i]
		s.Rank, s.Inferred = 0, false
		if k := top(ranks); k != "" {
			o := rankSlot[k]
			s.Rank, s.RankDist, s.RankHash = o.Rank, o.RankDist, o.RankHash
		}
		if k := top(names); k != "" {
			o := nameSlot[k]
			s.Name, s.Placeholder, s.NameDist, s.NameHash = o.Name, o.Placeholder, o.NameDist, o.NameHash
			// A name read on one frame of many, where the others knew no
			// name, may be a tag still sliding in that hashed close to
			// someone else's (live 2026-11-21 15:11: one frame of 12 named
			// 1P "ゆげどおしをまたあか", the rest nobody, and that one vote
			// won), or the one frame a sparkle spared. It is kept but marked
			// weak: the record worker checks it with OCR (see handle). A
			// screen seen for only a frame or two keeps its single vote.
			s.NameWeak = k != "#" && names[k] == 1 && seen >= 3
		}
		if k := top(chars); k != "" {
			o := charSlot[k]
			s.Char, s.CharDist, s.CharHash = o.Char, o.CharDist, o.CharHash
		}
	}
	m.Page = PageResults
	if readyOnly {
		m.Page = PageReady
	}
	fillMissingRank(&m)
	for i := range m.Slots {
		m.Slots[i].Winner = m.Slots[i].Rank == 1
	}
	return &m, identity
}

// outvotedCounts are the player counts whose header pages (results, detail,
// cards) are not this appearance's: seen for a frame or two while the ready
// page of another player count was seen at least five times as often, and
// five times or more. The ready page's count is its columns, which do not
// move; a page with headers caught while its cards drop in can look like
// another count's. Live 2026-12-12 16:57: the first frame of a 5-player
// card page, two of its numerals not yet there, read as the 3-player card
// page, and that one frame decided against 24 frames of the 5-player ready
// page: the match was not recorded (2026-12-08 22:52 the same with seven
// players, refused since by the numerals in between; here there were none).
func outvotedCounts(b *burst) map[int]bool {
	ready, shown := map[int]int{}, map[int]int{}
	for _, k := range b.order {
		e := b.readings[k]
		if e.reading.Page == PageReady {
			ready[e.reading.Players] += e.count
		} else {
			shown[e.reading.Players] += e.count
		}
	}
	var refused map[int]bool
	for p, n := range shown {
		for q, m := range ready {
			if q != p && m >= 5 && m >= 5*n {
				if refused == nil {
					refused = map[int]bool{}
				}
				refused[p] = true
			}
		}
	}
	return refused
}

// top is the key with the most votes (the smallest key on a tie, so the
// result does not depend on map order).
func top(v map[string]int) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best, bestN := "", 0
	for _, k := range keys {
		if v[k] > bestN {
			best, bestN = k, v[k]
		}
	}
	return best
}

// ranksComplete reports whether every column of r has a placement.
func ranksComplete(r *Reading) bool {
	if r == nil {
		return false
	}
	for _, s := range r.Slots {
		if s.Rank == 0 {
			return false
		}
	}
	return true
}
