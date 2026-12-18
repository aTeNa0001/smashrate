package vision

import (
	"image"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// textsOf lists the select-box text templates learned under a label.
func textsOf(t *testing.T, c *core.Core, label string) []uint64 {
	t.Helper()
	ts, err := c.Templates(KindRosterText)
	if err != nil {
		t.Fatal(err)
	}
	var out []uint64
	for _, tp := range ts {
		if tp.Label == label {
			out = append(out, tp.Hash)
		}
	}
	return out
}

// 2026-12-08..10: the fifth seat was けんちゃな's on the earlier frame and
// いけす's when the match began. Read together, けんちゃな's text was learned
// as いけす's as well (as あへ・っく's was learned as たいし's on 12-15, and
// then named neither of them). Only the newest tag of a seat is read.
func TestASeatThatChangedHandsTeachesOnlyItsNewestTag(t *testing.T) {
	before := Normalize(officeFrame(t, "roster/css-5p-dark-portraits-before.jpg"))
	after := Normalize(officeFrame(t, "roster/css-5p-dark-portraits.jpg"))
	bb, ba := nameBoxes(before), nameBoxes(after)
	if len(bb) != 5 || len(ba) != 5 {
		t.Fatalf("boxes: %d and %d, want 5", len(bb), len(ba))
	}
	old, cur := textHash(before, bb[4]), textHash(after, ba[4])
	if old == 0 || cur == 0 || Hamming(old, cur) <= 2*textThreshold {
		t.Fatalf("the two tags' texts: %016x and %016x", old, cur)
	}
	five := []string{"はるか", "かねこ", "ソルト", "たあしい", "いけす"}
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range append(five, "けんちゃな") {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := TeachPage(c, config.Default().Vision, after, 0, "", PageSelect, nil, nil, five); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := w.ReadRoster([]image.Image{before, after})
	if len(r) != 5 {
		t.Fatalf("roster %+v", r)
	}
	for i, e := range r {
		if e.Name != five[i] {
			t.Errorf("P%d read as %q, want %s", i+1, e.Name, five[i])
		}
	}
	for _, h := range textsOf(t, c, "いけす") {
		if Hamming(h, old) <= textThreshold {
			t.Errorf("けんちゃな's text %016x was learned as いけす's (%016x)", old, h)
		}
	}
	for _, h := range r[4].texts {
		if Hamming(h, cur) > textThreshold {
			t.Errorf("the roster keeps the earlier tag's text %016x for P5: the results screen would learn it too", h)
		}
	}
}

// The frames of a seat, newest first: the ones showing another tag than
// the newest, or no text at all, are left out; with no text anywhere they
// all stay (the box hashes and OCR still have them).
func TestSameTagKeepsTheNewestTagsFrames(t *testing.T) {
	img := func() image.Image { return image.NewRGBA(image.Rect(0, 0, 40, 12)) }
	const a, b = uint64(0x80e1a5eefad3c5c1), uint64(0x80d8c8e48585d7f3) // あへ・っく's and たいし's
	crops := []image.Image{img(), img(), img(), img(), img()}
	c, h, x := sameTag(crops, []uint64{1, 2, 3, 4, 5}, []uint64{0, a, a ^ 7, b, 0})
	if len(c) != 2 || len(h) != 2 || h[0] != 2 || h[1] != 3 || x[0] != a || x[1] != a^7 {
		t.Errorf("kept box hashes %v, texts %x: want the two frames of the newest tag", h, x)
	}
	if c[0] != crops[1] || c[1] != crops[2] {
		t.Error("kept the wrong crops")
	}
	if c, _, _ := sameTag(crops[:2], []uint64{1, 2}, []uint64{0, 0}); len(c) != 2 {
		t.Errorf("no text on any frame: kept %d of 2", len(c))
	}
}

// 2026-12-04 to 12-16 on the live server: たいし's text was stored 29 times
// and あへ・っく's 36, once per match, because a text of someone else's
// lay nearer; and a box hash's guess stored a text one person had under a
// second name. A text is learned once, under one person.
func TestATextIsLearnedOnceAndUnderOnePerson(t *testing.T) {
	const text = uint64(0x80d8c8e48585d7f3)
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"たいし", "はるか", "かねこ"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.AddTemplate(KindRosterText, "たいし", text^0xff00)   // 8 bits away: the same tag on another frame
	_ = c.AddTemplate(KindRosterText, "はるか", text^0x3f0000) // 6 bits away: nearer than たいし's own
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		w.learnText("たいし", text)
	}
	if n := len(textsOf(t, c, "たいし")); n != 1 {
		t.Errorf("たいし has %d text templates, want the 1 already there", n)
	}
	// and the store itself keeps one row per kind, label and hash
	for range 3 {
		_ = c.AddTemplate(KindRosterText, "かねこ", ^text)
	}
	if n := len(textsOf(t, c, "かねこ")); n != 1 {
		t.Errorf("the same hash added 3 times under かねこ: %d rows", n)
	}
}

// A text within a few bits of another person's is theirs: not learned
// under a second name. A default tag's text is in nobody's way.
func TestATextOfAnotherPersonIsNotLearnedUnderASecondName(t *testing.T) {
	const text = uint64(0x80e1a5eefad3c5c1)
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"あへ・っく", "たいし", "りょっぴ"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.AddTemplate(KindRosterText, "あへ・っく", text)
	_ = c.AddTemplate(KindRosterText, PlaceholderLabel, ^text)
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.learnText("たいし", text)
	w.learnText("りょっぴ", text^1)
	if a, b := textsOf(t, c, "たいし"), textsOf(t, c, "りょっぴ"); len(a)+len(b) != 0 {
		t.Errorf("あへ・っく's text learned under たいし %x and りょっぴ %x", a, b)
	}
	if groups, err := TextConflicts(c); err != nil || len(groups) != 0 {
		t.Errorf("conflicts %v (%v), want none", groups, err)
	}
	w.learnText("たいし", ^text^1)
	if got := textsOf(t, c, "たいし"); len(got) != 1 {
		t.Errorf("a text beside a default tag's: たいし has %x, want it learned", got)
	}
}

// What the live database held on 2026-12-17: the 2-player screen's first
// box is みね's, its text stored as すがおー's. `vision texts` lists it, and
// teaching the box as みね's forgets the other name.
func TestTeachingABoxForgetsItsTextUnderAnotherName(t *testing.T) {
	img := Normalize(officeFrame(t, "roster/css-2p-wide.jpg"))
	boxes := nameBoxes(img)
	if len(boxes) != 2 {
		t.Fatalf("%d boxes, want 2", len(boxes))
	}
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"みね", "いけす", "すがおー"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	text := textHash(img, boxes[0])
	_ = c.AddTemplate(KindRosterText, "すがおー", text)
	_ = c.AddTemplate(KindRosterText, "すがおー", 0x00ecfcd71fdc2cac) // their own
	_ = c.AddTemplate(KindRosterText, "みね", text^3)
	groups, err := TextConflicts(c)
	if err != nil || len(groups) != 1 || len(groups[0]) != 2 || groups[0][0].Label != "すがおー" || groups[0][1].Label != "みね" {
		t.Fatalf("conflicts %+v (%v), want one of すがおー and みね", groups, err)
	}
	if err := TeachPage(c, config.Default().Vision, img, 0, "", PageSelect, nil, nil, []string{"みね", "いけす"}); err != nil {
		t.Fatal(err)
	}
	if got := textsOf(t, c, "すがおー"); len(got) != 1 || got[0] != 0x00ecfcd71fdc2cac {
		t.Errorf("すがおー's texts after the teach: %x, want their own only", got)
	}
	if groups, _ := TextConflicts(c); len(groups) != 0 {
		t.Errorf("conflicts after the teach: %+v", groups)
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := w.ReadRoster([]image.Image{img}); len(r) != 2 || r[0].Name != "みね" || r[1].Name != "いけす" {
		t.Errorf("roster %+v, want みね and いけす", r)
	}
	lines, err := DescribeTexts(c, img)
	if err != nil || len(lines) != 2 {
		t.Fatalf("DescribeTexts: %v (%v)", lines, err)
	}
}
