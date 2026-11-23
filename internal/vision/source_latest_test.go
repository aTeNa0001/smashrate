package vision

import (
	"io"
	"testing"
	"time"
)

// While the watcher is busy, frames keep being read off the pipe and the
// next one it gets is the newest, not the one after the last it saw: a slow
// watcher skips frames instead of falling behind (2026-11-23: minutes
// behind, a new picture every 5-10 s, an evening unrecorded).
func TestASlowWatcherGetsTheNewestFrame(t *testing.T) {
	const w, h = 4, 2
	pr, pw := io.Pipe()
	src := readLatest(pr, w, h)
	send := func(n byte) {
		f := make([]byte, w*h*2)
		f[0] = n
		if _, err := pw.Write(f); err != nil {
			t.Fatal(err)
		}
	}
	send(1)
	if img, err := src.Next(); err != nil || img.(*YUYV).Pix[0] != 1 {
		t.Fatalf("first frame: %v %v", img, err)
	}
	// the watcher is busy while ten frames come
	for n := byte(2); n <= 11; n++ {
		send(n)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if read, _ := src.counts(); read == 11 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	img, err := src.Next()
	if err != nil || img.(*YUYV).Pix[0] != 11 {
		t.Fatalf("got frame %d, want the newest (11)", img.(*YUYV).Pix[0])
	}
	if _, skipped := src.counts(); skipped != 9 {
		t.Errorf("skipped %d, want 9", skipped)
	}
	// a frame handed out is never written again
	send(12)
	send(13)
	if img.(*YUYV).Pix[0] != 11 {
		t.Error("a frame handed out was overwritten")
	}
	// the last frame is still returned after the pipe ends, then the error
	deadline = time.Now().Add(2 * time.Second)
	for {
		if read, _ := src.counts(); read == 13 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	pw.Close()
	if img, err := src.Next(); err != nil || img.(*YUYV).Pix[0] != 13 {
		t.Fatalf("last frame: %v", err)
	}
	if _, err := src.Next(); err != io.EOF {
		t.Fatalf("after the end: %v, want EOF", err)
	}
}
