package vision

import (
	"image"
	"log"
	"time"
)

// The capture board shows its own "No Signal" picture (black, 无信号 /
// No Signal in yellow in the middle) when the Switch is off or asleep.
// Capture stops on it at once, rather than after IdleAfterSeconds of an
// unchanged picture, and the board is probed every IdlePollSeconds until
// it shows anything else (RunLoop, idle): reading starts again within
// about that plus the few-second probe after the Switch is switched on.
// Without idling (Run), frames are skipped and one a second is looked at.

// noSignalAfter is how long the No Signal picture must stay before reading
// stops: a fade to black in a game is not the Switch going to sleep.
const noSignalAfter = 3 * time.Second

// asleepCheck is how often the board is looked at while reading is stopped.
const asleepCheck = time.Second

// IsNoSignal reports whether img is the board's No Signal picture: black
// everywhere but for yellow text in the middle.
func IsNoSignal(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 64 || h < 64 {
		return false
	}
	box := image.Rect(b.Min.X+w*38/100, b.Min.Y+h*40/100, b.Min.X+w*62/100, b.Min.Y+h*62/100)
	// everything outside the text is black (the first bright pixel of a
	// game frame ends this)
	for gy := 0; gy < 36; gy++ {
		y := b.Min.Y + (2*gy+1)*h/72
		for gx := 0; gx < 64; gx++ {
			x := b.Min.X + (2*gx+1)*w/128
			if (image.Point{x, y}).In(box) {
				continue
			}
			if luma(img, x, y) >= borderLuma {
				return false
			}
		}
	}
	// the text: some yellow, nothing else bright
	step := max(2, w/480)
	yellow := 0
	for y := box.Min.Y; y < box.Max.Y; y += step {
		for x := box.Min.X; x < box.Max.X; x += step {
			r, g, bl := rgbAt(img, x, y)
			// the text's edges are dimmer yellow: blue well below red and green
			yellowish := int(bl) < int(min(r, g))-30
			switch {
			case yellowish && r > 150 && g > 150:
				yellow++
			case !yellowish && int(r)+int(g)+int(bl) > 360:
				return false // something else lit: a picture, not the board's
			}
		}
	}
	return yellow >= 20
}

// noSignal handles the No Signal picture. It reports whether the frame is
// to be skipped: reading has stopped, or the frame is the No Signal
// picture itself. Capture goroutine only.
func (w *Watcher) noSignal(img image.Image, now time.Time) bool {
	if w.asleep {
		if now.Sub(w.sleepCheck) < asleepCheck {
			return true
		}
		w.sleepCheck = now
		if IsNoSignal(img) {
			w.markKeptAsleep(now)
			return true
		}
		w.wake(now)
		return false
	}
	if !IsNoSignal(img) {
		w.nsSince = time.Time{}
		return false
	}
	if w.nsSince.IsZero() {
		w.nsSince = now
	}
	if now.Sub(w.nsSince) >= noSignalAfter {
		w.Flush()
		w.asleep, w.sleepCheck, w.asleepAt = true, now, now
		w.mu.Lock()
		w.stats.Asleep, w.stats.AsleepSince = true, now
		w.mu.Unlock()
		w.victoryAsleep(now)
		w.saveSelect(now)
	}
	return true
}

// wake starts reading again: the Switch shows a picture.
func (w *Watcher) wake(now time.Time) {
	// The time asleep does not age the select screen seen before it: the
	// ready page left up when the Switch went to sleep shows again when it
	// wakes, hours later, and is still that select screen's match
	// (2026-12-05 21:12: a 6-player ready page caught with 4 placements,
	// the Switch asleep 6 s later, all 6 read at 23:28 with the roster
	// thrown away as 2 hours old).
	if !w.asleepAt.IsZero() && !w.selAt.IsZero() && w.asleepAt.After(w.selAt) {
		w.selSlept += now.Sub(w.asleepAt)
	}
	w.asleepAt = time.Time{}
	w.dropKeptSelect()
	w.awayAt = time.Time{} // the time asleep is counted above, not as away too
	w.asleep, w.nsSince = false, time.Time{}
	w.lastChange = now
	w.mu.Lock()
	w.stats.Asleep = false
	w.mu.Unlock()
	log.Printf("vision: the Switch is on; reading")
}
