package vision

import (
	"testing"
	"time"
)

func TestFillMissingRankInfersTheLeftoverPlacement(t *testing.T) {
	slots := func(ranks ...int) *Reading {
		r := &Reading{Players: len(ranks)}
		for i, n := range ranks {
			r.Slots = append(r.Slots, SlotReading{Port: i + 1, Rank: n, RankHash: 1})
		}
		return r
	}
	cases := []struct {
		in   []int
		want []int
	}{
		{[]int{0, 2}, []int{1, 2}},             // 1v1: the unread gold "1"
		{[]int{1, 0}, []int{1, 2}},             // 1v1: the loser's numeral unread
		{[]int{2, 0, 3, 1}, []int{2, 4, 3, 1}}, // 4 players, one missing
		{[]int{0, 0}, []int{0, 0}},             // two unknowns: nothing to infer
		{[]int{1, 1, 0}, []int{1, 1, 0}},       // teams share placements: do not guess
		{[]int{1, 2}, []int{1, 2}},             // nothing missing
		{[]int{3, 0}, []int{3, 0}},             // a misread beyond the player count
	}
	for _, c := range cases {
		r := slots(c.in...)
		fillMissingRank(r)
		for i, want := range c.want {
			if r.Slots[i].Rank != want {
				t.Errorf("%v: slot %d = %d, want %d", c.in, i, r.Slots[i].Rank, want)
			}
			if inferred := c.in[i] == 0 && want != 0; r.Slots[i].Inferred != inferred {
				t.Errorf("%v: slot %d inferred=%v", c.in, i, r.Slots[i].Inferred)
			}
		}
	}
}

// When both pages were seen, the results page is the identity of the burst
// (evidence image, panel colours), even if the detail page stayed longer.
func TestMergeBurstPrefersTheResultsPage(t *testing.T) {
	now := time.Now()
	slots := func(rank int) []SlotReading {
		return []SlotReading{{Port: 1, Rank: rank, Name: "A"}, {Port: 2, Rank: 3 - rank, Name: "B"}}
	}
	res := &Reading{Players: 2, Page: PageResults, Slots: slots(1)}
	det := &Reading{Players: 2, Page: PageDetail, Slots: slots(0)}
	b := &burst{readings: map[string]*burstEntry{
		"res": {reading: res, count: 2, last: now},
		"det": {reading: det, count: 40, last: now.Add(time.Second)},
	}, order: []string{"res", "det"}}
	merged, identity := mergeBurst(b)
	if identity == nil || identity.reading.Page != PageResults {
		t.Fatalf("identity page = %v, want the results page", identity)
	}
	if merged.Slots[0].Rank != 1 || merged.Slots[1].Rank != 2 {
		t.Fatalf("ranks lost: %+v", merged.Slots)
	}
}

