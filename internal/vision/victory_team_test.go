package vision

import (
	"path/filepath"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// The team battle's victory screen of 2026-12-16 18:04 ("1 BLUE TEAM", no
// cards) is recognised; no other screen of the testdata is taken for one,
// the 6- and 7-player results pages with a gold "1" in the same place
// included.
func TestATeamBattlesVictoryScreenIsRecognised(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, err := NewDetector(config.Default().Vision, c)
	if err != nil {
		t.Fatal(err)
	}
	team := Normalize(officeFrame(t, "victory/victory-3p-team-blue.jpg"))
	if !det.IsTeamVictory(team) {
		var one SlotReading
		det.readRank(team, teamVictoryOne, &one)
		t.Errorf("not recognised (team name shown %v, numeral %d dist %d)", teamNameShown(team), one.Rank, one.RankDist)
	}
	if det.IsVictory(team) {
		t.Error("taken for a free-for-all's victory screen")
	}
	others, _ := filepath.Glob(filepath.Join("testdata", "*", "*.jpg"))
	for _, f := range others {
		if filepath.Base(f) == "victory-3p-team-blue.jpg" {
			continue
		}
		img, err := OpenFiles(f).Next()
		if err != nil {
			t.Fatal(err)
		}
		if det.IsTeamVictory(Normalize(img)) {
			t.Errorf("%s taken for a team battle's victory screen", filepath.Base(f))
		}
	}
}

// A team victory screen is a victory sighting (the shadow log's miss check
// and sameMatch rely on it), and the Switch going to sleep on it records
// nothing: it has no cards, and its ready page records it on wake.
func TestATeamVictoryScreenIsSeenAndRecordsNothingAtSleep(t *testing.T) {
	c, w := victoryWatcher(t)
	showVictory(w, officeFrame(t, "victory/victory-3p-team-blue.jpg"), 40) // 10 s
	w.mu.Lock()
	at := w.kitVictoryAt
	w.mu.Unlock()
	if at.IsZero() {
		t.Fatal("the team victory screen was not seen")
	}
	fallAsleep(t, w)
	if ms, _ := newestFirst(c); len(ms) != 0 {
		t.Fatalf("recorded %d matches from a team victory screen", len(ms))
	}
}
