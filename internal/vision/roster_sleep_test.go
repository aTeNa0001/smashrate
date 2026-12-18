package vision

import (
	"image"
	"testing"
	"time"
)

// 2026-12-05: the select screen at 21:06, a 6-player ready page at 21:12
// caught with 4 of 6 placements, the Switch asleep at 21:12:28, and the
// same page read whole at 23:28:33 when it woke. The two hours asleep must
// not age that select screen out; twenty minutes awake still do.
func TestTheTimeAsleepDoesNotAgeTheSelectScreen(t *testing.T) {
	_, w, _, _ := setupBurst(t, time.Second)
	ns := officeFrame(t, "office/no-signal.jpg")
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation("15:04:05", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return tm.AddDate(2026, 11, 4)
	}
	sel := at("21:06:40")
	w.selFrames = []selFrame{{img: image.NewRGBA(image.Rect(0, 0, 64, 36)), at: sel}}
	w.selAt = sel

	// asleep 21:12:25 (No Signal for 3 s), awake 23:28:31
	w.noSignal(ns, at("21:12:25"))
	w.noSignal(ns, at("21:12:28"))
	if !w.asleep {
		t.Fatal("not asleep after 3 s of No Signal")
	}
	w.noSignal(noise(), at("23:28:31"))
	if w.asleep {
		t.Fatal("still asleep with a picture shown")
	}
	if w.selectFrames(at("23:28:33")) == nil {
		t.Error("the select screen seen 6 minutes of waking time before the ready page was thrown away")
	}
	if w.selectFrames(at("23:50:00")) != nil {
		t.Error("a select screen seen 27 minutes of waking time before still counted")
	}
}
