package vision

import (
	"fmt"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// Every card of the victory screens of three or more seen (2026-11-24 and
// 11-25 at home, and the 7-player testdata screens) is read: its port by
// its tab's colour (0 = a CPU's grey) and its placement by its numeral,
// ties included (two 6th; two 4th, then 6th and 7th).
func TestTheVictoryCardsTellEveryPlacement(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, err := NewDetector(config.Default().Vision, c)
	if err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]victoryCards{
		"victory/victory-3p-mii-cards-2p-1p.jpg":                  {3, []int{2, 1}, []int{2, 3}},
		"victory/victory-4p-mii-cards-4p-2p-1p.jpg":               {4, []int{4, 2, 1}, []int{2, 3, 4}},
		"victory/victory-4p-dedede-cards-2p-3p-1p.jpg":            {4, []int{2, 3, 1}, []int{2, 3, 4}},
		"victory/victory-6p-ness-cards-4p-6p-5p-3p-2p.jpg":        {6, []int{4, 6, 5, 3, 2}, []int{2, 3, 4, 5, 6}},
		"victory/victory-7p-ness-tie-cards-6p-4p-5p-7p-2p-3p.jpg": {7, []int{6, 4, 5, 7, 2, 3}, []int{2, 3, 4, 5, 6, 6}},
		"victory/victory-7p-dk.jpg":                               {7, []int{0, 0, 0, 0, 2, 1}, []int{2, 3, 4, 5, 6, 7}},
		"victory/victory-7p-purin.jpg":                            {7, []int{1, 0, 0, 0, 0, 2}, []int{2, 3, 4, 4, 6, 7}},
	} {
		img := Normalize(officeFrame(t, f))
		if !det.IsVictory(img) {
			t.Errorf("%s: not seen as a victory screen", f)
		}
		got, ok := det.readVictoryCards(img)
		if !ok || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: read %+v (%v), want %+v", f, got, ok, want)
		}
	}
	for _, f := range []string{
		"victory/victory-2p-zss.jpg", "victory/victory-2p-hero-card-1p.jpg",
		"victory/not-2p-cards.jpg", "victory/not-2p-ready.jpg", "victory/not-mixed-pages.jpg",
		"roster/css-4p.jpg", "roster/css-7p.jpg",
	} {
		if got, ok := det.readVictoryCards(Normalize(officeFrame(t, f))); ok {
			t.Errorf("%s: read as a victory screen of three or more: %+v", f, got)
		}
	}
}

// The winner's badge shows a person's port; it is only a check.
func TestTheWinnersBadge(t *testing.T) {
	for f, want := range map[string]int{
		"victory/victory-3p-mii-cards-2p-1p.jpg":           3,
		"victory/victory-4p-dedede-cards-2p-3p-1p.jpg":     4,
		"victory/victory-6p-ness-cards-4p-6p-5p-3p-2p.jpg": 1,
	} {
		if got := victoryBadge(Normalize(officeFrame(t, f))); got != want {
			t.Errorf("%s: badge %d, want %d", f, got, want)
		}
	}
}

func TestTheVictoryCardsSeats(t *testing.T) {
	p := func(names ...string) []RosterEntry {
		var r []RosterEntry
		for i, n := range names {
			r = append(r, RosterEntry{Port: i + 1, Name: n, CPU: n == "CPU"})
		}
		return r
	}
	for _, tc := range []struct {
		name   string
		roster []RosterEntry
		cards  []int
		ranks  []int
		badge  int
		want   []int // nil: not settled
	}{
		{"four people", p("a", "b", "c", "d"), []int{2, 3, 1}, []int{2, 3, 4}, 4, []int{4, 2, 3, 1}},
		{"badge unclear", p("a", "b", "c", "d"), []int{2, 3, 1}, []int{2, 3, 4}, 0, []int{4, 2, 3, 1}},
		{"a tie", p("a", "b", "c"), []int{3, 1}, []int{2, 2}, 0, []int{2, 1, 2}},
		{"CPUs lost", p("a", "CPU", "b", "CPU"), []int{0, 3, 0}, []int{2, 3, 4}, 1, []int{1, 2, 3, 4}},
		{"a CPU won", p("CPU", "a", "CPU"), []int{0, 2}, []int{2, 3}, 0, []int{1, 3, 2}},
		{"a card of a port above the seats (an empty seat)", p("a", "b", "c"), []int{4, 1}, []int{2, 3}, 0, nil},
		{"the badge is another port's", p("a", "b", "c"), []int{1, 3}, []int{2, 3}, 3, nil},
		{"a port's card twice (a team battle's colours)", p("a", "b", "c", "d"), []int{2, 2, 1}, []int{2, 2, 4}, 0, nil},
		{"a coloured card on a CPU's seat", p("a", "CPU", "b"), []int{2, 3}, []int{2, 3}, 0, nil},
		{"a grey card and no CPU seated", p("a", "b", "c"), []int{0, 2}, []int{2, 3}, 0, nil},
		{"seats and cards of other counts", p("a", "b", "c", "d"), []int{2, 1}, []int{2, 3}, 0, nil},
	} {
		r := &Reading{FromVictory: true, VictoryCards: tc.cards, VictoryRanks: tc.ranks, VictoryBadge: tc.badge}
		for range tc.roster {
			r.Slots = append(r.Slots, SlotReading{Rank: 1})
		}
		ok := victoryCardRanks(r, tc.roster)
		var got []int
		for _, s := range r.Slots {
			got = append(got, s.Rank)
		}
		switch {
		case tc.want == nil && ok:
			t.Errorf("%s: settled as %v", tc.name, got)
		case tc.want != nil && !ok:
			t.Errorf("%s: not settled", tc.name)
		case ok && fmt.Sprint(got) != fmt.Sprint(tc.want):
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// 2026-12-05 10:15: a 4-player match's victory screen left up until the
// Switch slept, no results screen and no ready page: recorded by hand. It
// is recorded from the victory screen's cards and the select screen.
func TestAFourPlayerMatchTheSwitchSleptOnIsRecordedFromTheVictoryScreen(t *testing.T) {
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	names := []string{"みね", "いけす", "はるか", "かねこ"}
	for _, n := range names {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	css := officeFrame(t, "roster/css-4p.jpg")
	cfg := config.Default().Vision
	if err := TeachPage(c, cfg, css, 0, "", PageSelect, nil, nil, names); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
	w.selFrames = []selFrame{{img: css, at: start}, {img: css, at: start}}
	w.selAt = start
	w.now = steppingClock(start.Add(3*time.Minute), 250*time.Millisecond)
	showVictory(w, officeFrame(t, "victory/victory-4p-dedede-cards-2p-3p-1p.jpg"), 40)
	fallAsleep(t, w)
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	// cards 2P, 3P, 1P: 4P won
	want := map[string]int{"みね": 4, "いけす": 2, "はるか": 3, "かねこ": 1}
	for _, e := range ms[0].Entries {
		if want[e.PlayerName] != e.Rank {
			t.Errorf("P%d %s %d位, want %d位", e.Port, e.PlayerName, e.Rank, want[e.PlayerName])
		}
	}
	if len(ms[0].Entries) != 4 {
		t.Errorf("%d entries, want 4", len(ms[0].Entries))
	}
}
