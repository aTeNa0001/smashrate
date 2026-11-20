package vision

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// After an appearance, what the screen shows next is saved under the
// burst's tail/ for tailFor at tailEvery, whatever it is, and replay still
// sees only the appearance's own frames.
func TestTheScreenAfterAnAppearanceIsKept(t *testing.T) {
	_, w, f1, _ := setupBurst(t, 250*time.Millisecond)
	w.Process(f1)
	w.Process(f1)
	gone(w)                    // recorded; the tail starts
	for i := 0; i < 200; i++ { // 50 s of other screens at 250 ms a frame
		w.Process(noise())
	}
	dirs, _ := filepath.Glob(filepath.Join(w.dataDir, "bursts", "*"))
	if len(dirs) != 1 {
		t.Fatalf("bursts: %v", dirs)
	}
	tails, _ := filepath.Glob(filepath.Join(dirs[0], "tail", "*.jpg"))
	want := int(tailFor / tailEvery)
	if len(tails) < want-2 || len(tails) > want+2 {
		t.Fatalf("tail frames: %d, want about %d (%s every %s)", len(tails), want, tailFor, tailEvery)
	}
	frames, err := BurstFrames(dirs[0])
	if err != nil || len(frames) != 2 {
		t.Fatalf("replay frames: %v %v; the tail must not be replayed", frames, err)
	}
}

// Bursts go when they are older than the age limit or the total is over
// the size limit, oldest first, but the newest `keep` always stay.
func TestPruneBurstDirs(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	mk := func(age time.Duration, size int) string {
		d := filepath.Join(root, now.Add(-age).Format("20060102-150405.000"))
		_ = os.MkdirAll(filepath.Join(d, "tail"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "001.jpg"), make([]byte, size), 0o644)
		_ = os.WriteFile(filepath.Join(d, "tail", "001.jpg"), make([]byte, size), 0o644)
		return d
	}
	old := mk(40*24*time.Hour, 10)
	a := mk(20*24*time.Hour, 100)
	b := mk(10*24*time.Hour, 100)
	c := mk(time.Hour, 100)
	exists := func(d string) bool { _, err := os.Stat(d); return err == nil }

	pruneBurstDirs(root, now, 1, 30*24*time.Hour, 1<<20)
	if exists(old) || !exists(a) || !exists(b) || !exists(c) {
		t.Fatal("only the burst past the age limit goes while under the size limit")
	}
	pruneBurstDirs(root, now, 1, 30*24*time.Hour, 450) // a+b+c = 600 bytes
	if exists(a) || !exists(b) || !exists(c) {
		t.Fatal("over the size limit the oldest goes first, until under it")
	}
	pruneBurstDirs(root, now, 2, 30*24*time.Hour, 1)
	if !exists(b) || !exists(c) {
		t.Fatal("the newest `keep` stay whatever the limits")
	}
}
