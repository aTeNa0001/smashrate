package vision

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// The second pipeline being built next to the results-screen reader reads
// who plays on which port from the names under the fighters during the
// match, and the placements from whichever page of the results shows them
// (victory screen, results, ready page). Until it is trusted it runs in the
// shadow; two things run already:
//
//   - every victory screen is a match that ended. If no match is recorded
//     within missAfter of it, that is a miss of the results-screen reader:
//     it is noted (status page and log) and written to data/shadow.log, so
//     misses are counted instead of noticed by someone days later.
//   - every recorded match leaves a kit under data/matches/<id>/: what was
//     recorded (players, ports, fighters, placements) as meta.json, and the
//     gameplay before it from the ring, one frame every kitEvery. That is
//     the labelled material the in-match reader is built and measured on,
//     collected without anyone labelling anything.

const (
	missAfter   = 90 * time.Second
	kitWindow   = 150 * time.Second // gameplay before the results screen ...
	kitEvery    = 10 * time.Second  // ... one frame this often
	kitKeepDirs = 200
	kitKeepByte = 10 << 30
)

// watchForMiss is called on the capture loop, victory true on the frame a
// new victory screen was first seen, and checks an earlier one.
func (w *Watcher) watchForMiss(now time.Time, victory bool) {
	if !w.victoryAt.IsZero() && w.burst == nil && now.Sub(w.victoryAt) >= missAfter {
		w.mu.Lock()
		rec, id := w.lastRecordedAt, w.lastRecordedID
		w.mu.Unlock()
		at := w.victoryAt.Format("20060102-150405")
		if rec.Before(w.victoryAt) {
			w.note(fmt.Sprintf("試合の終了（勝者画面 %s）を検出しましたが、%d 秒以内に試合を記録できませんでした。リザルト画面が読めなかったか飛ばされた可能性があります。その前後の画面は data/ring に 3 時間残っています。",
				w.victoryAt.Format("15:04:05"), int(missAfter/time.Second)))
			w.shadowLog(fmt.Sprintf("victory=%s recorded=none", at))
		} else {
			w.shadowLog(fmt.Sprintf("victory=%s recorded=%d", at, id))
		}
		w.victoryAt = time.Time{}
	}
	if victory && w.victoryAt.IsZero() {
		w.victoryAt = now
	}
}

func (w *Watcher) shadowLog(line string) {
	if w.dataDir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(w.dataDir, "shadow.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), line)
	f.Close()
}

// kitSlot is one column of a recorded match, as recorded.
type kitSlot struct {
	Port int    `json:"port"`
	Name string `json:"name"`
	CPU  bool   `json:"cpu"`
	Char string `json:"char"`
	Rank int    `json:"rank"`
}

type kitMeta struct {
	Match     int64     `json:"match"`
	Players   int       `json:"players"`
	Mode      string    `json:"mode"`
	ResultsAt time.Time `json:"results_at"`
	VictoryAt time.Time `json:"victory_at,omitempty"`
	Slots     []kitSlot `json:"slots"`
	Gameplay  []string  `json:"gameplay"`
}

// matchRecorded is called by the record worker after a match is stored.
func (w *Watcher) matchRecorded(m *core.Match, r *Reading, resultsAt time.Time) {
	w.mu.Lock()
	w.lastRecordedAt, w.lastRecordedID = w.now(), m.ID
	w.mu.Unlock()
	if w.dataDir == "" {
		return
	}
	root := filepath.Join(w.dataDir, "matches")
	dir := filepath.Join(root, fmt.Sprintf("%06d", m.ID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("vision: match kit: %v", err)
		return
	}
	meta := kitMeta{Match: m.ID, Players: r.Players, Mode: m.Mode, ResultsAt: resultsAt}
	byPort := map[int]core.Entry{}
	for _, e := range m.Entries {
		byPort[e.Port] = e
	}
	for _, s := range r.Slots {
		e := byPort[s.Port]
		meta.Slots = append(meta.Slots, kitSlot{Port: s.Port, Name: e.PlayerName, CPU: e.CPU, Char: e.Character, Rank: e.Rank})
	}
	meta.VictoryAt = w.victoryNear(resultsAt)
	meta.Gameplay = copyRing(filepath.Join(w.dataDir, "ring"), dir, resultsAt.Add(-kitWindow), resultsAt.Add(-3*time.Second), kitEvery)
	if b, err := json.MarshalIndent(meta, "", " "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o644)
	}
	pruneBurstDirs(root, time.Now(), kitKeepDirs, 1<<62, kitKeepByte)
}

// victoryNear is when the victory screen seen shortly before t appeared
// (zero when none was).
func (w *Watcher) victoryNear(t time.Time) time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.kitVictoryAt.IsZero() && !w.kitVictoryAt.After(t) && t.Sub(w.kitVictoryAt) < missAfter {
		return w.kitVictoryAt
	}
	return time.Time{}
}

// copyRing copies the ring frames taken between from and to, at most one
// per every, into dir, and returns their names.
func copyRing(ring, dir string, from, to time.Time, every time.Duration) []string {
	names, _ := filepath.Glob(filepath.Join(ring, "*.jpg"))
	sort.Strings(names)
	var out []string
	var last time.Time
	for _, n := range names {
		t, err := time.ParseInLocation("20060102-150405", filepath.Base(n)[:15], from.Location())
		if err != nil || t.Before(from) || t.After(to) || (!last.IsZero() && t.Sub(last) < every) {
			continue
		}
		dst := filepath.Join(dir, "gameplay-"+filepath.Base(n))
		if copyFile(n, dst) == nil {
			out = append(out, filepath.Base(dst))
			last = t
		}
	}
	return out
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
