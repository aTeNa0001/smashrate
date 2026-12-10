package vision

import (
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// the 7-player match of 2026-11-25 17:26-17:31: its select screen, ports
// left to right, and its ready page
var sevenNames = []string{"たいし", "やくしんじ", "はるか", "ソルト", "ようた", "けんちゃな", "おつき"}

// negatives are frames that are neither the select screen nor a ready page.
func negatives(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, g := range []string{"corpus/*.jpg", "victory/*.jpg", "cards/*.jpg", "office/*.jpg", "roster/hud-*.jpg", "roster/vs-*.jpg", "ready/results-*.jpg"} {
		fs, _ := filepath.Glob(filepath.Join("testdata", g))
		for _, f := range fs {
			if !strings.Contains(filepath.Base(f), "ready") {
				out = append(out, f)
			}
		}
	}
	if len(out) < 20 {
		t.Fatalf("negatives: %v", out)
	}
	return out
}

// The select screen's name boxes are found, one per player, whatever the
// player count; no other screen is taken for it.
func TestTheSelectScreenIsFound(t *testing.T) {
	for f, want := range map[string]int{"css-3p.jpg": 3, "css-4p.jpg": 4, "css-7p.jpg": 7} {
		img := officeFrame(t, "roster/"+f)
		if !IsCharacterSelect(img) {
			t.Errorf("%s: not taken for the select screen", f)
		}
		if got := len(nameBoxes(img)); got != want {
			t.Errorf("%s: %d name boxes, want %d", f, got, want)
		}
	}
	// 6P's box is half under a cursor here: placed from the spacing
	if n := len(nameBoxes(officeFrame(t, "roster/css-6p.jpg"))); n != 6 {
		t.Errorf("css-6p.jpg: %d name boxes, want 6", n)
	}
	// and only that box is not to be read
	for f, want := range map[string][]bool{
		"css-6p.jpg": {false, false, false, false, false, true},
		"css-7p.jpg": {false, false, false, false, false, false, false},
	} {
		_, hidden := findNameBoxes(officeFrame(t, "roster/"+f))
		if fmt.Sprint(hidden) != fmt.Sprint(want) {
			t.Errorf("%s: hidden %v, want %v", f, hidden, want)
		}
	}
	for _, f := range negatives(t) {
		img, _ := OpenFiles(f).Next()
		if IsCharacterSelect(img) {
			t.Errorf("%s taken for the select screen", f)
		}
	}
}

// The fighter names over the portraits resolve to characters, with one
// kana misread; a Mii's own name resolves to nothing.
func TestFighterNamesResolve(t *testing.T) {
	for text, want := range map[string]string{
		"ネス": "ness", "キングクルール": "king_k_rool", "キングクルー儿": "king_k_rool", "勇者": "hero",
		"ロボット": "rob", "セフィロス": "sephiroth", "うつでし3号": "", "うつでし": "", "": "",
	} {
		if got := resolveFighter(text); got != want {
			t.Errorf("%q resolved to %q, want %q", text, got, want)
		}
	}
}

// The ready page is read column by column with no template taught, also
// with a column still on the detail page; no other screen is taken for it.
func TestTheReadyPageIsReadColumnByColumn(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, _ := NewDetector(config.Default().Vision, c)
	for f, want := range map[string][]int{
		"ready-4p.jpg":              {4, 2, 1, 3},
		"ready-6p.jpg":              {1, 6, 3, 2, 5, 4},
		"ready-6p-one-detail-b.jpg": {1, 6, 5, 2, 4, 3}, // 3P on the detail page: the one placement left
		"ready-7p-tie.jpg":          {1, 6, 6, 3, 4, 2, 5},
		"ready-6p-one-detail.jpg":   {0, 4, 3, 0, 6, 5}, // 1P's numeral unread on this frame, 4P on the detail page
	} {
		r, ok := det.Detect(officeFrame(t, "ready/"+f))
		if !ok || r.Page != PageReady || r.Players != len(want) {
			t.Errorf("%s: not read as the %d-player ready page: %+v", f, len(want), r)
			continue
		}
		for i, s := range r.Slots {
			if s.Rank != want[i] {
				t.Errorf("%s P%d: placement %d, want %d", f, i+1, s.Rank, want[i])
			}
		}
	}
	for _, f := range append(negatives(t), "testdata/roster/css-7p.jpg", "testdata/roster/css-4p.jpg") {
		img, _ := OpenFiles(f).Next()
		if r, ok := det.detectReadyColumns(img); ok {
			t.Errorf("%s taken for a %d-player ready page", f, r.Players)
		}
	}
}

// 2026-11-25 17:31: seven players, the results screen mashed through, the
// ready page on screen for seconds. The ports' names come from the select
// screen seen before the match, the placements from the ready page.
func TestAMatchSeenOnlyOnTheReadyPageIsRecorded(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	css := officeFrame(t, "roster/css-7p.jpg")
	// the name boxes as learned on an earlier select screen (no OCR here)
	for i, box := range nameBoxes(css) {
		if _, err := c.GetOrCreatePlayer(sevenNames[i]); err != nil {
			t.Fatal(err)
		}
		if err := c.AddTemplate(KindRosterName, sevenNames[i], boxHash(css, box)); err != nil {
			t.Fatal(err)
		}
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 25, 17, 26, 0, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	step := func(img image.Image, n int) {
		for i := 0; i < n; i++ {
			w.Process(img)
			at = at.Add(time.Second)
		}
	}
	step(css, 5)
	step(officeFrame(t, "roster/vs-6p.jpg"), 2)
	step(officeFrame(t, "roster/hud-6p.jpg"), 60)
	step(officeFrame(t, "ready/results-7p-mixed.jpg"), 3)
	step(officeFrame(t, "ready/ready-7p-tie.jpg"), 4)
	step(officeFrame(t, "roster/hud-6p.jpg"), 2)
	w.Flush()
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	want := map[int]struct {
		name string
		rank int
	}{1: {"たいし", 1}, 2: {"やくしんじ", 6}, 3: {"はるか", 6}, 4: {"ソルト", 3}, 5: {"ようた", 4}, 6: {"けんちゃな", 2}, 7: {"おつき", 5}}
	for _, e := range ms[0].Entries {
		if wt := want[e.Port]; e.PlayerName != wt.name || e.Rank != wt.rank {
			t.Errorf("P%d: %s %d位, want %s %d位", e.Port, e.PlayerName, e.Rank, wt.name, wt.rank)
		}
	}
	if len(ms[0].Entries) != 7 || !ms[0].Rated {
		t.Errorf("entries %d rated %v", len(ms[0].Entries), ms[0].Rated)
	}
}

// Without a select screen before it, a ready page alone records nothing
// and says why.
func TestAReadyPageWithoutTheSelectScreenIsNotRecorded(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	w, _ := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	at := time.Date(2026, 11, 25, 17, 31, 0, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	for i := 0; i < 4; i++ {
		w.Process(officeFrame(t, "ready/ready-7p-tie.jpg"))
		at = at.Add(time.Second)
	}
	w.Flush()
	if ms, _ := newestFirst(c); len(ms) != 0 {
		t.Fatalf("recorded %d matches with nobody named", len(ms))
	}
	if msg := w.Status().LastMessage; !strings.Contains(msg, "キャラ選択画面") {
		t.Errorf("message %q", msg)
	}
}

// What shows of a name box under a cursor names a known player only when
// it starts exactly one known name.
func TestAHiddenBoxNamesOnlyAKnownPlayer(t *testing.T) {
	names := []string{"けんちゃな", "はるか", "はるき", "たいし"}
	for text, want := range map[string]string{"けん": "けんちゃな", "けんちゃな": "けんちゃな", "はる": "", "た": "", "ゆうた": ""} {
		if got := uniquePrefix(text, names); got != want {
			t.Errorf("%q named %q, want %q", text, got, want)
		}
	}
}

// 2026-11-26 21:00: six players, a newcomer (やぶにき) among them, 3P's
// cursor cutting 4P's box short. The box spacing came out wrong, 2P-6P were
// all taken for boxes under cursors, and the match went unrecorded.
func TestACursorCuttingABoxShortHidesNoOtherBox(t *testing.T) {
	want := map[string][]bool{
		"default-tag":    {false, false, false, false, false, false},
		"own-cursor":     {false, false, false, false, false, true},
		"named":          {false, false, false, false, false, false},
		"other-cursor":   {false, false, false, false, false, true},
		"ready-to-fight": {false, false, true, false, false, false},
	}
	for f, w := range want {
		_, hid := findNameBoxes(officeFrame(t, "roster/css-6p-"+f+".jpg"))
		if !slices.Equal(hid, w) {
			t.Errorf("%s: hidden %v, want %v", f, hid, w)
		}
	}
}

var tonightsSix = []string{"ソルト", "みね", "ゆうちゃん", "おつき", "はるか", "やぶにき"}

func TestTheNewcomersSixPlayerMatchIsRecorded(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	named := officeFrame(t, "roster/css-6p-named.jpg")
	for i, box := range nameBoxes(named) {
		if _, err := c.GetOrCreatePlayer(tonightsSix[i]); err != nil {
			t.Fatal(err)
		}
		if err := c.AddTemplate(KindRosterName, tonightsSix[i], boxHash(named, box)); err != nil {
			t.Fatal(err)
		}
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 26, 20, 55, 24, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	step := func(img image.Image, n int) {
		for i := 0; i < n; i++ {
			w.Process(img)
			at = at.Add(time.Second)
		}
	}
	for _, f := range []string{"default-tag", "own-cursor", "named", "named", "other-cursor", "ready-to-fight"} {
		step(officeFrame(t, "roster/css-6p-"+f+".jpg"), 1)
	}
	step(officeFrame(t, "roster/hud-6p.jpg"), 60)
	step(officeFrame(t, "ready/ready-6p-b.jpg"), 4)
	step(officeFrame(t, "roster/hud-6p.jpg"), 2)
	w.Flush()
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	ranks := []int{6, 1, 2, 5, 3, 4}
	for _, e := range ms[0].Entries {
		if e.PlayerName != tonightsSix[e.Port-1] || e.Rank != ranks[e.Port-1] {
			t.Errorf("P%d: %s %d位, want %s %d位", e.Port, e.PlayerName, e.Rank, tonightsSix[e.Port-1], ranks[e.Port-1])
		}
	}
}

// 2026-11-27 00:10: four players with 1P and 4P empty, おつき having left
// the select screen near its end, and the results screen skipped. The empty
// 4P seat ended the row of boxes as a hole (the select screen refused), and
// the frames kept from before おつき left showed five players: the ready
// page's four placements went unrecorded.
func TestAFourPlayerMatchWithAnEmptySeatIsRecordedFromTheReadyPage(t *testing.T) {
	four := []string{"ソルト", "はるか", "いけす", "かねこ"}
	c, _ := core.Open(":memory:")
	defer c.Close()
	seated := officeFrame(t, "roster/css-4p-empty-seat.jpg")
	if n := len(nameBoxes(seated)); n != 4 {
		t.Fatalf("%d name boxes with 1P and 4P empty, want 4", n)
	}
	before := officeFrame(t, "roster/css-5p-before-one-left.jpg")
	learn := func(img image.Image, i int, name string) {
		t.Helper()
		if _, err := c.GetOrCreatePlayer(name); err != nil {
			t.Fatal(err)
		}
		if err := c.AddTemplate(KindRosterName, name, boxHash(img, nameBoxes(img)[i])); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range four {
		learn(seated, i, name)
	}
	learn(before, 2, "おつき")
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 27, 0, 5, 10, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	step := func(img image.Image, n int) {
		for i := 0; i < n; i++ {
			w.Process(img)
			at = at.Add(time.Second)
		}
	}
	step(before, 3)
	step(seated, 2)
	step(officeFrame(t, "roster/hud-4p.jpg"), 60)
	step(officeFrame(t, "ready/ready-4p-b.jpg"), 4)
	step(officeFrame(t, "roster/hud-4p.jpg"), 2)
	w.Flush()
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	ranks := []int{1, 4, 2, 3}
	if len(ms[0].Entries) != 4 {
		t.Fatalf("%d entries, want 4", len(ms[0].Entries))
	}
	for _, e := range ms[0].Entries {
		if e.PlayerName != four[e.Port-1] || e.Rank != ranks[e.Port-1] {
			t.Errorf("P%d: %s %d位, want %s %d位", e.Port, e.PlayerName, e.Rank, four[e.Port-1], ranks[e.Port-1])
		}
	}
}

// 2026-11-28 22:20, six players: いけす Dedede, みね a Mii, やくしんじ Samus,
// たあしい and りょっぴ King K. Rool (two colours), ゆうちゃん Dark Pit. OCR
// read two fighters' names out of six that evening; the portraits are
// taught once (from the READY TO FIGHT frame) and known on another frame.
var tonightsFighters = []string{"king_dedede", "", "samus", "king_k_rool", "king_k_rool", "dark_pit"}

func TestTheSelectScreenKnowsTaughtPortraits(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	ready, earlier := officeFrame(t, "roster/css-6p-portraits-ready.jpg"), officeFrame(t, "roster/css-6p-portraits.jpg")
	if err := TeachPage(c, config.Default().Vision, ready, 0, "", PageSelect, tonightsFighters, nil, nil); err != nil {
		t.Fatal(err)
	}
	// 1P's portrait is still fading in on the earlier frame: nothing to teach
	if err := TeachPage(c, config.Default().Vision, earlier, 0, "", PageSelect, []string{"king_dedede", "", "", "", "", ""}, nil, nil); err == nil {
		t.Error("taught a portrait still fading in")
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// 2s earlier: 4P in another colour, 1P still fading in. 5P and 6P are
	// known, and so is 3P's Samus: its box is under a cursor on both frames
	// and placed from the others' spacing, 17 px and 22 px left of where it
	// is until the boxes' edges were taken where they are (2026-12-11), so
	// the two portraits were not the same picture.
	got := w.readRoster([]image.Image{earlier}, nil, 0)
	if len(got) != 6 {
		t.Fatalf("%d players, want 6", len(got))
	}
	want := []string{"", "", "samus", "", "king_k_rool", "dark_pit"}
	for i, e := range got {
		if e.Char != want[i] {
			t.Errorf("P%d read as %q, want %q", i+1, e.Char, want[i])
		}
	}
	// 2026-11-26's six: ゆうちゃん's Dark Pit (another colour) is known, no
	// one else is taken for one of tonight's, and おまかせ's question mark
	// is no portrait at all (the results would teach it as whoever it
	// picked)
	img := officeFrame(t, "roster/css-6p-named.jpg")
	for i, box := range nameBoxes(img) {
		h, ok := portraitHash(img, box)
		if i == 5 {
			if ok {
				t.Error("おまかせ taken for a portrait")
			}
			continue
		}
		k, hit := "", false
		if ok {
			k, hit = w.det.classifyPortrait(h)
		}
		if hit != (i == 2) || (hit && k != "dark_pit") {
			t.Errorf("11-26 P%d: read %v as %q", i+1, hit, k)
		}
	}
}

// A fighter's name read twice teaches its portrait: the next time the
// portrait alone names it.
func TestAFighterReadOnceIsKnownByItsPortrait(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	ready := officeFrame(t, "roster/css-6p-portraits-ready.jpg")
	w, _ := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	w.SetOCR(constantOCR("ブラックピット"))
	box := nameBoxes(ready)[5]
	crop := Crop(ready, fighterCrop(ready, box))
	h, ok := portraitHash(ready, box)
	if !ok {
		t.Fatal("6P's portrait taken for an empty box")
	}
	if k := w.rosterFighter([]image.Image{crop, crop}, []uint64{h, h}, []bool{true, true}); k != "dark_pit" {
		t.Fatalf("6P's name read as %q", k)
	}
	w.SetOCR(nil)
	got := w.readRoster([]image.Image{ready}, nil, 0)
	if got[5].Char != "dark_pit" {
		t.Errorf("6P read as %q from the portrait, want dark_pit", got[5].Char)
	}
	if got[1].Char != "" {
		t.Errorf("2P (a Mii, never read) read as %q", got[1].Char)
	}
}

// 2026-11-28: ゆげどおしをまたあか's name-tag templates took たあしい's and
// ゆうちゃん's tags on the results screen; the select screen and OCR named
// them right every match, and the wrong templates stayed. Two readers
// against one template: the template is forgotten, the tag learned as the
// person it is.
func TestATagTemplateOverruledByTheSelectScreenAndOCRIsForgotten(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"ゆげどおしをまたあか", "たあしい"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	const tag, own = uint64(0x0f0f33cc0f0f33cc), ^uint64(0x0f0f33cc0f0f33cc)
	_ = c.AddTemplate(KindName, "ゆげどおしをまたあか", tag^1) // learned from たあしい's tag
	_ = c.AddTemplate(KindName, "ゆげどおしをまたあか", own)   // their own tag
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(constantOCR("たあしい"))
	crop := []image.Image{image.NewRGBA(image.Rect(0, 0, 40, 12))}
	name, _ := w.checkRoster(SlotReading{Port: 4}, "ゆげどおしをまたあか", false, RosterEntry{Port: 4, Name: "たあしい"}, crop, []uint64{tag})
	if name != "たあしい" {
		t.Fatalf("got %q, want たあしい", name)
	}
	if lbl, _, ok := w.det.classify(KindName, tag, w.cfg.NameThreshold); !ok || lbl != "たあしい" {
		t.Errorf("たあしい's tag now reads as %q (%v)", lbl, ok)
	}
	if lbl, _, ok := w.det.classify(KindName, own, w.cfg.NameThreshold); !ok || lbl != "ゆげどおしをまたあか" {
		t.Errorf("ゆげどおしをまたあか's own tag now reads as %q (%v): forgotten too", lbl, ok)
	}
}

// constantOCR reads every image as the same text.
type constantOCR string

func (constantOCR) Name() string                                        { return "constant" }
func (o constantOCR) Recognize(image.Image) (string, error)             { return string(o), nil }
func (o constantOCR) RecognizeLang(image.Image, string) (string, error) { return string(o), nil }

// 2026-11-26 23:49 (#39): the results screen was up for one frame, its
// panels still sliding in, the placement numerals standing over the tags.
// はるか's panel, raised, read as a grey CPU panel and かねこ's tag, cut
// short, matched ゆげどおしをまたあか's; the match was recorded as a CPU match
// with ゆげどおしをまたあか in it. The select screen had all five right: a
// column it names otherwise is taken from it unless OCR of the results tag
// backs the results screen (here OCR reads はるか wherever it looks).
func TestTheSelectScreenOverrulesATagReadOnASlidingPanel(t *testing.T) {
	five := []string{"ソルト", "はるか", "おつき", "いけす", "かねこ"}
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	results := officeFrame(t, "office/results-5p-sliding-in.jpg")
	if err := Teach(c, cfg, officeFrame(t, "office/results-5p.jpg"), 5, "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	named := officeFrame(t, "roster/css-5p-named.jpg")
	boxes := nameBoxes(named)
	if len(boxes) != len(five) {
		t.Fatalf("%d name boxes on the select screen, want %d", len(boxes), len(five))
	}
	for i, box := range boxes {
		if _, err := c.GetOrCreatePlayer(five[i]); err != nil {
			t.Fatal(err)
		}
		if err := c.AddTemplate(KindRosterName, five[i], boxHash(named, box)); err != nil {
			t.Fatal(err)
		}
	}
	// the template かねこ's cut tag matched live
	if _, err := c.GetOrCreatePlayer("ゆげどおしをまたあか"); err != nil {
		t.Fatal(err)
	}
	det, err := NewDetector(cfg, c)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := det.Detect(Normalize(results))
	if !ok {
		t.Fatal("the results frame is not recognised")
	}
	if err := c.AddTemplate(KindName, "ゆげどおしをまたあか", r.Slots[4].NameHash); err != nil {
		t.Fatal(err)
	}
	if !r.Slots[1].Placeholder {
		t.Logf("はるか's raised panel no longer reads as a CPU (%s)", r.Key())
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(constantOCR("はるか"))
	at := time.Date(2026, 11, 26, 23, 45, 11, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	step := func(img image.Image, n int) {
		for i := 0; i < n; i++ {
			w.Process(img)
			at = at.Add(time.Second)
		}
	}
	step(officeFrame(t, "roster/css-5p-hovering.jpg"), 3)
	step(named, 3)
	step(officeFrame(t, "roster/css-5p-ready-to-fight.jpg"), 1)
	step(officeFrame(t, "roster/hud-5p.jpg"), 60)
	step(results, 1)
	step(officeFrame(t, "ready/ready-5p.jpg"), 4)
	step(officeFrame(t, "roster/hud-5p.jpg"), 2)
	w.Flush()
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	if !ms[0].Rated {
		t.Error("recorded as a CPU match")
	}
	ranks := []int{1, 5, 4, 2, 3}
	for _, e := range ms[0].Entries {
		if e.PlayerName != five[e.Port-1] || e.Rank != ranks[e.Port-1] {
			t.Errorf("P%d: %s %d位, want %s %d位", e.Port, e.PlayerName, e.Rank, five[e.Port-1], ranks[e.Port-1])
		}
	}
}

// 2026-11-27 22:25-22:44: みね and いけす played six matches; the select
// screen came up between them every time (fighters changed), but its two
// wide panels put the name boxes higher than with three or more players,
// the boxes were not found, and five of the matches, seen only on the
// ready page, went unrecorded.
func TestTwoPlayersWideNameBoxesAreFound(t *testing.T) {
	img := officeFrame(t, "roster/css-2p-wide.jpg")
	if !IsCharacterSelect(img) {
		t.Fatal("the two-player select screen is not recognised")
	}
	boxes, hidden := findNameBoxes(img)
	if len(boxes) != 2 || hidden[0] || hidden[1] {
		t.Fatalf("boxes %v hidden %v, want two uncovered", boxes, hidden)
	}
	w := img.Bounds().Dx()
	for i, want := range []float64{0.35, 0.83} {
		mid := float64(boxes[i].Min.X+boxes[i].Max.X) / 2 / float64(w)
		if mid < want-0.04 || mid > want+0.04 {
			t.Errorf("box %d centred at %.2f of the width, want about %.2f", i+1, mid, want)
		}
	}
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	if err := TeachPage(c, cfg, img, 0, "", PageSelect, nil, nil, []string{"みね", "いけす"}); err == nil {
		t.Fatal("taught a player nobody registered")
	}
	for _, name := range []string{"みね", "いけす"} {
		if _, err := c.GetOrCreatePlayer(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := TeachPage(c, cfg, img, 0, "", PageSelect, nil, nil, []string{"みね"}); err == nil {
		t.Fatal("taught two boxes from one name")
	}
	if err := TeachPage(c, cfg, img, 0, "", PageSelect, nil, nil, []string{"みね", "いけす"}); err != nil {
		t.Fatal(err)
	}
	wt, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := wt.readRoster([]image.Image{img, img}, nil, 2)
	if len(r) != 2 || r[0].Name != "みね" || r[1].Name != "いけす" {
		t.Fatalf("roster %+v, want みね and いけす", r)
	}
}

// 1P had the colour menu open over their name box (「カラー4」) on every
// settled select frame, so they showed 2 boxes; only the "READY TO FIGHT"
// frame, kept by port, showed all 3 (2026-12-07 23:26, a 3-player match not
// recorded). With the match's count known, that frame names them.
func TestAColourMenuToTheEndIsReadFromTheReadyToFightFrame(t *testing.T) {
	menu := officeFrame(t, "roster/css-3p-colour-menu.jpg")
	ready := officeFrame(t, "roster/css-3p-colour-menu-ready.jpg")
	if n := len(nameBoxes(menu)); n != 2 {
		t.Fatalf("%d name boxes with 1P's colour menu open, want 2", n)
	}
	names := []string{"あへ・っく", "みね", "ソルト"}
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range names {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default().Vision
	if err := TeachPage(c, cfg, ready, 0, "", PageSelect, nil, nil, names); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	frames := []image.Image{menu, menu, menu, menu}
	uncovered := [][]image.Image{{ready}, {ready}, {ready}}
	if r := w.readRoster(frames, uncovered, 0); len(r) != 2 {
		t.Fatalf("without the match's count: %d players, want the 2 the frames show", len(r))
	}
	r := w.readRoster(frames, uncovered, 3)
	if len(r) != 3 {
		t.Fatalf("%d players, want 3", len(r))
	}
	for i, n := range names {
		if r[i].Name != n {
			t.Errorf("P%d %q, want %q", i+1, r[i].Name, n)
		}
	}
}

// A results tag that reads as nobody (2026-11-27: a one-letter tag, "あ",
// read as nothing on every frame) is the person the select screen named
// there; it used to be kept as nobody, and the match was not recorded.
func TestAnUnreadTagIsTheSelectScreensPerson(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(constantOCR(""))
	name, placeholder := w.checkRoster(SlotReading{Port: 2}, "", false, RosterEntry{Port: 2, Name: "すがおー"}, nil, nil)
	if name != "すがおー" || placeholder {
		t.Fatalf("got %q (placeholder %v), want すがおー", name, placeholder)
	}
	// a tag read as someone else still needs OCR to back the select screen
	name, _ = w.checkRoster(SlotReading{Port: 2}, "たあしい", false, RosterEntry{Port: 2, Name: "すがおー"}, nil, nil)
	if name != "すがおー" {
		t.Fatalf("got %q, want すがおー (OCR backs neither)", name)
	}
	// a tag taken for a CPU's: the person when OCR reads nothing on it
	// (「あ」's, #60 and #61), a CPU when it reads a CPU's text
	crop := []image.Image{image.NewRGBA(image.Rect(0, 0, 40, 12))}
	name, placeholder = w.checkRoster(SlotReading{Port: 2}, "", true, RosterEntry{Port: 2, Name: "あ"}, crop, nil)
	if name != "あ" || placeholder {
		t.Fatalf("got %q (placeholder %v), want あ", name, placeholder)
	}
	w.SetOCR(constantOCR("CPU"))
	name, placeholder = w.checkRoster(SlotReading{Port: 2}, "", true, RosterEntry{Port: 2, Name: "あ"}, crop, nil)
	if name != "" || !placeholder {
		t.Fatalf("got %q (placeholder %v), want the CPU kept", name, placeholder)
	}
}

// 2026-11-29 21:08: one second before the match 5P opened the name list
// and picked やくしんじ over みね, the name the box had shown all along. The
// frames the roster was read from were a second older: the match (seen on
// the ready page only) was recorded with みね in his place.
var pickedSix = []string{"ソルト", "おつき", "やぶにき", "ゆうちゃん", "やくしんじ", "けんちゃな"}

func TestANameListOpenedOverABoxIsOnlyReadAfterItCloses(t *testing.T) {
	before, list, picked := officeFrame(t, "roster/css-6p-name-before.jpg"), officeFrame(t, "roster/css-6p-name-list.jpg"), officeFrame(t, "roster/css-6p-name-picked.jpg")
	bx := nameBoxes(before)
	if len(bx) != 6 {
		t.Fatalf("%d name boxes, want 6", len(bx))
	}
	for i, box := range bx {
		cx := (box.Min.X + box.Max.X) / 2
		if got := nameListOver(list, cx); got != (i == 4) {
			t.Errorf("P%d: name list open %v on the list frame", i+1, got)
		}
		for _, img := range []image.Image{before, picked} {
			if nameListOver(img, cx) {
				t.Errorf("P%d: a name list seen with none open", i+1)
			}
		}
	}
	// it is looked for over the name boxes of select screens only: none on
	// any other select screen kept
	css, _ := filepath.Glob("testdata/roster/css-*.jpg")
	for _, f := range css {
		if strings.Contains(f, "name-list") {
			continue
		}
		img, _ := OpenFiles(f).Next()
		for i, box := range nameBoxes(img) {
			if nameListOver(img, (box.Min.X+box.Max.X)/2) {
				t.Errorf("%s: a name list seen over P%d", f, i+1)
			}
		}
	}
	// and the frame after it closed, 5P under its cursor, is the select
	// screen with its six boxes
	if n := len(nameBoxes(picked)); n != 6 {
		t.Errorf("%d name boxes after the list closed, want 6", n)
	}

	run := func(t *testing.T, o ocr.Engine) []core.Match {
		c, _ := core.Open(":memory:")
		t.Cleanup(func() { c.Close() })
		was := append(slices.Clone(pickedSix[:4]), "みね", pickedSix[5])
		for i, box := range bx {
			if _, err := c.GetOrCreatePlayer(was[i]); err != nil {
				t.Fatal(err)
			}
			if err := c.AddTemplate(KindRosterName, was[i], boxHash(before, box)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.GetOrCreatePlayer("やくしんじ"); err != nil {
			t.Fatal(err)
		}
		w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if o != nil {
			w.SetOCR(o)
		}
		at := time.Date(2026, 11, 29, 21, 7, 50, 0, time.Local)
		w.SetClock(func() time.Time { return at })
		step := func(img image.Image, n int) {
			for i := 0; i < n; i++ {
				w.Process(img)
				at = at.Add(time.Second)
			}
		}
		step(before, 8)
		step(list, 2)
		step(picked, 1)
		step(officeFrame(t, "roster/hud-6p-name-picked.jpg"), 60)
		step(officeFrame(t, "ready/ready-6p-name-picked.jpg"), 4)
		step(officeFrame(t, "roster/hud-6p-name-picked.jpg"), 2)
		w.Flush()
		ms, _ := newestFirst(c)
		for _, m := range ms {
			for _, e := range m.Entries {
				if e.PlayerName == "みね" {
					t.Errorf("recorded P%d as みね, the name 5P changed", e.Port)
				}
			}
		}
		return ms
	}
	// 5P's box is under its cursor on the one frame after: what shows of
	// it ("やく…んじ") names him when OCR reads it
	t.Run("read", func(t *testing.T) {
		ms := run(t, constantOCR("やくしんじ"))
		if len(ms) != 1 {
			t.Fatalf("recorded %d matches, want 1", len(ms))
		}
		ranks := []int{1, 6, 5, 2, 3, 4}
		for _, e := range ms[0].Entries {
			if e.PlayerName != pickedSix[e.Port-1] || e.Rank != ranks[e.Port-1] {
				t.Errorf("P%d: %s %d位, want %s %d位", e.Port, e.PlayerName, e.Rank, pickedSix[e.Port-1], ranks[e.Port-1])
			}
		}
	})
	// and when nothing reads it, 5P is nobody: not recorded
	t.Run("unread", func(t *testing.T) {
		if ms := run(t, nil); len(ms) != 0 {
			t.Errorf("recorded %d matches with 5P unread", len(ms))
		}
	})
}
