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

// 2026-12-01 22:47-00:11: a text of りょっぴ's had been learned as おつき,
// 1 bit from his box's text against 4 from his own, and every select
// screen named him おつき. A text two people's texts are both near decides
// nothing: the box decides.
func TestATextNearTwoPeopleIsLeftToTheBox(t *testing.T) {
	const text, box = uint64(0x00ff00ff0f0f3c3c), uint64(0x3c3c0f0f55aa55aa)
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"りょっぴ", "おつき"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.AddTemplate(KindRosterText, "りょっぴ", text^0xf)
	_ = c.AddTemplate(KindRosterText, "おつき", text^1)
	_ = c.AddTemplate(KindRosterName, "りょっぴ", box)
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	crop := []image.Image{image.NewRGBA(image.Rect(0, 0, 40, 12))}
	if name, cpu := w.rosterName(crop, []uint64{box}, []uint64{text}); name != "りょっぴ" || cpu {
		t.Fatalf("read as %q (cpu %v), want りょっぴ", name, cpu)
	}
}

// 2026-12-02 23:33 (#199): けんちゃな's text in the 2P box, before any text
// of his own was learned, lay 7 bits from a text of おつき's and he was
// recorded as おつき. A text only that near is asked of OCR, which reads
// him; with OCR reading nothing (a one-letter tag) the text still decides.
func TestANearTextOCRReadsAsSomeoneElseDecidesNothing(t *testing.T) {
	img := Normalize(officeFrame(t, "roster/css-5p-crowded-text.jpg"))
	boxes, hidden := findNameBoxes(img)
	if len(boxes) != 5 || hidden[1] {
		t.Fatalf("boxes %v hidden %v", boxes, hidden)
	}
	text := textHash(img, boxes[1])
	if text == 0 {
		t.Fatal("no text found in the 2P box")
	}
	for _, tc := range []struct {
		ocr  string
		want string
	}{{"けんちゃな", "けんちゃな"}, {"", "おつき"}} {
		c, _ := core.Open(":memory:")
		for _, n := range []string{"けんちゃな", "おつき"} {
			if _, err := c.GetOrCreatePlayer(n); err != nil {
				t.Fatal(err)
			}
		}
		_ = c.AddTemplate(KindRosterText, "おつき", text^0x7f) // 7 bits away
		w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		w.SetOCR(constantOCR(tc.ocr))
		crop := []image.Image{Crop(img, nameCrop(boxes[1]))}
		if name, cpu := w.rosterName(crop, []uint64{boxHash(img, boxes[1])}, []uint64{text}); name != tc.want || cpu {
			t.Errorf("OCR %q: read as %q (cpu %v), want %s", tc.ocr, name, cpu, tc.want)
		}
		c.Close()
	}
}

// The results screen and OCR named りょっぴ where the select screen had
// おつき: the select screen's templates that named his box are forgotten
// and learned as his, おつき's own left alone.
func TestSelectTemplatesTheResultsOverruleAreForgotten(t *testing.T) {
	const text, box, tag = uint64(0x00ff00ff0f0f3c3c), uint64(0x3c3c0f0f55aa55aa), uint64(0x0f0f33cc0f0f33cc)
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"りょっぴ", "おつき"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.AddTemplate(KindRosterText, "おつき", text^1) // learned from りょっぴ's box
	_ = c.AddTemplate(KindRosterText, "おつき", ^text)  // their own
	_ = c.AddTemplate(KindRosterName, "おつき", box^1)
	_ = c.AddTemplate(KindName, "りょっぴ", tag)
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(constantOCR("りょっぴ"))
	crop := []image.Image{image.NewRGBA(image.Rect(0, 0, 40, 12))}
	e := RosterEntry{Port: 1, Name: "おつき", texts: []uint64{text}, hashes: []uint64{box}}
	if name, _ := w.checkRoster(SlotReading{Port: 1}, "りょっぴ", false, e, crop, []uint64{tag}); name != "りょっぴ" {
		t.Fatalf("got %q, want りょっぴ", name)
	}
	if lbl, _, ok := w.det.classify(KindRosterText, text, textThreshold); !ok || lbl != "りょっぴ" {
		t.Errorf("his text now reads as %q (%v)", lbl, ok)
	}
	if lbl, _, ok := w.det.classify(KindRosterName, box, w.cfg.NameThreshold); !ok || lbl != "りょっぴ" {
		t.Errorf("his box now reads as %q (%v)", lbl, ok)
	}
	if lbl, _, ok := w.det.classify(KindRosterText, ^text, textThreshold); !ok || lbl != "おつき" {
		t.Errorf("おつき's own text now reads as %q (%v): forgotten too", lbl, ok)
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
