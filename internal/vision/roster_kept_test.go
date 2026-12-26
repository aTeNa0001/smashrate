package vision

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 2026-12-06 23:45: a 3-player ready page slept on, the 01:11 deploy
// restarted the server, and at the 14:37 wake 3P was unknown: the select
// screen lived in memory only. Now it is written down when the Switch goes
// to sleep and read back by the next process, pixel for pixel, when the
// server was down only a short while with the Switch asleep throughout.
func TestTheSelectScreenOutlivesARestartWhileTheSwitchSleeps(t *testing.T) {
	c, w, _, _ := setupBurst(t, time.Second)
	dir := w.dataDir
	clock := time.Date(2026, 12, 6, 23, 40, 0, 0, time.Local)
	w.now = func() time.Time { return clock }
	w.keepSel = true

	sel := officeFrame(t, "roster/css-6p-cursor-over-name.jpg")
	for i := 0; i < 8; i++ {
		w.Process(sel)
		clock = clock.Add(time.Second)
	}
	if len(w.selFrames) == 0 || len(w.selSeen) == 0 {
		t.Fatalf("the select screen was not kept in memory: %d frames, %d ports", len(w.selFrames), len(w.selSeen))
	}
	selAt := w.selAt
	ns := officeFrame(t, "office/no-signal.jpg")
	clock = clock.Add(5 * time.Minute) // the match, then the ready page slept on
	w.Process(ns)
	clock = clock.Add(noSignalAfter)
	w.Process(ns)
	if !w.asleep {
		t.Fatal("not asleep after the No Signal picture")
	}
	w.waitKept()
	state := filepath.Join(dir, keptDirName, keptState)
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("nothing kept at sleep: %v", err)
	}

	restart := func(down time.Duration) *Watcher {
		t.Helper()
		// the old process probed No Signal until it stopped, down ago
		start := clock.Add(time.Hour)
		if err := os.Chtimes(state, start.Add(-down), start.Add(-down)); err != nil {
			t.Fatal(err)
		}
		w2, err := NewWatcher(testVisionCfg(), c, dir, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		w2.now = func() time.Time { return start }
		w2.KeepSelectOverRestarts()
		return w2
	}

	// a swap: down a minute, the Switch asleep before and after
	w2 := restart(time.Minute)
	if _, err := os.Stat(filepath.Join(dir, keptDirName)); !os.IsNotExist(err) {
		t.Error("the kept folder stays after it was read back")
	}
	if !w2.selAt.Equal(selAt) || len(w2.selFrames) != len(w.selFrames) || len(w2.selSeen) != len(w.selSeen) {
		t.Fatalf("read back %v %d frames %d ports, kept %v %d %d", w2.selAt, len(w2.selFrames), len(w2.selSeen), selAt, len(w.selFrames), len(w.selSeen))
	}
	for i := range w.selFrames {
		a, b := w.selFrames[i].img, w2.selFrames[i].img
		if a.Bounds() != b.Bounds() {
			t.Fatalf("frame %d: bounds %v, kept %v", i, b.Bounds(), a.Bounds())
		}
		r := a.Bounds()
		for y := r.Min.Y; y < r.Max.Y; y += 7 {
			for x := r.Min.X; x < r.Max.X; x += 5 {
				r1, g1, b1 := rgbAt(a, x, y)
				r2, g2, b2 := rgbAt(b, x, y)
				if r1 != r2 || g1 != g2 || b1 != b2 {
					t.Fatalf("frame %d differs at %d,%d", i, x, y)
				}
			}
		}
	}
	bx1, hid1 := findNameBoxes(w.selFrames[0].img)
	bx2, hid2 := findNameBoxes(w2.selFrames[0].img)
	if len(bx1) == 0 || len(bx1) != len(bx2) || bx1[0] != bx2[0] || len(hid1) != len(hid2) {
		t.Errorf("name boxes read back %v %v, kept %v %v", bx2, hid2, bx1, hid1)
	}
	// the new process finds the Switch asleep, and it wakes hours later:
	// the ready page is still that select screen's
	t2 := w2.now()
	w2.now = func() time.Time { return t2 }
	w2.Process(ns)
	t2 = t2.Add(noSignalAfter)
	w2.Process(ns)
	t2 = t2.Add(14 * time.Hour)
	w2.Process(noise())
	if w2.asleep {
		t.Fatal("the new process stays asleep with a picture shown")
	}
	w2.waitKept() // its own save at sleep, and the removal at the wake
	if w2.selectFrames(t2.Add(2*time.Second)) == nil {
		t.Error("the select screen read back was too old for the ready page at the wake")
	}

	// down half an hour: anything may have been played meanwhile
	w.saveSelect(clock)
	w.waitKept()
	if w3 := restart(30 * time.Minute); len(w3.selFrames) != 0 {
		t.Error("a select screen kept before a long stop was read back")
	}

	// a command-line watcher on the same folder leaves it alone
	w.saveSelect(clock)
	w.waitKept()
	cli, err := NewWatcher(testVisionCfg(), c, dir, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	cli.Process(ns)
	if _, err := os.Stat(state); err != nil {
		t.Error("a watcher not keeping the select screen removed the kept one")
	}

	// the Switch wakes: what was kept is gone
	clock = clock.Add(2 * asleepCheck)
	w.Process(noise())
	if w.asleep {
		t.Fatal("still asleep with a picture shown")
	}
	w.waitKept()
	if _, err := os.Stat(filepath.Join(dir, keptDirName)); !os.IsNotExist(err) {
		t.Error("the kept select screen stays after the wake")
	}
}

// A sleep long after the last select screen keeps nothing: no wake could
// use it.
func TestNoSelectScreenIsKeptWhenItIsTooOld(t *testing.T) {
	_, w, _, _ := setupBurst(t, time.Second)
	w.keepSel = true
	at := time.Date(2026, 12, 6, 20, 0, 0, 0, time.Local)
	w.selFrames = []selFrame{{img: image.NewRGBA(image.Rect(0, 0, 64, 36)), at: at}}
	w.selAt = at
	w.saveSelect(at.Add(rosterMaxAge + time.Minute))
	w.waitKept()
	if _, err := os.Stat(filepath.Join(w.dataDir, keptDirName)); !os.IsNotExist(err) {
		t.Error("a select screen too old for any match was kept")
	}
}
