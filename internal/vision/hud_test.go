package vision

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// Who still shows damage numerals on the in-match HUD, on match frames of
// every player count (office picture, 2026-11-23..12-16): "A" in, "." out.
// The knock-out zoom before the victory screen shows no HUD at all.
func TestTheHUDShowsWhoIsStillIn(t *testing.T) {
	for f, want := range map[string]string{
		"hud-2p.jpg": "AA",       // 21.5% / 60.0%
		"hud-3p.jpg": "AAA",      // 65.9% / 56.4% / 0.0% (white)
		"hud-4p.jpg": "AA.A",     // 3P out, 4P at 149.4% (dark red)
		"hud-5p.jpg": "AA...",    // 4P out over dark rock
		"hud-6p.jpg": "A..A..",   // 4P at 132.7% (deep red)
		"hud-7p.jpg": "A....A.",  // 6P with Hero's MP bar above
		"hud-8p.jpg": "..AA...A", // 3P's numerals over its portrait
		// after the last knock-out: 5P's orange DK emblem over a dark backdrop
		"hud-6p-emblem.jpg": "A.....",
	} {
		img := officeFrame(t, "hud/"+f)
		var n int
		fmt.Sscanf(f, "hud-%dp", &n)
		in, ok := hudIn(img, n)
		if !ok {
			t.Errorf("%s: the %d-player HUD not found", f, n)
			continue
		}
		var scores []string
		for i := range in {
			scores = append(scores, fmt.Sprintf("%.2f", hudStrokes(img, n, i)))
		}
		t.Logf("%s: strokes per row %v", f, scores)
		var got strings.Builder
		for _, v := range in {
			got.WriteByte(map[bool]byte{true: 'A', false: '.'}[v])
		}
		if got.String() != want {
			t.Errorf("%s: %s, want %s", f, got.String(), want)
		}
	}
	for n := 3; n <= 8; n++ { // noteHUD looks for 3 to 8 players only
		if _, ok := hudIn(officeFrame(t, "hud/hud-6p-ko-zoom.jpg"), n); ok {
			t.Errorf("the knock-out zoom read as the %d-player HUD", n)
		}
	}
	// nor does a results or ready page, or the select screen
	for _, f := range []string{"ready/ready-6p.jpg", "ready/results-7p-mixed.jpg", "victory/victory-2p-zss.jpg"} {
		img := Normalize(officeFrame(t, f))
		for n := 3; n <= 8; n++ {
			if _, ok := hudIn(img, n); ok {
				t.Errorf("%s read as the %d-player HUD", f, n)
			}
		}
	}
}