// One frame read as another player count's card page does not decide
// against the ready page seen many times (live 2026-12-12 16:57: the first
// frame of a 5-player card page read as "cards:3", then 24 frames of the
// 5-player ready page; the three "players" could not be named and the
// match was not recorded). A header page of the ready page's own count, or
// one seen about as often as it, still is the identity.
func TestMergeBurstRefusesAnOutvotedPlayerCount(t *testing.T) {
	now := time.Now()
	cards := &Reading{Players: 3, Page: PageCards, Cards: true, Slots: []SlotReading{{Port: 1, Rank: 1}, {Port: 2, Rank: 2}, {Port: 3, Rank: 3}}}
	ready := func(ranks ...int) *Reading {
		r := &Reading{Players: len(ranks), Page: PageReady}
		for i, rk := range ranks {
			r.Slots = append(r.Slots, SlotReading{Port: i + 1, Rank: rk})
		}
		return r
	}
	b := &burst{readings: map[string]*burstEntry{
		"cards":  {reading: cards, count: 1, last: now},
		"early":  {reading: ready(4, 1, 0, 5, 0), count: 3, last: now.Add(time.Second)},
		"ready5": {reading: ready(4, 1, 2, 5, 3), count: 21, last: now.Add(2 * time.Second)},
	}, order: []string{"cards", "early", "ready5"}}
	m, identity := mergeBurst(b)
	if m == nil || m.Players != 5 || m.Page != PageReady || identity.reading.Page != PageReady {
		t.Fatalf("merged = %v, want the 5-player ready page", m)
	}
	for i, want := range []int{4, 1, 2, 5, 3} {
		if m.Slots[i].Rank != want {
			t.Errorf("column %d placed %d, want %d", i+1, m.Slots[i].Rank, want)
		}
	}
	// the results page of the same five, seen once, stays the identity
	res := ready(4, 1, 2, 5, 3)
	res.Page = PageResults
	b.readings["res"] = &burstEntry{reading: res, count: 1, last: now}
	b.order = append(b.order, "res")
	if m, identity := mergeBurst(b); m.Players != 5 || identity.reading.Page != PageResults {
		t.Errorf("with the 5-player results page: identity %v, want that page", identity.reading.Page)
	}
	// a 1-on-1 card page seen as often as a ready page is not refused
	two := &Reading{Players: 2, Page: PageCards, Cards: true, Slots: []SlotReading{{Port: 1, Rank: 1}, {Port: 2, Rank: 2}}}
	b = &burst{readings: map[string]*burstEntry{
		"cards": {reading: two, count: 4, last: now},
		"ready": {reading: ready(1, 2, 3), count: 6, last: now.Add(time.Second)},
	}, order: []string{"cards", "ready"}}
	if m, _ := mergeBurst(b); m.Players != 2 {
		t.Errorf("a card page seen 4 times against 6: merged %d players, want 2", m.Players)
	}
	if !mixedCounts(b) {
		t.Error("a burst of 2- and 3-player readings is not held back as mixed")
	}
}

// A burst whose readings are all of one player count is not held back
// (2026-12-16 22:01 is the other case: "cards:3" then the 6-player ready
// page, recorded at its second frame).
func TestMixedCounts(t *testing.T) {
	r := func(players int, page string) *burstEntry {
		return &burstEntry{reading: &Reading{Players: players, Page: page}, count: 1}
	}
	if mixedCounts(&burst{readings: map[string]*burstEntry{"a": r(6, PageResults), "b": r(6, PageReady)}}) {
		t.Error("the results and the ready page of six: held back as mixed")
	}
	if !mixedCounts(&burst{readings: map[string]*burstEntry{"a": r(3, PageCards), "b": r(6, PageReady)}}) {
		t.Error("a 3-player card page and a 6-player ready page: not mixed")
	}
}

// A name read on one frame of many, the others knowing no name, is kept but
// marked weak, to be confirmed by OCR (live 15:11: 1 of 12 frames named 1P
// after another player); two frames, or a screen seen only briefly, decide
// on their own.
func TestMergeBurstMarksALoneNameWeak(t *testing.T) {
	now := time.Now()
	reading := func(name string) *Reading {
		return &Reading{Players: 2, Page: PageResults, Slots: []SlotReading{{Port: 1, Rank: 2, Name: name}, {Port: 2, Rank: 1, Name: "B"}}}
	}
	merge := func(lone, unknown int) SlotReading {
		b := &burst{readings: map[string]*burstEntry{}}
		if lone > 0 {
			b.readings["lone"] = &burstEntry{reading: reading("Wrong"), count: lone, last: now}
			b.order = append(b.order, "lone")
		}
		if unknown > 0 {
			b.readings["unknown"] = &burstEntry{reading: reading(""), count: unknown, last: now}
			b.order = append(b.order, "unknown")
		}
		m, _ := mergeBurst(b)
		return m.Slots[0]
	}
	if s := merge(1, 11); s.Name != "Wrong" || !s.NameWeak {
		t.Errorf("1 vote of 12: %q weak=%v, want it kept and weak", s.Name, s.NameWeak)
	}
	if s := merge(2, 10); s.Name != "Wrong" || s.NameWeak {
		t.Errorf("2 votes of 12: %q weak=%v, want it kept and firm", s.Name, s.NameWeak)
	}
	if s := merge(1, 1); s.Name != "Wrong" || s.NameWeak {
		t.Errorf("a screen seen for two frames keeps its single vote firmly: %q weak=%v", s.Name, s.NameWeak)
	}
}
