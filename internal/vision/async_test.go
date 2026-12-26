package vision

import (
	"image"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/core"
)

// slowOCR stands in for Windows OCR taking its time: it reads nothing, so
// every tag is OCR'd on every variant, and each call takes delay.
type slowOCR struct {
	delay time.Duration
	calls atomic.Int32
}

func (s *slowOCR) Name() string { return "slow" }
func (s *slowOCR) Recognize(image.Image) (string, error) {
	s.calls.Add(1)
	time.Sleep(s.delay)
	return "", nil
}

// Running asynchronously (as serve does), recording a results screen does
// not hold up the capture loop while OCR works: the frames after it are
// processed at once, and the vote reaches the worker.
func TestRecordingDoesNotHoldUpTheCaptureLoop(t *testing.T) {
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cfg := testVisionCfg()
	cfg.SettleSeconds = 1.5
	f1 := frame(cfg, 2, []int64{11, 12}, []int64{21, 22}, 41, 42)
	// screen, captions and numerals only: the name tags need OCR
	if err := Teach(c, cfg, f1, 2, "", []string{"mario", "link"}, []string{"1", "2"}, nil); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(cfg, c, t.TempDir(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	w.now = steppingClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), 250*time.Millisecond)
	ocr := &slowOCR{delay: time.Second}
	w.SetOCR(ocr)
	w.async = true

	others := make([]image.Image, 23) // made beforehand: noise() is slow under -race
	for i := range others {
		others[i] = noise()
	}
	start := time.Now()
	w.Process(f1)
	w.Process(f1)
	for _, img := range others { // the vote is taken as the screen goes; OCR runs on the worker
		w.Process(img)
	}
	loop := time.Since(start)
	w.Drain()
	all := time.Since(start)
	n := ocr.calls.Load()
	if n < 5 {
		t.Fatalf("the worker should have OCR'd the unknown tags (calls %d)", n)
	}
	// OCR alone took n seconds; the loop must not have waited for it
	if loop > all/2 {
		t.Fatalf("the capture loop took %s of %s (%d OCR calls): it waited for recording", loop, all, n)
	}
}
