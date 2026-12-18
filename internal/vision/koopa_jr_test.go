package vision

import (
	"image"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// seqOCR answers each call with the next reading (the last one repeats).
type seqOCR struct {
	readings []string
	n        int
}

func (o *seqOCR) Name() string { return "seq" }
func (o *seqOCR) Recognize(image.Image) (string, error) {
	r := o.readings[min(o.n, len(o.readings)-1)]
	o.n++
	return r, nil
}
func (o *seqOCR) RecognizeLang(img image.Image, _ string) (string, error) { return o.Recognize(img) }

// 2026-12-02 17:25 (#187): ぱん's KOOPA Jr. caption read "KOOPA" on one
// variant and "KOOPA山" on another; the first one taken made him Bowser,
// and the caption hash learned as Bowser's named every later Bowser Jr.
// panel of his so. A bare KOOPA asks the other variants.
func TestABareKoopaAsksTheOtherVariants(t *testing.T) {
	img := Normalize(officeFrame(t, "office/results-4p-koopa-jr.jpg"))
	c, _ := core.Open(":memory:")
	defer c.Close()
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var crop image.Image
	for _, l := range w.cfg.Layouts {
		if l.Players == 4 && l.Mode == "" {
			char, _, _ := SlotRegions(img, l, 1, false)
			crop = Crop(img, Rect(img.Bounds(), char))
		}
	}
	if crop == nil {
		t.Fatal("no 4-player layout")
	}
	for _, tc := range []struct {
		readings []string
		want     string
	}{
		{[]string{"KOOPA", "KOOPA山"}, "bowser_jr"},
		{[]string{"KOOPA"}, "bowser"},
	} {
		o := &seqOCR{readings: tc.readings}
		w.SetOCR(o)
		if got := w.readChar(crop, 0x0123456789abcdef+uint64(len(tc.readings))); got != tc.want {
			t.Errorf("readings %q: %q, want %s", tc.readings, got, tc.want)
		}
	}
}

// 2026-12-03 23:48 (#220): ぱん's box on the select screen says クッパJr.;
// OCR lost the "Jr." or kept only its "J", both taken for クッパ (one
// character away), and his portrait was learned as Bowser's. A name with
// Jr.'s J is Bowser Jr., a bare クッパ asks the other variants, and one
// frame reading Jr. outvotes the others' bare クッパ.
func TestTheSelectBoxKoopaJrIsBowserJr(t *testing.T) {
	for text, want := range map[string]string{
		"クッパJ": "bowser_jr", "クッパジr": "bowser_jr", "クッパJr.": "bowser_jr", "クッパJr": "bowser_jr",
		"クッパ": "bowser", "クッパ1": "bowser", "ルキナ1": "lucina",
	} {
		if got := resolveFighter(text); got != want {
			t.Errorf("%q resolved to %q, want %q", text, got, want)
		}
	}
	img := officeFrame(t, "roster/css-3p-koopa-jr.jpg")
	boxes := nameBoxes(img)
	if len(boxes) != 3 {
		t.Fatalf("%d name boxes, want 3", len(boxes))
	}
	crop := Crop(img, fighterCrop(img, boxes[2]))
	c, _ := core.Open(":memory:")
	defer c.Close()
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		readings []string
		want     string
	}{
		{[]string{"クッパ", "クッパJ"}, "bowser_jr"},
		{[]string{"クッパ"}, "bowser"},
	} {
		w.SetOCR(&seqOCR{readings: tc.readings})
		if got := w.rosterFighter([]image.Image{crop, crop}, []uint64{0, 0}, []bool{false, false}); got != tc.want {
			t.Errorf("readings %q: %q, want %s", tc.readings, got, tc.want)
		}
	}
	// one frame read Jr. and the other a bare クッパ on every variant
	n := len(ocr.Variants(crop))
	readings := make([]string, n+1)
	for i := range n {
		readings[i] = "クッパ"
	}
	readings[n] = "クッパJ"
	w.SetOCR(&seqOCR{readings: readings})
	if got := w.rosterFighter([]image.Image{crop, crop}, []uint64{0, 0}, []bool{false, false}); got != "bowser_jr" {
		t.Errorf("one frame Jr., one bare: %q, want bowser_jr", got)
	}
}
