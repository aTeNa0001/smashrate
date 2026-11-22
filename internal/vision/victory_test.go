package vision

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// The victory screens seen live on 2026-11-21 are recognised; no results,
// detail or ready page of the corpus, nor a frame with half-flipped panels,
// is taken for one.
func TestVictoryScreenIsRecognised(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, err := NewDetector(config.Default().Vision, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"victory-7p-dk.jpg", "victory-7p-purin.jpg", "victory-2p-zss.jpg"} {
		img, err := OpenFiles(filepath.Join("testdata", "victory", f)).Next()
		if err != nil {
			t.Fatal(err)
		}
		img = Normalize(img) // as the watcher sees it
		if !det.IsVictory(img) {
			var one, two SlotReading
			det.readRank(img, victoryOne, &one)
			det.readRank(img, victoryTwo, &two)
			t.Errorf("%s: not recognised (top numeral %d dist %d, card numeral %d dist %d)", f, one.Rank, one.RankDist, two.Rank, two.RankDist)
		}
	}
	others, _ := filepath.Glob(filepath.Join("testdata", "corpus", "*.jpg"))
	nots, _ := filepath.Glob(filepath.Join("testdata", "victory", "not-*.jpg"))
	others = append(others, nots...)
	for _, f := range others {
		img, err := OpenFiles(f).Next()
		if err != nil {
			t.Fatal(err)
		}
		if det.IsVictory(Normalize(img)) {
			t.Errorf("%s taken for the victory screen", filepath.Base(f))
		}
	}
}

// While the victory screen is up and for victoryAfter after it, frames are
// saved under data/victory/<time>/ without holding up the watcher; then
// saving stops.
func TestFramesAfterTheVictoryScreenAreSaved(t *testing.T) {
	_, w, _, _ := setupBurst(t, 100*time.Millisecond)
	v, err := OpenFiles(filepath.Join("testdata", "victory", "victory-7p-purin.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ { // 1.5 s of the victory screen
		w.Process(v)
	}
	for i := 0; i < 120; i++ { // 12 s of something else
		w.Process(noise())
	}
	dirs, _ := filepath.Glob(filepath.Join(w.dataDir, "victory", "*"))
	if len(dirs) != 1 {
		t.Fatalf("captures: %v", dirs)
	}
	// the writer runs on its own goroutine: wait for it to drain
	var n int
	for i := 0; i < 100; i++ {
		files, _ := filepath.Glob(filepath.Join(dirs[0], "*.jpg"))
		if len(files) == n && n > 0 {
			break
		}
		n = len(files)
		time.Sleep(50 * time.Millisecond)
	}
	// from the first check (3rd frame) to 6 s after the last victory frame
	saved := n + w.vDropped
	if saved < 60 || saved > 80 {
		t.Fatalf("frames taken: %d (written %d, dropped %d), want about 73", saved, n, w.vDropped)
	}
	if w.vcap != nil {
		t.Fatal("the capture should have ended")
	}
	if fi, err := os.Stat(dirs[0]); err != nil || !fi.IsDir() {
		t.Fatal("capture directory missing")
	}
}

// A victory screen left up for longer than one capture holds (75 s live)
// is one capture, not a new one every victoryMaxFrames.
func TestALongVictoryScreenIsOneCapture(t *testing.T) {
	_, w, _, _ := setupBurst(t, 50*time.Millisecond)
	v, err := OpenFiles(filepath.Join("testdata", "victory", "victory-7p-purin.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	// half size, as a victory capture stores it: cheaper (900 frames under
	// -race), and the screen must be recognised at that size too
	v = halfSize(v)
	for i := 0; i < victoryMaxFrames+300; i++ {
		w.Process(v)
	}
	dirs, _ := filepath.Glob(filepath.Join(w.dataDir, "victory", "*"))
	if len(dirs) != 1 {
		t.Fatalf("captures: %d, want 1", len(dirs))
	}
	if w.vcap == nil || w.vcap.n != victoryMaxFrames {
		t.Fatalf("the capture should stay open and full: %+v", w.vcap)
	}
}
