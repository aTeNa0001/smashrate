package vision

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A victory screen with no match recorded after it is a miss: it is noted
// and written to the shadow log.
func TestAVictoryScreenWithoutARecordIsAMiss(t *testing.T) {
	_, w, _, msgs := setupBurst(t, 250*time.Millisecond)
	v, err := OpenFiles(filepath.Join("testdata", "victory", "victory-7p-purin.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	other := noise()
	for i := 0; i < 12; i++ { // 3 s of the victory screen
		w.Process(v)
	}
	for i := 0; i < 400; i++ { // 100 s of something else, no results screen
		w.Process(other)
	}
	if !strings.Contains(strings.Join(*msgs, "\n"), "試合を記録できませんでした") {
		t.Fatalf("a miss should be noted: %v", *msgs)
	}
	log, _ := os.ReadFile(filepath.Join(w.dataDir, "shadow.log"))
	if !strings.Contains(string(log), "recorded=none") {
		t.Fatalf("shadow log: %q", log)
	}
}

// A victory screen followed by a recorded match is logged as recorded, and
// the match leaves a kit: what was recorded, and the gameplay before it.
func TestARecordedMatchLeavesAKit(t *testing.T) {
	_, w, f1, msgs := setupBurst(t, 250*time.Millisecond)
	v, err := OpenFiles(filepath.Join("testdata", "victory", "victory-7p-purin.jpg")).Next()
	if err != nil {
		t.Fatal(err)
	}
	other := noise()
	for i := 0; i < 160; i++ { // 40 s of gameplay
		w.Process(other)
	}
	for i := 0; i < 12; i++ { // 3 s of the victory screen
		w.Process(v)
	}
	w.Process(f1) // the results screen
	w.Process(f1)
	for i := 0; i < 400; i++ { // 100 s afterwards
		w.Process(other)
	}
	if strings.Contains(strings.Join(*msgs, "\n"), "試合を記録できませんでした") {
		t.Fatalf("a recorded match is not a miss: %v", *msgs)
	}
	log, _ := os.ReadFile(filepath.Join(w.dataDir, "shadow.log"))
	if !strings.Contains(string(log), "recorded=1") {
		t.Fatalf("shadow log: %q", log)
	}
	raw, err := os.ReadFile(filepath.Join(w.dataDir, "matches", "000001", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta kitMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Players != 2 || len(meta.Slots) != 2 || meta.Slots[0].Name != "Taro" || meta.Slots[0].Rank != 1 || meta.Slots[1].Name != "Hanako" || meta.Slots[1].Char != "link" {
		t.Fatalf("kit meta: %+v", meta)
	}
	if meta.VictoryAt.IsZero() {
		t.Fatal("the kit should tell when the victory screen was seen")
	}
	if len(meta.Gameplay) < 3 || len(meta.Gameplay) > 5 {
		t.Fatalf("gameplay frames: %v (40 s before, one every %s)", meta.Gameplay, kitEvery)
	}
	for _, g := range meta.Gameplay {
		if _, err := os.Stat(filepath.Join(w.dataDir, "matches", "000001", g)); err != nil {
			t.Fatal(err)
		}
	}
}
