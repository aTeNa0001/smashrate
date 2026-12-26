package httpapi

import (
	"testing"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// The match lists show the winner first, not port 1 first.
func TestEntriesAreListedByPlacement(t *testing.T) {
	es := []core.Entry{{Port: 1, Rank: 3}, {Port: 2, Rank: 2}, {Port: 3, Rank: 1}, {Port: 4, Rank: 2}}
	got := byRank(es)
	want := []int{3, 2, 4, 1}
	for i, e := range got {
		if e.Port != want[i] {
			t.Fatalf("order %v, want ports %v", got, want)
		}
	}
	if es[0].Port != 1 {
		t.Error("the match's own entries were reordered")
	}
}
