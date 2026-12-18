package vision

import (
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// A team battle's ready page colours each column's banner in the team's
// colour, and teammates share a placement: tied columns of one colour are
// a team (2026-12-05 #266 and 2026-12-06 #292 were recorded as
// free-for-alls with ties; the 21:56 6-player one was missed). A
// free-for-all tie on the ready page (11-25, two 6th) or on a page mixing
// a results panel and a ready column (12-02 #174, yellow and orange tied
// for 2nd) stays a free-for-all.
func TestTiedColumnsOfOneTeamColourOnTheReadyPageAreATeam(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, _ := NewDetector(config.Default().Vision, c)
	for f, team := range map[string]bool{
		"ready-4p-team.jpg": true,  // 2,1,1,2: red, blue, blue, red
		"ready-5p-team.jpg": true,  // 1,2,1,2,1: red, green
		"ready-6p-team.jpg": true,  // 1,2,3,2,1,3: red, blue, green
		"ready-7p-tie.jpg":  false, // free-for-all, two 6th (blue and yellow)
	} {
		img := officeFrame(t, "ready/"+f)
		r, ok := det.Detect(img)
		if !ok || r.Page != PageReady {
			t.Errorf("%s: not read as a ready page", f)
			continue
		}
		var ranks []int
		for _, s := range r.Slots {
			ranks = append(ranks, s.Rank)
		}
		if got := tiesAreTeams(img, r.Layout, ranks); got != team {
			t.Errorf("%s (placements %v): team %v, want %v", f, ranks, got, team)
		}
	}
	// one frame with 3P's yellow results panel and 4P's orange ready banner
	// tied for 2nd: no team
	l4, _ := config.Default().Vision.Layout(4, "")
	if tiesAreTeams(officeFrame(t, "ready/mixed-4p-tie-ffa.jpg"), l4, []int{1, 4, 2, 2}) {
		t.Error("mixed-4p-tie-ffa.jpg: a yellow panel and an orange banner tied taken for a team")
	}
}
