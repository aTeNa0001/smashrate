package vision

import (
	"image"
	"image/color"
	"log"
	"slices"
	"strings"

	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// A name box with a cursor over it on every frame of the select screen
// still shows part of its text. Read whole, the hand's outline and its "5P"
// badge were read with the text, nothing named anyone, and the match went
// unrecorded (2026-12-06 21:55: 4P やぶ[6P]にき; 12-08 22:40: 5P や[5P]にき;
// 12-12 17:19: 6P け[1P]ゃ[6P]; 12-15 19:09: 2P たい[2P], a box whose
// outline held and was not even taken for one under a cursor). The hand is
// painted over with the box's fill, what is left is read on its own, and it
// names the one known player, among those not seated elsewhere, whose name
// holds those letters in that order. (Windows OCR on those four, painted:
// 12-06 read やぶに… and named やぶにき; 12-15 read "たし′", which fits
// たいし and たあしい both, so nobody; 12-08 and 12-12, where the hand's
// outline is left between the letters, read nothing.)

// boxLines are the rows of a name box's black top and bottom outline. A box
// placed from the spacing takes its rows from another box, up to 11 px off
// (12-06: 4P under a cursor took 1P's top, raised where 5P's cursor sat on
// 1P's box). The outline is up to 7 px thick: each line is its inner edge,
// the last row toward the box's inside still dark on half as many columns
// as the darkest row.
func boxLines(img image.Image, box image.Rectangle) (top, bottom int) {
	count := func(y int) int {
		k := 0
		for x := box.Min.X; x < box.Max.X; x += 2 {
			if luma(img, x, y) < 45 {
				k++
			}
		}
		return k
	}
	inner := func(from, to, step int) int {
		best, n := from, -1
		for y := from; y <= to; y++ {
			if k := count(y); k > n {
				best, n = y, k
			}
		}
		for best+step >= from && best+step <= to && count(best+step)*2 >= n {
			best += step
		}
		return best
	}
	top = inner(box.Min.Y-4, box.Min.Y+16, 1)
	bottom = inner(max(top+box.Dy()/2, box.Max.Y-8), box.Max.Y+4, -1)
	return top, bottom
}

// boxFill is a name box's fill colour: the median of the rows just inside
// its outline (no text reaches them) on the columns where both outlines
// show. ok is false when they show nowhere.
func boxFill(img image.Image, box image.Rectangle, top, bottom int) (c color.RGBA, ok bool) {
	dark := func(x, y int) bool {
		for d := -2; d <= 2; d++ {
			if luma(img, x, y+d) < 45 {
				return true
			}
		}
		return false
	}
	var rs, gs, bs []int
	for x := box.Min.X; x < box.Max.X; x++ {
		if !dark(x, top) || !dark(x, bottom) {
			continue
		}
		for _, y := range []int{top + 5, bottom - 5} {
			if luma(img, x, y) > 165 {
				r, g, b := rgbAt(img, x, y)
				rs, gs, bs = append(rs, int(r)), append(gs, int(g)), append(bs, int(b))
			}
		}
	}
	if len(rs)*4 < box.Dx() {
		return c, false
	}
	med := func(v []int) uint8 { slices.Sort(v); return uint8(v[len(v)/2]) }
	return color.RGBA{med(rs), med(gs), med(bs), 255}, true
}

// uncoveredText is a name box's text with the cursor over it painted out.
// The text is dark on the box's fill, and the edges of its strokes are
// near one or the other; a hand, its badge and the badge's "5P" are bright
// patches of another colour (each patch is outlined in black, so they are
// found one by one, not as one shape). Every such patch of some size is
// painted with the fill, with a few pixels around it (the outline). ok is
// false when no hand is found, or it covers nearly all of the box.
func uncoveredText(img image.Image, box image.Rectangle) (image.Image, bool) {
	top, bottom := boxLines(img, box)
	fill, ok := boxFill(img, box, top, bottom)
	if !ok {
		return nil, false
	}
	x0, y0 := box.Min.X, top+1
	w, h := box.Dx(), bottom-top-1
	if w <= 0 || h < 10 {
		return nil, false
	}
	fr, fg, fb := int(fill.R), int(fill.G), int(fill.B)
	// a white hand over a light blue box is 85 from its fill, the JPEG
	// ringing around text on a box's own fill up to 65. The rows against
	// the outline are left out: its soft edge is neither fill nor dark, and
	// on a cream or white box it made one patch from end to end.
	// Dark is text or an outline, unless it is a strong colour (the red of a
	// "1P" badge is as dark as text; text and its edges on a pale box are
	// greys, 40 at most between their channels).
	const edge = 3
	hand := func(i, j int) bool {
		if j < edge || j >= h-edge {
			return false
		}
		r, g, b := rgbAt(img, x0+i, y0+j)
		if luma(img, x0+i, y0+j) < 110 && max(r, g, b)-min(r, g, b) < 90 {
			return false
		}
		return abs(int(r)-fr)+abs(int(g)-fg)+abs(int(b)-fb) > 75
	}
	seen, handAt := make([]bool, w*h), make([]bool, w*h)
	var patch, stack []int
	for k := range seen {
		if seen[k] || !hand(k%w, k/w) {
			continue
		}
		seen[k] = true
		patch, stack = patch[:0], append(stack[:0], k)
		for len(stack) > 0 {
			k := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			patch = append(patch, k)
			i, j := k%w, k/w
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				ni, nj := i+d[0], j+d[1]
				if ni < 0 || nj < 0 || ni >= w || nj >= h {
					continue
				}
				if nk := nj*w + ni; !seen[nk] && hand(ni, nj) {
					seen[nk] = true
					stack = append(stack, nk)
				}
			}
		}
		if len(patch) >= 40 { // smaller: JPEG noise
			for _, p := range patch {
				handAt[p] = true
			}
		}
	}
	const grow = 4
	paint := make([]bool, w*h)
	painted, cols := 0, make([]bool, w)
	for k, s := range handAt {
		if !s {
			continue
		}
		i, j := k%w, k/w
		for dj := -grow; dj <= grow; dj++ {
			for di := -grow; di <= grow; di++ {
				ni, nj := i+di, j+dj
				if ni >= 0 && nj >= 0 && ni < w && nj < h && !paint[nj*w+ni] {
					paint[nj*w+ni] = true
					painted++
					cols[ni] = true
				}
			}
		}
	}
	covered := 0
	for _, c := range cols {
		if c {
			covered++
		}
	}
	// (a fingertip or a panel's edge at an end is not a cursor over the
	// text, and a box covered on nearly every column has nothing left)
	if painted < w*h/10 || covered*10 > w*9 {
		return nil, false
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			if paint[j*w+i] || j < edge || j >= h-edge {
				out.SetRGBA(i, j, fill)
				continue
			}
			r, g, b := rgbAt(img, x0+i, y0+j)
			out.SetRGBA(i, j, color.RGBA{r, g, b, 255})
		}
	}
	return out, true
}

