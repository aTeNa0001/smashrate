package vision

import (
	"image"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// The runner-up's card on the 2-player victory screens seen live (both 1P's,
// red), and nothing on the 7-player ones or on the pages that are not a
// victory screen.
func TestTheRunnerUpsCardTellsTheirPort(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, err := NewDetector(config.Default().Vision, c)
	if err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]int{
		"victory/victory-2p-zss.jpg":          1,
		"victory/victory-2p-hero-card-1p.jpg": 1,
	} {
		p, ok := det.victoryLoser(Normalize(officeFrame(t, f)))
		if !ok || p != want {
			t.Errorf("%s: runner-up port %d (%v), want %d", f, p, ok, want)
		}
	}
	for _, f := range []string{"victory/victory-7p-dk.jpg", "victory/victory-7p-purin.jpg", "victory/not-2p-cards.jpg", "victory/not-2p-ready.jpg", "roster/css-2p-wide.jpg"} {
		if p, ok := det.victoryLoser(Normalize(officeFrame(t, f))); ok {
			t.Errorf("%s: read as a 2-player victory screen, runner-up port %d", f, p)
		}
	}
}

// The port colours measured on the 8-player results panels are told apart,
// and a colour between two ports is none.
func TestPortColours(t *testing.T) {
	for hue, want := range map[float64]int{353.8: 1, 2: 1, 220.7: 2, 47.7: 3, 128.3: 4, 21.1: 5, 192.8: 6, 324.7: 7, 260: 8, 37: 0, 90: 0, 300: 0} {
		if got := portOfHue(hue); got != want {
			t.Errorf("hue %.1f: port %d, want %d", hue, got, want)
		}
	}
}

func TestTheRunnerUpsSeat(t *testing.T) {
	people := []RosterEntry{{Port: 1, Name: "みね"}, {Port: 2, Name: "いけす"}}
	cpu2 := []RosterEntry{{Port: 1, Name: "みね"}, {Port: 2, CPU: true}}
	cpu1 := []RosterEntry{{Port: 1, CPU: true}, {Port: 2, Name: "いけす"}}
	for _, tc := range []struct {
		name   string
		loser  int
		roster []RosterEntry
		ranks  []int // nil: not settled
	}{
		{"1P's card, two people", 1, people, []int{2, 1}},
		{"2P's card, two people", 2, people, []int{1, 2}},
		{"3P's card (2P's seat empty), two people", 3, people, []int{1, 2}},
		{"a CPU's card, the CPU seated second", 0, cpu2, []int{1, 2}},
		{"a CPU's card, the CPU seated first", 0, cpu1, []int{2, 1}},
		{"1P's card and a CPU seated second: the person lost", 1, cpu2, []int{2, 1}},
		{"2P's card and a CPU seated first: the person lost", 2, cpu1, []int{1, 2}},
		{"a CPU's card and no CPU seated", 0, people, nil},
		{"two CPUs", 1, []RosterEntry{{Port: 1, CPU: true}, {Port: 2, CPU: true}}, nil},
		{"three seats", 1, append(people, RosterEntry{Port: 3, Name: "ぱん"}), nil},
	} {
		r := &Reading{Players: 2, FromVictory: true, VictoryLoser: tc.loser, Slots: []SlotReading{{Port: 1}, {Port: 2}}}
		ok := victoryRanks(r, tc.roster)
		switch {
		case tc.ranks == nil && ok:
			t.Errorf("%s: settled as %d/%d", tc.name, r.Slots[0].Rank, r.Slots[1].Rank)
		case tc.ranks != nil && !ok:
			t.Errorf("%s: not settled", tc.name)
		case ok && (r.Slots[0].Rank != tc.ranks[0] || r.Slots[1].Rank != tc.ranks[1]):
			t.Errorf("%s: %d/%d, want %v", tc.name, r.Slots[0].Rank, r.Slots[1].Rank, tc.ranks)
		}
	}
}

