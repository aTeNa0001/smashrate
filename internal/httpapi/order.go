package httpapi

import (
	"slices"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// byRank lists a match's entries winner first (ties, e.g. teammates, by
// port), the way a results table is read; the stored order is the ports'.
func byRank(es []core.Entry) []core.Entry {
	out := slices.Clone(es)
	slices.SortStableFunc(out, func(a, b core.Entry) int {
		if a.Rank != b.Rank {
			return a.Rank - b.Rank
		}
		return a.Port - b.Port
	})
	return out
}
