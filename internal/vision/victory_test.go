package vision

import (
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

// A victory screen is noticed once however long it stays up, and nothing
// is saved for it any more (2026-11-27: the every-frame captures under
// data/victory were dropped).
func TestAVictoryScreenIsOneSightingAndSavesNothing(t *testing.T) {
	_, w, _, _ := setupBurst(t, 100*time.Millisecond)
	v, err := OpenFiles(filepath.Join("testdata", "victory", "victory-7p-purin.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	// half size: cheaper under -race, and recognised at that size too
	v = halfSize(v)
	starts := 0
	var seen time.Time
	for i := 0; i < 900; i++ { // 90 s of the victory screen
		w.Process(v)
		w.mu.Lock()
		at := w.kitVictoryAt
		w.mu.Unlock()
		if at != seen {
			starts++
			seen = at
		}
	}
	if starts != 1 {
		t.Fatalf("a victory screen left up was noticed %d times, want 1", starts)
	}
	if dirs, _ := filepath.Glob(filepath.Join(w.dataDir, "victory", "*")); len(dirs) != 0 {
		t.Fatalf("frames saved for it: %v", dirs)
	}
}