// coveredNameIn names a box from what is left of it with the cursor
// painted out (see uncoveredText): the one known player not in taken whose
// name holds the reading's letters in order (see lettersInOrder).
func (w *Watcher) coveredNameIn(pieces []image.Image, taken []string) string {
	if w.ocr == nil || len(pieces) == 0 {
		return ""
	}
	players, _ := w.core.Players()
	var names []string
	for _, p := range players {
		if !slices.Contains(taken, p.Name) {
			names = append(names, p.Name)
		}
	}
	for _, c := range pieces {
		for _, v := range ocr.Variants(c) {
			text := ocr.NormalizeName(w.recognize(v))
			if m := lettersInOrder(text, names); m != "" {
				return m
			} else if text != "" {
				log.Printf("vision: select screen: a box under a cursor shows %q: no one known", text)
			}
		}
	}
	return ""
}

// lettersInOrder is the one name holding text's letters in order (kana
// folded; spaces left out; two letters or more), "" when none or several
// do. A name holding them side by side comes first: たい is たいし's,
// though たあしい holds た and い in that order too (the hand hid what came
// after, not what came between).
func lettersInOrder(text string, names []string) string {
	t := ocr.FoldKana(strings.Join(strings.Fields(ocr.NormalizeName(text)), ""))
	if len([]rune(t)) < 2 {
		return ""
	}
	one := func(holds func(n string) bool) (string, bool) {
		found := ""
		for _, n := range names {
			if holds(ocr.FoldKana(ocr.NormalizeName(n))) {
				if found != "" && found != n {
					return "", true // several: nobody
				}
				found = n
			}
		}
		return found, found != ""
	}
	if n, ok := one(func(n string) bool { return strings.Contains(n, t) }); ok {
		return n
	}
	n, _ := one(func(n string) bool {
		rest := []rune(t)
		for _, r := range n {
			if len(rest) > 0 && r == rest[0] {
				rest = rest[1:]
			}
		}
		return len(rest) == 0
	})
	return n
}
