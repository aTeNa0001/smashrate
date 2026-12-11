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

// 2026-12-11 20:19 and 20:29: five players. The results tags of りょっぴ
// (P5) and なり (P2) read as みね, whom the select screen had on P4 with
// りょっぴ and なり in their own seats. P4 lost its name to them, its own tag
// was unread, and neither match was recorded. A tag on a column the select
// screen gave to someone else takes nobody's seat.
func TestATagOnAnotherPersonsSeatDoesNotUnseatTheSelectName(t *testing.T) {
	roster := []RosterEntry{
		{Port: 1, Name: "あへ・っく"},
		{Port: 2, Name: "なり"},
		{Port: 3, Name: "やくしんじ", Char: "samus"},
		{Port: 4, Name: "みね", Char: "bowser"},
		{Port: 5, Name: "りょっぴ", Char: "king_k_rool"},
	}
	slots := []SlotReading{
		{Port: 1, Rank: 3},
		{Port: 2, Rank: 5, Name: "みね"},
		{Port: 3, Rank: 4},
		{Port: 4, Rank: 1},
		{Port: 5, Rank: 2, Name: "みね"},
	}
	for i, want := range []string{"あへ・っく", "なり", "やくしんじ", "みね", "りょっぴ"} {
		if got := rosterFor(roster, slots, i).Name; got != want {
			t.Errorf("column %d: %q, want %q", i+1, got, want)
		}
	}
	// the other column unnamed by the select screen: its tag does decide
	roster[4] = RosterEntry{Port: 5}
	roster[1] = RosterEntry{Port: 2, CPU: true}
	if got := rosterFor(roster, slots, 3).Name; got != "" {
		t.Errorf("with P2 and P5 unnamed on the select screen: %q, want the tag to decide", got)
	}
}