func hudWatcher(t *testing.T) *Watcher {
	t.Helper()
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	w, err := NewWatcher(config.Default().Vision, c, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// hudMatch fills the watcher's HUD looks with an n-player match of a
// minute and a half ending at end, the players going out at the given
// seconds before the end (0: still in at the end).
func hudMatch(w *Watcher, end time.Time, outBefore []int) {
	for s := 90; s >= 1; s-- {
		m := hudMark{at: end.Add(-time.Duration(s) * time.Second), n: len(outBefore)}
		for i, o := range outBefore {
			if s > o {
				m.still |= 1 << i
			}
		}
		w.hudMarks = append(w.hudMarks, m)
	}
}

func readyOf(ranks ...int) *Reading {
	r := &Reading{Players: len(ranks), Page: PageReady}
	for i, rank := range ranks {
		r.Slots = append(r.Slots, SlotReading{Port: i + 1, Rank: rank})
	}
	return r
}

func ranksOf(r *Reading) []int {
	var out []int
	for _, s := range r.Slots {
		out = append(out, s.Rank)
	}
	return out
}

// 2026-12-12 20:44: a 6-player ready page with 1P and 2P still on their
// detail pages (placements 1 and 2 unread). 2P went out 20 s before the
// end, 1P won: 1P first, 2P second, both marked as taken from the HUD.
func TestTheHUDDecidesTheTwoPlacementsTheReadyPageLacks(t *testing.T) {
	w := hudWatcher(t)
	end := time.Date(2026, 12, 12, 20, 44, 30, 0, time.Local)
	// placements 1..6 by port: 1, 2, 3, 6, 4, 5 -> out 0, 20, 30, 70, 35, 40 s before the end
	hudMatch(w, end, []int{0, 20, 30, 70, 35, 40})
	r := readyOf(0, 0, 3, 6, 4, 5)
	if !w.hudPlacements(r, end.Add(10*time.Second)) {
		t.Fatal("not decided")
	}
	if got := fmt.Sprint(ranksOf(r)); got != "[1 2 3 6 4 5]" {
		t.Errorf("placements %s, want [1 2 3 6 4 5]", got)
	}
	for _, i := range []int{0, 1} {
		if s := r.Slots[i]; !s.Inferred || !s.FromHUD {
			t.Errorf("P%d: inferred %v, from the HUD %v", s.Port, s.Inferred, s.FromHUD)
		}
	}

	// the same with the two the other way round on the HUD
	w = hudWatcher(t)
	hudMatch(w, end, []int{20, 0, 30, 70, 35, 40})
	r = readyOf(0, 0, 3, 6, 4, 5)
	if !w.hudPlacements(r, end.Add(10*time.Second)) || fmt.Sprint(ranksOf(r)) != "[2 1 3 6 4 5]" {
		t.Errorf("placements %v, want [2 1 3 6 4 5]", ranksOf(r))
	}
}

// Undecided, and the ready page left unrecorded as before, when the HUD
// cannot be trusted to tell the two apart.
func TestTheHUDDecidesNothingItCannotTell(t *testing.T) {
	end := time.Date(2026, 12, 12, 20, 58, 30, 0, time.Local)
	for name, c := range map[string]struct {
		out   []int
		ranks []int
		at    time.Duration // the ready page, after end
	}{
		// a time match: everyone in to the end
		"time match": {[]int{0, 0, 0, 0, 0, 0}, []int{5, 4, 0, 6, 0, 1}, 10 * time.Second},
		// the two went out within a second of each other
		"together": {[]int{60, 50, 20, 70, 21, 0}, []int{5, 4, 0, 6, 0, 1}, 10 * time.Second},
		// the HUD has 4P out last, the ready page has it 6th: wrong HUD (or count)
		"disagrees": {[]int{60, 50, 20, 0, 30, 10}, []int{5, 4, 0, 6, 0, 1}, 10 * time.Second},
		// the match ended long before this ready page
		"stale": {[]int{60, 50, 20, 70, 30, 0}, []int{5, 4, 0, 6, 0, 1}, 5 * time.Minute},
		// a tie on the ready page (teams): nothing to infer
		"tie": {[]int{60, 50, 20, 70, 30, 0}, []int{5, 5, 0, 6, 0, 1}, 10 * time.Second},
		// three unread
		"three": {[]int{60, 50, 20, 70, 30, 0}, []int{0, 4, 0, 6, 0, 1}, 10 * time.Second},
	} {
		w := hudWatcher(t)
		hudMatch(w, end, c.out)
		r := readyOf(c.ranks...)
		if w.hudPlacements(r, end.Add(c.at)) {
			t.Errorf("%s: decided %v", name, ranksOf(r))
		}
	}
	// another player count's HUD says nothing about this one
	w := hudWatcher(t)
	hudMatch(w, end, []int{60, 50, 20, 70, 30})
	if r := readyOf(5, 4, 0, 6, 0, 1); w.hudPlacements(r, end.Add(10*time.Second)) {
		t.Errorf("a 5-player HUD decided a 6-player page: %v", ranksOf(r))
	}
	// a match seen only from its middle (someone never seen in)
	w = hudWatcher(t)
	hudMatch(w, end, []int{60, 95, 20, 70, 30, 0})
	if r := readyOf(5, 4, 0, 6, 0, 1); w.hudPlacements(r, end.Add(10*time.Second)) {
		t.Errorf("half a match decided: %v", ranksOf(r))
	}
}

// The HUD of a real match, frame by frame (the ring, one a second), against
// the placements recorded for it: every pair of players the ready page
// could have left unread is either decided right or not at all. The frames
// are the footage archive on the dev PC, not in the repo: run with
// SMASHRATE_FOOTAGE=<footage-export>.
func TestTheHUDOrderOnRecordedMatches(t *testing.T) {
	root := os.Getenv("SMASHRATE_FOOTAGE")
	if root == "" {
		t.Skip("SMASHRATE_FOOTAGE not set")
	}
	type match struct {
		dir   string
		end   string // the victory screen (local time)
		ranks []int  // by HUD position (port order)
	}
	for _, m := range []match{
		{"4p/20261123-230949/ring", "20261123-232120", []int{2, 1, 4, 3}},          // #1
		{"4p/20261123-230949/ring", "20261123-232722", []int{4, 2, 3, 1}},          // #4
		{"4p/20261123-230949/ring", "20261123-233217", []int{4, 2, 3, 1}},          // #6
		{"3p/20261124-221556/ring", "20261124-222548", []int{3, 2, 1}},             // #10
		{"3p/20261124-221556/ring", "20261124-223004", []int{3, 2, 1}},             // #11
		{"6p/20261125-170358/ring", "20261125-172508", []int{1, 6, 5, 2, 4, 3}},    // #18
		{"7p/20261125-172620/ring", "20261125-173131", []int{1, 6, 6, 3, 4, 2, 5}}, // #19, two 6th
	} {
		end, err := time.ParseInLocation("20060102-150405", m.end, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		names, _ := filepath.Glob(filepath.Join(root, m.dir, "*.jpg"))
		sort.Strings(names)
		w := hudWatcher(t)
		for _, name := range names {
			at, err := time.ParseInLocation("20060102-150405", strings.TrimSuffix(filepath.Base(name), ".jpg"), time.Local)
			if err != nil || !at.Before(end) || end.Sub(at) > 8*time.Minute {
				continue
			}
			img, err := OpenFiles(name).Next()
			if err != nil {
				t.Fatal(err)
			}
			w.noteHUD(img, at)
		}
		n := len(m.ranks)
		decided, wrong := 0, 0
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				r := readyOf(m.ranks...)
				r.Slots[i].Rank, r.Slots[j].Rank = 0, 0
				if !w.hudPlacements(r, end.Add(10*time.Second)) {
					continue
				}
				decided++
				if r.Slots[i].Rank != m.ranks[i] || r.Slots[j].Rank != m.ranks[j] {
					wrong++
					t.Errorf("%s: HUD positions %d and %d decided %d and %d, recorded %d and %d", m.end, i+1, j+1, r.Slots[i].Rank, r.Slots[j].Rank, m.ranks[i], m.ranks[j])
				}
			}
		}
		last, _ := w.hudOut(n, end.Add(10*time.Second))
		var outs []string
		for _, l := range last {
			outs = append(outs, l.Format("15:04:05"))
		}
		t.Logf("%s (%d players): %d of %d pairs decided, %d wrong; last in %v", m.end, n, decided, n*(n-1)/2, wrong, outs)
	}
}
