package vision

import (
	"image"
	"image/color"
	"testing"
	"time"
)

// 2026-12-16: a team battle's select screen at 18:00:59, the Switch asleep
// on its victory screen at 18:04:37, the capture input on someone's Mac
// 18:04:53-19:08 and 20:20-21:15, and the match's ready page at the 21:17
// wake. The two hours of desktop must not age that select screen out: the
// console's picture has a black border, the desktop fills the frame. The
// same hours of the console's own picture still do.
func TestAnotherMachinesPictureDoesNotAgeTheSelectScreen(t *testing.T) {
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation("15:04:05", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return tm.AddDate(2026, 11, 15)
	}
	// a 320x180 frame, grey, moving a little; bordered: black outside 95%
	frame := func(bordered bool, i int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 320, 180))
		for y := 0; y < 180; y++ {
			for x := 0; x < 320; x++ {
				v := uint8(120 + (x*7+y*13+i*31)%80)
				if bordered && (x < 8 || x >= 312 || y < 4 || y >= 176) {
					v = 0
				}
				img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
			}
		}
		return img
	}
	for _, c := range []struct {
		name     string
		bordered bool
		kept     bool
	}{
		{"a desktop", false, true},
		{"the console", true, false},
	} {
		_, w, _, _ := setupBurst(t, time.Second)
		clock := at("18:00:59")
		w.now = func() time.Time { return clock }
		w.Process(frame(true, 0)) // the console's border is known
		w.selFrames = []selFrame{{img: image.NewRGBA(image.Rect(0, 0, 64, 36)), at: clock}}
		w.selAt, w.selArea = clock, image.Rect(8, 4, 312, 176)
		i := 0
		for clock = at("18:04:53"); clock.Before(at("21:15:00")); clock = clock.Add(20 * time.Second) {
			i++
			w.Process(frame(c.bordered, i))
		}
		clock = at("21:17:21")
		w.Process(frame(true, i+1))
		if got := w.selectFrames(clock) != nil; got != c.kept {
			t.Errorf("three hours of %s after the select screen: kept %v, want %v", c.name, got, c.kept)
		}
	}
}
