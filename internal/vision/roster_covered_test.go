package vision

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// Four select screens where one box was under a cursor on every frame and
// the match went unrecorded (superpc-139). Each box is still found, taken
// for one under a cursor, and what shows of it beside the hand is cut out:
// narrower than the box, the hand's columns gone. SMASHRATE_DUMP=<dir>
// writes the pieces there to look at.
func TestWhatShowsOfABoxUnderACursorIsCutOut(t *testing.T) {
	for f, port := range map[string]int{
		"css-6p-cursor-mid-name.jpg":   4, // 2026-12-06 21:55 やぶ[6P]にき
		"css-6p-cursor-over-name.jpg":  5, // 12-08 22:40 や[5P]にき
		"css-6p-two-cursors-ready.jpg": 6, // 12-12 17:19 け[1P]ゃ[6P]
		"css-4p-cursor-name-end.jpg":   2, // 12-15 19:09 たい[2P]
	} {
		img := officeFrame(t, "roster/"+f)
		boxes, _ := findNameBoxes(img)
		if len(boxes) < port {
			t.Errorf("%s: %d boxes", f, len(boxes))
			continue
		}
		box := boxes[port-1]
		c, ok := uncoveredText(img, box)
		if !ok {
			t.Errorf("%s: nothing cut out of P%d", f, port)
			continue
		}
		for i, b := range boxes {
			if _, ok := uncoveredText(img, b); ok && i != port-1 && !strings.Contains(f, "two-cursors") {
				t.Errorf("%s: P%d has no cursor over it, and a hand was painted out", f, i+1)
			}
		}
		if dir := os.Getenv("SMASHRATE_DUMP"); dir != "" {
			out, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-p%d.jpg", f, port)))
			if err == nil {
				_ = jpeg.Encode(out, c, &jpeg.Options{Quality: 95})
				out.Close()
			}
		}
	}
}

func TestLettersInOrderNameOnePerson(t *testing.T) {
	names := []string{"やぶにき", "けんちゃな", "たいし", "たあしい", "はるか", "はま", "ソルト"}
	for text, want := range map[string]string{
		"やにき":  "やぶにき",
		"やぶに":  "やぶにき",
		"けゃ":   "けんちゃな",
		"け ゃな": "けんちゃな",
		"たい":   "たいし", // side by side in たいし only; たあしい has them apart
		"たし":   "",    // apart in both
		"はる":   "はるか",
		"ソルト":  "ソルト",
		"は":    "",
		"にや":   "",
		"きよし":  "",
	} {
		if got := lettersInOrder(text, names); got != want {
			t.Errorf("%q named %q, want %q", text, got, want)
		}
	}
}

// A reading names nobody who is seated on another box: やにき is やぶにき's,
// but with やぶにき read on another seat the box stays unnamed.
func TestACoveredBoxNamesNobodySeatedElsewhere(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	for _, n := range []string{"やぶにき", "みね", "はるか"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	w, err := NewWatcher(config.Default().Vision, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOCR(constantOCR("やにき"))
	img := officeFrame(t, "roster/css-6p-cursor-over-name.jpg")
	boxes, _ := findNameBoxes(img)
	piece, ok := uncoveredText(img, boxes[4])
	if !ok {
		t.Fatal("nothing cut out of P5")
	}
	if got := w.coveredNameIn([]image.Image{piece}, []string{"みね"}); got != "やぶにき" {
		t.Errorf("named %q, want やぶにき", got)
	}
	if got := w.coveredNameIn([]image.Image{piece}, []string{"やぶにき"}); got != "" {
		t.Errorf("named %q, seated elsewhere", got)
	}
}
