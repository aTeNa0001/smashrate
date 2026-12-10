package vision

import (
	"path/filepath"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// The 1-on-1 card page seen live at the office (full size, and half size
// from a victory capture) is read: placements, and which card is a CPU.
func TestCardPageIsRead(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, err := NewDetector(config.Default().Vision, c)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join("testdata", "cards", "cards-2p-*.jpg")) // 3p: office_test.go
	if len(files) < 3 {
		t.Fatalf("card frames: %v", files)
	}
	for _, f := range files {
		img, err := OpenFiles(f).Next()
		if err != nil {
			t.Fatal(err)
		}
		r, ok := det.Detect(Normalize(img)) // as the watcher sees it
		if !ok || !r.Cards || r.Page != PageCards {
			t.Errorf("%s: not read as the card page (%v)", filepath.Base(f), r)
			continue
		}
		if r.Slots[0].Rank != 2 || r.Slots[1].Rank != 1 {
			t.Errorf("%s: placements %d/%d, want 2/1", filepath.Base(f), r.Slots[0].Rank, r.Slots[1].Rank)
		}
		if r.Slots[0].GreyPanel || !r.Slots[1].GreyPanel || !r.Slots[1].Placeholder {
			t.Errorf("%s: 1P is red, the CPU's band grey: %+v", filepath.Base(f), r.Slots)
		}
	}
}

// Nothing else seen live is taken for the card page: results, detail and
// ready pages of every layout, victory screens, a half-flipped frame.
func TestOnlyTheCardPageIsReadAsCards(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, _ := NewDetector(config.Default().Vision, c)
	var others []string
	for _, g := range []string{"corpus/*.jpg", "victory/*.jpg"} {
		fs, _ := filepath.Glob(filepath.Join("testdata", g))
		others = append(others, fs...)
	}
	for _, f := range others {
		if filepath.Base(f) == "not-2p-cards.jpg" {
			continue // the card page itself, kept as a victory negative
		}
		img, err := OpenFiles(f).Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := det.detectCards(Normalize(img)); ok {
			t.Errorf("%s read as the card page", filepath.Base(f))
		}
	}
}

// The card page of seven or eight players is not the 3-player one. Three of
// its narrow cards stand where the three wide cards' bands, captions and
// numerals are, and both were read as "cards:3" live (2026-12-08 22:52,
// seven players: the match was lost to it; 2026-12-04 20:23, eight: a
// player "い09" was registered from it). The numerals of the cards in
// between give them away.
func TestManyPlayerCardPageIsNotTheThreePlayerOne(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, _ := NewDetector(config.Default().Vision, c)
	for _, name := range []string{"not-3p-cards-7p.jpg", "not-3p-cards-8p.jpg"} {
		img, err := OpenFiles(filepath.Join("testdata", "cards", name)).Next()
		if err != nil {
			t.Fatal(err)
		}
		if r, ok := det.Detect(Normalize(img)); ok && r.Cards {
			t.Errorf("%s read as the %d-player card page: %s", name, r.Players, r.Key())
		}
	}
	// the 3-player card page itself still is
	img, err := OpenFiles(filepath.Join("testdata", "cards", "cards-3p-zelda-joker-pikachu.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := det.Detect(Normalize(img)); !ok || !r.Cards || r.Players != 3 {
		t.Errorf("the 3-player card page is no longer read as one (%v)", r)
	}
}
