package vision

import "testing"

// 2026-12-04 16:50: four players, 3P's seat empty. The select screen read
// たいし's box (the third) as かねこ, the results tags named ソルト and
// かねこ (P2) and left たいし's and りょっぴ's unread, and the match was
// refused: "かねこ appears twice". A select-screen name the results show
// on another column's tag is not taken: that column's own tag decides.
func TestASelectNameTheResultsSeatElsewhereIsNotTaken(t *testing.T) {
	roster := []RosterEntry{
		{Port: 1, Name: "ソルト", Char: "rob"},
		{Port: 2, Name: "かねこ"},
		{Port: 3, Name: "かねこ"},
		{Port: 4, Name: "りょっぴ", Char: "king_k_rool"},
	}
	slots := []SlotReading{
		{Port: 1, Rank: 1, Name: "ソルト", Char: "rob"},
		{Port: 2, Rank: 3, Name: "かねこ", Char: "king_dedede"},
		{Port: 3, Rank: 4, Char: "ness"},
		{Port: 4, Rank: 2},
	}
	for i, want := range []string{"ソルト", "かねこ", "", "りょっぴ"} {
		if got := rosterFor(roster, slots, i).Name; got != want {
			t.Errorf("column %d: %q, want %q", i+1, got, want)
		}
	}
	if got := rosterFor(roster, slots, 3).Char; got != "king_k_rool" {
		t.Errorf("4th column's fighter %q, want king_k_rool kept", got)
	}
	// a CPU tag elsewhere claims no one; a CPU seat stays a CPU
	slots[1] = SlotReading{Port: 2, Rank: 3, Placeholder: true}
	if got := rosterFor(roster, slots, 2).Name; got != "かねこ" {
		t.Errorf("with P2 read as a CPU: %q, want かねこ", got)
	}
	roster[2] = RosterEntry{Port: 3, CPU: true}
	if e := rosterFor(roster, slots, 2); !e.CPU {
		t.Errorf("a CPU seat lost: %+v", e)
	}
}
