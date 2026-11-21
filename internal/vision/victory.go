package vision

import (
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
)

// The victory screen (the winner's big portrait, a gold "1" with laurels at
// the top left and every other placement on cards along the bottom) comes
// right before the results screen. Players can skip the results screen so
// fast that not one frame of it is recognised (2026-11-21 06:02: victory
// screen until :21, the ready page at :22), and the one-a-second ring
// cannot show what happened in between. So while the victory screen is up
// and for victoryAfter after it, every frame is saved, at half size, under
// data/victory/<time>/: that is the stretch a fix for a skipped results
// screen has to be built from.
//
// It is recognised by its two fixed numerals: the gold "1" at the top left,
// read like a placement, and the "2" on the first card at the bottom left,
// which is drawn differently from the placement numerals and is matched
// against its own shape (taken from the live screens; identical on both).
// The "1" alone is not enough: the ready page and some results screens
// have a gold "1" there too. A false match would only cost a few seconds
// of saved frames.

var (
	victoryOne = config.Region{X: 0.17, Y: 0.0, W: 0.18, H: 0.30}
	victoryTwo = config.Region{X: 0.03, Y: 0.60, W: 0.07, H: 0.16}
	// The first card is larger with fewer players, its "2" further right
	// (2 players, live at the office: x 0.10-0.18); the regions are tried
	// in turn.
	victoryTwos = []config.Region{
		victoryTwo,                           // 7 players
		{X: 0.06, Y: 0.60, W: 0.10, H: 0.17}, // in between
		{X: 0.09, Y: 0.60, W: 0.12, H: 0.18}, // 2 players
	}
)

// victoryCardTwo is the glyph signature of the first card's "2".
const victoryCardTwo uint64 = 0x3e7f270f3e70ff0f

const (
	victoryCheckEvery = 6               // look for the screen every n-th frame (5 a second)
	victoryAfter      = 6 * time.Second // keep saving this long after it
	victoryMaxFrames  = 600             // per capture
	victoryQueue      = 16              // frames waiting to be written; more are dropped
	victoryKeepDirs   = 20
	victoryKeepAge    = 30 * 24 * time.Hour
	victoryKeepBytes  = 5 << 30
)

// IsVictory reports whether img is the victory screen.
func (d *Detector) IsVictory(img image.Image) bool {
	var one, two SlotReading
	d.readRank(img, victoryOne, &one)
	if one.Rank != 1 {
		return false
	}
	for _, r := range victoryTwos {
		two = SlotReading{}
		d.readRank(img, r, &two)
		if two.RankHash != 0 && Hamming(two.RankHash, victoryCardTwo) <= 8 {
			return true
		}
	}
	return false
}

type victoryCapture struct {
	dir   string
	until time.Time
	n     int
}

type victoryJob struct {
	path string
	img  image.Image
}

// victory looks for the victory screen and saves frames while a capture is
// running. Writing happens on another goroutine: encoding 30 frames a
// second here would hold up detection, so a frame the writer cannot take
// at once is dropped instead. It returns the directory of a capture it
// started on this frame ("" otherwise).
func (w *Watcher) victory(img image.Image, now time.Time) (started string) {
	if w.dataDir == "" {
		return ""
	}
	w.vFrames++
	check := w.vFrames%victoryCheckEvery == 0 && w.burst == nil
	if check && w.det.IsVictory(img) {
		if w.vcap == nil {
			dir := filepath.Join(w.dataDir, "victory", time.Now().Format("20060102-150405.000"))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return ""
			}
			pruneBurstDirs(filepath.Join(w.dataDir, "victory"), time.Now(), victoryKeepDirs, victoryKeepAge, victoryKeepBytes)
			w.vcap = &victoryCapture{dir: dir}
			log.Printf("vision: victory screen; saving every frame to %s", dir)
			w.mu.Lock()
			w.kitVictoryAt, w.kitVictoryDir = now, dir
			w.mu.Unlock()
			started = dir
		}
		w.vcap.until = now.Add(victoryAfter)
	}
	c := w.vcap
	if c == nil {
		return started
	}
	if now.After(c.until) {
		w.vcap = nil
		return started
	}
	if c.n >= victoryMaxFrames {
		// full: save nothing more, but keep the capture until the screen
		// goes, or a victory screen left up for a minute (seen live) starts
		// a new capture every 600 frames
		return started
	}
	w.vOnce.Do(func() {
		w.vq = make(chan victoryJob, victoryQueue)
		go func() {
			for j := range w.vq {
				_ = writeJPEG(j.path, halfSize(j.img), 82)
			}
		}()
	})
	c.n++
	job := victoryJob{path: filepath.Join(c.dir, fmt.Sprintf("%04d-%s.jpg", c.n, time.Now().Format("150405.000"))), img: img}
	select {
	case w.vq <- job:
	default: // the writer is behind: skip this frame rather than wait
		w.vDropped++
	}
	return started
}

// halfSize scales img to half its width and height (nearest pixel).
func halfSize(img image.Image) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()/2, b.Dy()/2))
	for y := 0; y < out.Rect.Dy(); y++ {
		o := out.PixOffset(0, y)
		for x := 0; x < out.Rect.Dx(); x++ {
			r, g, bl := rgbAt(img, b.Min.X+2*x, b.Min.Y+2*y)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = r, g, bl, 255
			o += 4
		}
	}
	return out
}
