package vision

import (
	"image"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// 2026-12-11 18:37 (#381): すがおー's KING K. ROOL caption, beside the DK
// emblem, matched a DONKEY KONG caption template; the select screen had
// read King K. Rool, and Donkey Kong was recorded (as on 12-10, #375). A
// caption whose learned fighter is not the select screen's is read with
// OCR: another fighter read there is taken and the template forgotten.
func TestACaptionAgainstTheSelectScreenIsRead(t *testing.T) {
	img := Normalize(officeFrame(t, "office/results-3p-k-rool-beside-dk-emblem.jpg"))
	c, _ := core.Open(":memory:")
	defer c.Close()
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var crop image.Image
	var hash uint64
	for _, l := range w.cfg.Layouts {
		if l.Players == 3 && l.Mode == "" {
			char, _, _ := SlotRegions(img, l, 1, false)
			crop = Crop(img, Rect(img.Bounds(), char))
			hash = DHash(img, Rect(img.Bounds(), char))
		}
	}
	if crop == nil {
		t.Fatal("no 3-player layout")
	}
	labels := func() map[string]int {
		ts, err := c.Templates(KindChar)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int{}
		for _, tpl := range ts {
			if Hamming(tpl.Hash, hash) <= w.cfg.CharThreshold {
				m[tpl.Label]++
			}
		}
		return m
	}
	w.learn(KindChar, "donkey_kong", hash^0b101) // two bits off, as a template of another panel is

	// the select screen agrees, or showed nothing: the caption is not read
	o := &seqOCR{readings: []string{"KING K.\nROOL"}}
	w.SetOCR(o)
	for _, selected := range []string{"", "donkey_kong"} {
		if got := w.checkChar(2, "donkey_kong", selected, crop, hash); got != "donkey_kong" || o.n != 0 {
			t.Errorf("select screen %q: %q after %d OCR calls, want donkey_kong unread", selected, got, o.n)
		}
	}
	// OCR reads nothing: the learned fighter stays, and so does its template
	w.SetOCR(&seqOCR{readings: []string{""}})
	if got := w.checkChar(2, "donkey_kong", "king_k_rool", crop, hash); got != "donkey_kong" {
		t.Errorf("unread caption: %q, want donkey_kong kept", got)
	}
	if m := labels(); m["donkey_kong"] != 1 {
		t.Errorf("unread caption: templates %v, want donkey_kong's kept", m)
	}
	// OCR reads the caption's own fighter, one the select screen only
	// hovered: the learned fighter stays
	w.SetOCR(&seqOCR{readings: []string{"DONKEY\nKONG"}})
	if got := w.checkChar(2, "donkey_kong", "king_k_rool", crop, hash); got != "donkey_kong" {
		t.Errorf("caption read as its learned fighter: %q, want donkey_kong", got)
	}
	// OCR reads King K. Rool: he is taken and Donkey Kong's template goes
	w.SetOCR(&seqOCR{readings: []string{"KING K.\nROOL"}})
	if got := w.checkChar(2, "donkey_kong", "king_k_rool", crop, hash); got != "king_k_rool" {
		t.Errorf("caption read as KING K. ROOL: %q, want king_k_rool", got)
	}
	if m := labels(); m["donkey_kong"] != 0 || m["king_k_rool"] == 0 {
		t.Errorf("templates near the caption %v, want only king_k_rool's", m)
	}
	if lbl, _, ok := w.det.classify(KindChar, hash, w.cfg.CharThreshold); !ok || lbl != "king_k_rool" {
		t.Errorf("the caption now classifies as %q (%v), want king_k_rool", lbl, ok)
	}
}
