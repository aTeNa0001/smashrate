package vision

import (
	"strings"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// hudNamesOf are the names on the testdata HUD frames, left to right.
var hudNamesOf = map[string][]string{
	"hud-2p.jpg":        {"あへ・っく", "けんちゃな"},
	"hud-6p.jpg":        {"たいし", "やくしんじ", "はるか", "ソルト", "ようた", "けんちゃな"},
	"hud-6p-emblem.jpg": {"たいし", "やくしんじ", "はるか", "ソルト", "ようた", ""}, // 6P's label over a bright backdrop
	"hud-7p.jpg":        {"たいし", "やくしんじ", "はるか", "ソルト", "ようた", "けんちゃな", "おつき"},
	"hud-8p.jpg":        {"ようた", "たあしい", "ソルト", "はるか", "かねこ", "けんちゃな", "あへ・っく", "たいし"},
}

// One person's name on the HUD hashes near itself across player counts,
// different people's far apart.
func TestHUDNamesTellPeopleApart(t *testing.T) {
	type label struct {
		who, where string
		h          uint64
	}
	var all []label
	for f, names := range hudNamesOf {
		img := officeFrame(t, "hud/"+f)
		for i, who := range names {
			if who == "" {
				continue
			}
			h := hudNameHash(img, len(names), i)
			if h == 0 {
				t.Errorf("%s: P%d's name (%s) not found", f, i+1, who)
				continue
			}
			all = append(all, label{who, f, h})
		}
	}
	for a := range all {
		for b := a + 1; b < len(all); b++ {
			d := Hamming(all[a].h, all[b].h)
			same := all[a].who == all[b].who
			if same && d > 12 || !same && d < 18 {
				t.Errorf("%s (%s) and %s (%s): %d bits apart", all[a].who, all[a].where, all[b].who, all[b].where, d)
			}
		}
	}
}

// hudLooksOf is k looks at one frame's HUD a second apart.
func hudLooksOf(t *testing.T, w *Watcher, f string, n, k int) []hudLook {
	t.Helper()
	img := officeFrame(t, "hud/"+f)
	w.hudLooks = nil
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.Local)
	for j := 0; j < k; j++ {
		w.noteHUDNames(img, at.Add(time.Duration(j)*time.Second))
	}
	return w.hudLooksAfter(at.Add(-time.Second), at.Add(time.Hour))[n]
}

// A port the select screen left unnamed (a cursor over its box on every
// frame: superpc-139) is named from the HUD of the match, once that
// person's HUD name has been learned from a match recorded before.
func TestAPortUnnamedOnTheSelectScreenIsNamedFromTheHUD(t *testing.T) {
	w := hudWatcher(t)
	names := hudNamesOf["hud-6p.jpg"]
	var in core.MatchInput
	for i, n := range names {
		in.Entries = append(in.Entries, core.EntryInput{Player: n, Port: i + 1, Rank: i + 1})
	}
	in.Entries[3] = core.EntryInput{Player: core.CPUName, Port: 4, Rank: 4, CPU: true}
	w.learnHUDNames(in, hudLooksOf(t, w, "hud-6p.jpg", 6, 3))
	learned, _ := w.core.Templates(KindHUDName)
	if len(learned) != 5 {
		t.Fatalf("learned %d HUD names, want 5 (a CPU's is not learned): %+v", len(learned), learned)
	}

	// the next match: 2P unnamed on the select screen, 4P a CPU
	looks := hudLooksOf(t, w, "hud-6p-emblem.jpg", 6, 3)
	roster := func() []RosterEntry {
		var r []RosterEntry
		for i, n := range hudNamesOf["hud-6p-emblem.jpg"] {
			r = append(r, RosterEntry{Port: i + 1, Name: n})
		}
		r[1].Name = ""
		r[3] = RosterEntry{Port: 4, CPU: true}
		r[5].Name = "けんちゃな"
		return r
	}
	r := roster()
	w.nameFromHUD(r, looks)
	if r[1].Name != "やくしんじ" {
		t.Errorf("2P read as %q, want やくしんじ", r[1].Name)
	}
	if !r[3].CPU || r[3].Name != "" {
		t.Errorf("the CPU on 4P became %+v", r[3])
	}

	// someone seated elsewhere is not named twice
	r = roster()
	r[0].Name = "やくしんじ"
	w.nameFromHUD(r, looks)
	if r[1].Name != "" {
		t.Errorf("2P read as %q, though やくしんじ sits on 1P", r[1].Name)
	}

	// too few looks at the HUD: nothing
	r = roster()
	w.nameFromHUD(r, looks[:2])
	if r[1].Name != "" {
		t.Errorf("2P read as %q from two looks", r[1].Name)
	}

	// a HUD name never learned, and no OCR: nothing
	w2 := hudWatcher(t)
	r = roster()
	w2.nameFromHUD(r, looks)
	if r[1].Name != "" {
		t.Errorf("2P read as %q with nothing learned", r[1].Name)
	}
}

// The labels kept for a match are those after its select screen and
// before its results; and the knock-out zoom adds no look at 3 to 8
// players (it can pass for the 2-player HUD: such looks are outvoted by
// the match's own, see hudConsensus).
func TestHUDLooksAreTheMatchs(t *testing.T) {
	w := hudWatcher(t)
	img := officeFrame(t, "hud/hud-7p.jpg")
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.Local)
	for j := 0; j < 10; j++ {
		w.noteHUDNames(img, at.Add(time.Duration(j)*time.Second))
	}
	w.noteHUDNames(officeFrame(t, "hud/hud-6p-ko-zoom.jpg"), at.Add(20*time.Second))
	got := w.hudLooksAfter(at.Add(3500*time.Millisecond), at.Add(8500*time.Millisecond))
	if len(got[7]) != 5 {
		t.Errorf("%d looks at 7 players between the select screen and the results, want 5", len(got[7]))
	}
	for n, ls := range w.hudLooks {
		for _, l := range ls {
			if n >= 3 && l.at.After(at.Add(10*time.Second)) {
				t.Errorf("the knock-out zoom gave a look at %d players", n)
			}
		}
	}
	var lines []string
	for i := range hudNamesOf["hud-7p.jpg"] {
		if _, support, crops := hudConsensus(got[7], i); support != 5 || len(crops) != 5 {
			lines = append(lines, "P"+string(rune('1'+i)))
		}
	}
	if len(lines) > 0 {
		t.Errorf("not every look agreed on %s", strings.Join(lines, ", "))
	}
}
