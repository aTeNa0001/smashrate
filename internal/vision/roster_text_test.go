package vision

import (
	"image"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// 2026-11-30 23:26-23:44: the same five people, 「あ」 (a one-letter tag) in
// the second box, first on Donkey Kong and then on R.O.B.
var oneLetterFive = []string{"あへ・っく", "あ", "たあしい", "はるか", "すがおー"}

// 「あ」's box under R.O.B. hashed 13 bits from every box template learned
// under Donkey Kong, and the matches went unrecorded; its text hashes the
// same under both, and far from everyone else's.
func TestAOneLetterTagIsKnownWhateverTheFighter(t *testing.T) {
	dk := Normalize(officeFrame(t, "roster/css-5p-one-letter-dk.jpg"))
	rob := Normalize(officeFrame(t, "roster/css-5p-one-letter-rob.jpg"))
	bd, br := nameBoxes(dk), nameBoxes(rob)
	if len(bd) != 5 || len(br) != 5 {
		t.Fatalf("boxes: %d and %d, want 5", len(bd), len(br))
	}
	for i := range oneLetterFive {
		a, b := textHash(dk, bd[i]), textHash(rob, br[i])
		if a == 0 || b == 0 {
			t.Fatalf("%s: no text found", oneLetterFive[i])
		}
		if d := Hamming(a, b); d > textThreshold {
			t.Errorf("%s: text hashes %d apart under two fighters", oneLetterFive[i], d)
		}
		for j := range oneLetterFive {
			if j != i {
				if d := Hamming(a, textHash(rob, br[j])); d <= 2*textThreshold {
					t.Errorf("%s's text %d from %s's", oneLetterFive[i], d, oneLetterFive[j])
				}
			}
		}
	}

	c, _ := core.Open(":memory:")
	defer c.Close()
	for i, n := range oneLetterFive {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
		// learned as the select screen of Donkey Kong's match was read
		_ = c.AddTemplate(KindRosterName, n, boxHash(dk, bd[i]))
		_ = c.AddTemplate(KindRosterText, n, textHash(dk, bd[i]))
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := w.ReadRoster([]image.Image{rob})
	if len(r) != 5 {
		t.Fatalf("roster %+v", r)
	}
	for i, e := range r {
		if e.Name != oneLetterFive[i] || e.CPU {
			t.Errorf("P%d read as %q (cpu %v), want %s", i+1, e.Name, e.CPU, oneLetterFive[i])
		}
	}
}

// 2026-11-30 22:57: 「あ」's box under King K. Rool came within 6 bits of a
// box template of いけす's, and with いけす in another box the match was
// refused ("いけす appears twice"). A box match the text contradicts is not
// taken.
func TestABoxMatchTheTextContradictsIsNotTaken(t *testing.T) {
	img := Normalize(officeFrame(t, "roster/css-6p-one-letter-krool.jpg"))
	boxes, hidden := findNameBoxes(img)
	if len(boxes) != 6 || hidden[1] || hidden[3] {
		t.Fatalf("boxes %v hidden %v", boxes, hidden)
	}
	c, _ := core.Open(":memory:")
	defer c.Close()
	if _, err := c.GetOrCreatePlayer("いけす"); err != nil {
		t.Fatal(err)
	}
	// いけす's own box (P2), and a box template of theirs as near to
	// 「あ」's box (P4) as can be
	_ = c.AddTemplate(KindRosterName, "いけす", boxHash(img, boxes[1]))
	_ = c.AddTemplate(KindRosterText, "いけす", textHash(img, boxes[1]))
	_ = c.AddTemplate(KindRosterName, "いけす", boxHash(img, boxes[3]))
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := w.ReadRoster([]image.Image{img})
	if len(r) != 6 {
		t.Fatalf("roster %+v", r)
	}
	if r[1].Name != "いけす" {
		t.Errorf("P2 read as %q, want いけす", r[1].Name)
	}
	if r[3].Name == "いけす" {
		t.Errorf("P4 (「あ」) read as いけす")
	}
}
