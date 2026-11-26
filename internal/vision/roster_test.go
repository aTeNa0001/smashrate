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
