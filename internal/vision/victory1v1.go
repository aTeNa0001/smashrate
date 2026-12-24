package vision

import (
	"fmt"
	"image"
	"log"
	"math"
	"path/filepath"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// A 1-on-1 whose victory screen is the last thing shown before the Switch
// goes to sleep has no results screen and no ready page to read: it was
// lost (2026-12-10 23:57, the Switch asleep 10 s after the victory screen;
// 2026-12-15 23:19, put to sleep on it). The victory screen holds the whole
// result of a 1-on-1, though: the winner's portrait, and one card along the
// bottom, the runner-up's, painted in that player's port colour (a CPU's is
// grey). With the select screen's two seats that names both, so such a
// match is recorded from it when the Switch goes to sleep on it.
//
// The winner's port badge at the top left would tell the winner's port as
// well, but it slides in over the stage and the sky shows through where it
// was measured (a 2026-11 frame's CP badge read as a blue port), so it is
// not used. Without it the two seats are told apart this way: the select
// screen's boxes run in port order and 1P is always seated, so a 1P card is
// the first seat's and any other port's the second's; a CPU's grey card is
// the CPU seat's, and with one CPU seated a coloured card is the person's.

// victoryCard is the runner-up's card on a 2-player victory screen, right
// of the fighter's portrait and above its "1P" label: only the card's own
// colour shows there (measured on 2026-11-23 and the 2p test frame).
var victoryCard = config.Region{X: 0.34, Y: 0.68, W: 0.06, H: 0.14}

// portHues are the port colours 1P-8P, measured on the 8-player results
// panels of 2026-12-16 17:59 (red, blue, yellow, green, orange, cyan, pink,
// purple). Neighbours on the wheel are 27 degrees apart at the closest (1P
// and 5P, 3P and 5P).
var portHues = [8]float64{354, 221, 48, 128, 21, 193, 325, 260}

// portHueNear is how far a colour may be from a port's and still be it,
// and portHueGap how much farther the next port's must be.
const (
	portHueNear = 15
	portHueGap  = 10
)

// portOfHue is the port whose colour hue is, 0 when none is clearly it.
func portOfHue(hue float64) int {
	best, second := 0, math.Inf(1)
	bestD := math.Inf(1)
	for i, h := range portHues {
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

// victoryLoser reads a 2-player victory screen's card: port is the
// runner-up's port, 0 for a CPU's grey card. ok is false when img is not a
// 2-player victory screen or the card's colour is not clearly one.
func (d *Detector) victoryLoser(img image.Image) (port int, ok bool) {
	var two SlotReading
	d.readRank(img, victoryTwos[len(victoryTwos)-1], &two)
	if two.RankHash == 0 || Hamming(two.RankHash, victoryCardTwo) > 8 {
		return 0, false
	}
	r := Rect(img.Bounds(), victoryCard)
	var sx, sy float64
	n, grey, total := 0, 0, 0
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			cr, cg, cb := rgbAt(img, x, y)
			total++
			h, s, v := hsv(cr, cg, cb)
			if s < 0.2 && v > 0.3 {
				grey++
			}
			if s < 0.5 || v < 0.35 {
				continue
			}
			sx += math.Cos(h * math.Pi / 180)
			sy += math.Sin(h * math.Pi / 180)
			n++
		}
	}
	if total == 0 {
		return 0, false
	}
	if n*5 < total && grey*2 >= total {
		return 0, true // grey: a CPU's card
	}
	if n*5 < total*3 || math.Hypot(sx, sy) < 0.9*float64(n) {
		return 0, false // not one colour: the card is not there (yet)
	}
	hue := math.Atan2(sy, sx) * 180 / math.Pi
	if hue < 0 {
		hue += 360
	}
	if p := portOfHue(hue); p > 0 {
		return p, true
	}
	return 0, false
}

// victorySeen is a victory screen nothing has been recorded for yet: a
// 1-on-1's, or one of three or more whose cards were read (capture
// goroutine only).
type victorySeen struct {
	start      time.Time     // when the victory screen appeared
	seen       time.Time     // when its card was last read
	loser      int           // the card's port, 0 a CPU
	cards      *victoryCards // three or more: the cards read instead (victorycards.go)
	badge      int           // the winner's badge's port colour, 0 when unclear
	img        image.Image
	detections int64 // results screens seen in all when it appeared
}

// victoryBeforeSleep is how long before the No Signal picture the victory
// screen may have been seen last and still be what the Switch went to sleep
// on: it is looked at every few frames, and while the picture stands still
// only on the probes, every IdlePollSeconds.
const victoryBeforeSleep = 90 * time.Second

// noteVictory reads the card of a victory screen just seen (started: first
// seen now). Capture goroutine only.
func (w *Watcher) noteVictory(img image.Image, now time.Time, started bool) {
	if started {
		w.mu.Lock()
		det := w.stats.Detections
		w.mu.Unlock()
		w.v1 = &victorySeen{start: now, detections: det, loser: -1}
	}
	if w.v1 == nil {
		return
	}
	if p, ok := w.det.victoryLoser(img); ok {
		w.v1.loser, w.v1.seen, w.v1.img, w.v1.cards = p, now, img, nil
		return
	}
	if v, ok := w.det.readVictoryCards(img); ok {
		w.v1.loser, w.v1.seen, w.v1.img, w.v1.cards = 0, now, img, &v
		w.v1.badge = victoryBadge(img)
	}
}

// victoryAsleep is called when the Switch has gone to sleep: a 2-player
// victory screen shown last, with no results screen seen and no match
// recorded since, is recorded from its card and the select screen.
// Capture goroutine only.
func (w *Watcher) victoryAsleep(now time.Time) {
	v := w.v1
	w.v1 = nil
	if v == nil || v.loser < 0 || v.img == nil || now.Sub(v.seen) > victoryBeforeSleep {
		return
	}
	w.mu.Lock()
	det, rec := w.stats.Detections, w.lastRecordedAt
	w.mu.Unlock()
	if det != v.detections || !rec.Before(v.start) {
		return // a results screen was read for it, or something was recorded
	}
	if v.cards != nil {
		w.victoryCardsAsleep(v)
		return
	}
	layout, ok := w.cfg.Layout(2, "")
	if !ok || len(layout.Slots) != 2 {
		return
	}
	r := &Reading{Players: 2, Layout: layout, Page: PageReady, FromVictory: true, VictoryLoser: v.loser}
	for _, s := range layout.Slots {
		r.Slots = append(r.Slots, SlotReading{Port: s.Port, CaptionTop: -1})
	}
	// provisional placements, settled with the select screen's seats
	// (victoryRanks): a 1P card is the first seat's, any other the second's
	if v.loser == 1 {
		r.Slots[0].Rank, r.Slots[1].Rank = 2, 1
	} else {
		r.Slots[0].Rank, r.Slots[1].Rank = 1, 2
	}
	who := fmt.Sprintf("%dP", v.loser)
	if v.loser == 0 {
		who = "CPU"
	}
	log.Printf("vision: the Switch went to sleep on a 1-on-1's victory screen (%s, runner-up %s) with nothing recorded: recording it from that screen", v.start.Format("15:04:05"), who)
	b := &burst{start: v.start, last: v.seen, frames: 1, readings: map[string]*burstEntry{}}
	dir := w.burstDir(b)
	if dir != "" {
		_ = writeJPEG(filepath.Join(dir, "victory.jpg"), v.img, 85)
		burstLogDir(dir, "victory screen, runner-up "+who+", the Switch asleep after it")
	}
	w.dispatch(&recordJob{dir: dir, img: v.img, merged: r, vote: "victory screen", start: v.start, sel: w.selectFrames(v.start)})
}

// victoryRanks settles the placements of a reading made from a 1-on-1's
// victory screen with the select screen's two seats. ok is false when the
// card and the seats do not fit together (a CPU's card and no CPU seated,
// two CPUs).
func victoryRanks(r *Reading, roster []RosterEntry) bool {
	if len(roster) != 2 || len(r.Slots) != 2 {
		return false
	}
	cpu := -1
	for i, e := range roster {
		if e.CPU {
			if cpu >= 0 {
				return false
			}
			cpu = i
		}
	}
	loser := 1 // the second seat (see victoryAsleep)
	switch {
	case r.VictoryLoser == 0 && cpu < 0:
		return false
	case r.VictoryLoser == 0:
		loser = cpu
	case cpu >= 0:
		loser = 1 - cpu
	case r.VictoryLoser == 1:
		loser = 0
	}
	r.Slots[loser].Rank, r.Slots[1-loser].Rank = 2, 1
	return true
}
