package vision

import (
	"context"
	"image"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The board's No Signal picture (the Switch off) is recognised, also
// through the office's active area; no frame seen live with the Switch on,
// nor a black one (a fade in a game), is taken for it.
func TestNoSignalIsRecognised(t *testing.T) {
	ns := officeFrame(t, "office/no-signal.jpg")
	if !IsNoSignal(ns) || !IsNoSignal(inArea(ns, image.Rect(48, 27, 1872, 1053))) || !IsNoSignal(halfSize(ns)) {
		t.Fatal("the No Signal picture is not recognised")
	}
	var others []string
	for _, g := range []string{"corpus/*.jpg", "victory/*.jpg", "cards/*.jpg", "office/results-*.jpg"} {
		fs, _ := filepath.Glob(filepath.Join("testdata", g))
		others = append(others, fs...)
	}
	for _, f := range others {
		img, err := OpenFiles(f).Next()
		if err != nil {
			t.Fatal(err)
		}
		if IsNoSignal(img) {
			t.Errorf("%s taken for No Signal", filepath.Base(f))
		}
	}
	if IsNoSignal(image.NewRGBA(image.Rect(0, 0, 1920, 1080))) {
		t.Error("a black frame taken for No Signal")
	}
}

// The Switch switched off: capture stops after a few seconds of No Signal,
// not after IdleAfterSeconds, and probes the board until it shows a
// picture; a results screen shown then is recorded.
func TestCaptureStopsWhileTheSwitchIsOff(t *testing.T) {
	c, w, f1, _ := setupBurst(t, time.Second)
	w.cfg.IdleAfterSeconds = 1800
	w.cfg.IdlePollSeconds = 1
	ns := officeFrame(t, "office/no-signal.jpg")
	logo := noise() // what the board shows for a moment after every open
	var mu sync.Mutex
	opens := 0
	var sources []*seqSource
	open := func() (FrameSource, error) {
		mu.Lock()
		defer mu.Unlock()
		opens++
		var fr []image.Image
		switch opens {
		case 1: // the Switch goes to sleep
			fr = []image.Image{ns, ns, ns, ns, ns, ns, ns, ns}
		case 2: // probe: still off
			fr = []image.Image{logo, ns, ns, ns, ns, ns, ns}
		default: // probe: switched on, a results screen
			fr = []image.Image{logo, f1, f1, f1, f1, f1, f1, f1}
		}
		s := &seqSource{frames: fr, mu: &mu}
		sources = append(sources, s)
		return s, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { w.RunLoop(ctx, open); close(done) }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ms, _ := newestFirst(c); len(ms) == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done
	if ms, _ := newestFirst(c); len(ms) != 1 {
		t.Fatalf("the screen shown after switching on should be recorded, got %d matches", len(ms))
	}
	mu.Lock()
	defer mu.Unlock()
	if opens < 3 || !sources[0].closed || !sources[1].closed {
		t.Fatalf("capture should stop on No Signal and probe: opens=%d", opens)
	}
	if w.Status().Asleep {
		t.Error("still asleep after the Switch came back")
	}
}

// 2026-12-02: with the capture board unplugged the source ended every 10 s
// and logged each time. The first few ends are logged (the third with a
// hint), then one every half hour.
func TestARepeatedSourceEndIsLoggedSparingly(t *testing.T) {
	logged := 0
	for n := 1; n <= 360; n++ {
		if reportEnded(n) {
			logged++
		}
	}
	if !reportEnded(1) || !reportEnded(endedHint) || reportEnded(endedHint+1) {
		t.Errorf("the first %d ends must be logged, the next not", endedHint)
	}
	if logged != endedHint+2 {
		t.Errorf("%d of an hour's 360 ends logged, want %d", logged, endedHint+2)
	}
}
