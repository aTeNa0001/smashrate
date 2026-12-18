package vision

import (
	"image"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// firstGarbledOCR reads the first variant it is shown as "p" (a default
// tag's shape) and every later one as the person's name.
type firstGarbledOCR struct {
	name  string
	calls int
}

func (o *firstGarbledOCR) Name() string { return "first-garbled" }

func (o *firstGarbledOCR) Recognize(image.Image) (string, error) {
	o.calls++
	if o.calls == 1 {
		return "p", nil
	}
	return o.name, nil
}

// One OCR variant garbled into something like a default tag must not make
// a known player's tag a placeholder (2026-11-24: あへ・っく became a CPU
// on every results page after that).
func TestAKnownNameBeatsAGarbledPlaceholderReading(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	if _, err := c.GetOrCreatePlayer("あへ・っく"); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(&firstGarbledOCR{name: "あへ・っく"})
	crop := image.NewRGBA(image.Rect(0, 0, 120, 30))
	// two frames of the tag (a blank crop gives one variant each)
	name, created, placeholder := w.readTag([]image.Image{crop, crop}, []uint64{0x1234, 0x1235}, 1)
	if name != "あへ・っく" || created || placeholder {
		t.Fatalf("read as %q (created %v, placeholder %v), want あへ・っく", name, created, placeholder)
	}
	ts, _ := c.Templates(KindName)
	for _, tp := range ts {
		if tp.Label == PlaceholderLabel {
			t.Error("the tag was learned as a placeholder")
		}
	}
}

// A placeholder template within the name threshold of a person's is
// ignored (the person's tag was learned as a placeholder by mistake); one
// far from every person still marks a default tag.
func TestAPlaceholderNextToAPersonIsIgnored(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	const tag, cpu = uint64(0x0f0f_3c3c_5a5a_9696), uint64(0xf0f0_c3c3_a5a5_6969)
	_ = c.AddTemplate(KindName, PlaceholderLabel, tag) // the live mistake: distance 0
	_ = c.AddTemplate(KindName, "あへ・っく", tag^0xf)      // the person's own, 4 bits away
	_ = c.AddTemplate(KindName, PlaceholderLabel, cpu)
	cfg := config.Default().Vision
	det, err := NewDetector(cfg, c)
	if err != nil {
		t.Fatal(err)
	}
	if l, d, ok := det.classify(KindName, tag, cfg.NameThreshold); !ok || l != "あへ・っく" {
		t.Errorf("the tag read as %q (%d, %v), want あへ・っく", l, d, ok)
	}
	if l, _, ok := det.classify(KindName, cpu, cfg.NameThreshold); !ok || l != PlaceholderLabel {
		t.Errorf("a CPU tag read as %q, want the placeholder", l)
	}
}

// A tag with no text hashes to (near) zero; such a template would name
// whoever's tag could not be read (2026-11-25: やくしんじ on 4P's pale green
// band read as いけす, whose two blank templates were learned on 11-24).
func TestABlankTagNamesNobody(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	_ = c.AddTemplate(KindName, "いけす", 0)
	_ = c.AddTemplate(KindName, "いけす", 1<<9)
	cfg := config.Default().Vision
	det, _ := NewDetector(cfg, c)
	for _, h := range []uint64{0, 1 << 9, 3} {
		if l, _, ok := det.classify(KindName, h, cfg.NameThreshold); ok {
			t.Errorf("hash %x named %q", h, l)
		}
	}
	w, _ := NewWatcher(cfg, c, t.TempDir(), nil)
	w.learn(KindName, "やくしんじ", 0)
	ts, _ := c.Templates(KindName)
	for _, tp := range ts {
		if tp.Label == "やくしんじ" {
			t.Error("a blank tag was learned")
		}
	}
}