// victoryWatcher is a watcher that saw the 2-player select screen of
// みね and いけす at 12:00:00.
func victoryWatcher(t *testing.T) (*core.Core, *Watcher) {
	t.Helper()
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	css := officeFrame(t, "roster/css-2p-wide.jpg")
	for _, name := range []string{"みね", "いけす"} {
		if _, err := c.GetOrCreatePlayer(name); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default().Vision
	if err := TeachPage(c, cfg, css, 0, "", PageSelect, nil, nil, []string{"みね", "いけす"}); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	w.selFrames = []selFrame{{img: css, at: start}, {img: css, at: start}}
	w.selAt = start
	w.now = steppingClock(start.Add(3*time.Minute), 250*time.Millisecond)
	return c, w
}

// fallAsleep shows the No Signal picture for long enough to stop reading.
func fallAsleep(t *testing.T, w *Watcher) {
	t.Helper()
	ns := officeFrame(t, "office/no-signal.jpg")
	at := w.now()
	w.noSignal(ns, at)
	w.noSignal(ns, at.Add(noSignalAfter))
	if !w.asleep {
		t.Fatal("not asleep after the No Signal picture")
	}
}

func showVictory(w *Watcher, img image.Image, frames int) {
	for i := 0; i < frames; i++ {
		w.Process(img)
	}
}

// 2026-12-10 23:57: a 1-on-1's victory screen, then the Switch asleep ten
// seconds later; no results screen, no ready page, and the match was lost.
// It is recorded from the victory screen's card and the select screen.
func TestAOneOnOneTheSwitchSleptOnIsRecordedFromTheVictoryScreen(t *testing.T) {
	c, w := victoryWatcher(t)
	showVictory(w, officeFrame(t, "victory/victory-2p-zss.jpg"), 40) // 10 s
	fallAsleep(t, w)
	ms, _ := newestFirst(c)
	if len(ms) != 1 {
		t.Fatalf("recorded %d matches, want 1 (%s)", len(ms), w.Status().LastMessage)
	}
	want := map[string]int{"みね": 2, "いけす": 1} // the card is 1P's: the first seat lost
	for _, e := range ms[0].Entries {
		if want[e.PlayerName] != e.Rank {
			t.Errorf("P%d %s %d位, want %d位", e.Port, e.PlayerName, e.Rank, want[e.PlayerName])
		}
	}
	if len(ms[0].Entries) != 2 {
		t.Errorf("%d entries, want 2", len(ms[0].Entries))
	}
}

// A victory screen whose match was recorded, or one the players left long
// before the Switch slept, records nothing at sleep; nor does one with no
// select screen to name its seats.
func TestAVictoryScreenRecordsOnlyWhenNothingElseCould(t *testing.T) {
	vic := "victory/victory-2p-zss.jpg"
	t.Run("recorded already", func(t *testing.T) {
		c, w := victoryWatcher(t)
		showVictory(w, officeFrame(t, vic), 40)
		w.mu.Lock()
		w.lastRecordedAt = w.now()
		w.mu.Unlock()
		fallAsleep(t, w)
		if ms, _ := newestFirst(c); len(ms) != 0 {
			t.Fatalf("recorded %d matches", len(ms))
		}
	})
	t.Run("a results screen seen", func(t *testing.T) {
		c, w := victoryWatcher(t)
		showVictory(w, officeFrame(t, vic), 40)
		w.mu.Lock()
		w.stats.Detections++
		w.mu.Unlock()
		fallAsleep(t, w)
		if ms, _ := newestFirst(c); len(ms) != 0 {
			t.Fatalf("recorded %d matches", len(ms))
		}
	})
	t.Run("left long before", func(t *testing.T) {
		c, w := victoryWatcher(t)
		showVictory(w, officeFrame(t, vic), 40)
		for i := 0; i < 4*100; i++ { // 100 s of something else
			w.Process(noise())
		}
		fallAsleep(t, w)
		if ms, _ := newestFirst(c); len(ms) != 0 {
			t.Fatalf("recorded %d matches", len(ms))
		}
	})
	t.Run("no select screen", func(t *testing.T) {
		c, w := victoryWatcher(t)
		w.selFrames, w.selAt = nil, time.Time{}
		showVictory(w, officeFrame(t, vic), 40)
		fallAsleep(t, w)
		if ms, _ := newestFirst(c); len(ms) != 0 {
			t.Fatalf("recorded %d matches", len(ms))
		}
	})
	t.Run("seven players", func(t *testing.T) {
		c, w := victoryWatcher(t)
		showVictory(w, officeFrame(t, "victory/victory-7p-dk.jpg"), 40)
		fallAsleep(t, w)
		if ms, _ := newestFirst(c); len(ms) != 0 {
			t.Fatalf("recorded %d matches", len(ms))
		}
	})
}
