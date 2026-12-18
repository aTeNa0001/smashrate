package vision

import (
	"path/filepath"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// 2026-11-21 04:29: the 7-player results screen was skipped at once and the
// only frame seen showed 1P's 7 and 2P's 6 still dropping in, a tenth of
// the screen above their place. The match was not recorded. Taught only the
// screen and the five landed numerals, the detector must read the two
// dropping ones too, and still read every landed one.
func TestPlacementsStillDroppingInAreRead(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	img, err := OpenFiles(filepath.Join("testdata", "corpus", "results-7p-ranks-dropping.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	if err := Teach(c, cfg, img, 7, "", nil, []string{"", "", "5", "3", "4", "1", "2"}, nil); err != nil {
		t.Fatal(err)
	}
	det, err := NewDetector(cfg, c)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := det.Detect(img)
	if !ok {
		t.Fatal("not recognised as the 7-player results screen")
	}
	want := []int{7, 6, 5, 3, 4, 1, 2}
	for i, s := range r.Slots {
		if s.Rank != want[i] {
			t.Errorf("P%d: rank %d, want %d (dist %d)", i+1, s.Rank, want[i], s.RankDist)
		}
	}
	if !ranksComplete(r) {
		t.Error("every placement is known: the match can be recorded")
	}
	for i, s := range r.Slots {
		if cpu := i >= 2; s.GreyPanel != cpu {
			t.Errorf("P%d: grey panel %v, want %v", i+1, s.GreyPanel, cpu)
		}
	}
}
