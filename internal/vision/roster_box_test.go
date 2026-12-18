package vision

import (
	"path/filepath"
	"testing"
)

// 2026-12-10 22:43 and 23:36: はるか on Donkey Kong was read as かねこ on
// the select screen (one match recorded under his name; one, with かねこ
// "twice", not recorded). The dark portrait beside her name box counted as
// box outline, the box came out 78 px tall for 49 and wider than it is, no
// text was found in it, and its shape matched a box of かねこ's learned the
// same way. A box is as tall and wide as most of its columns say, and its
// text is found: the same tag hashes alike whatever stands beside it.
func TestADarkPortraitBesideANameBoxIsNotPartOfIt(t *testing.T) {
	open := func(name string) ([]uint64, []int) {
		t.Helper()
		img, err := OpenFiles(filepath.Join("testdata", "roster", name)).Next()
		if err != nil {
			t.Fatal(err)
		}
		n := Normalize(img)
		boxes, hidden := findNameBoxes(n)
		var texts []uint64
		var heights []int
		for i, bx := range boxes {
			if hidden[i] {
				t.Errorf("%s: box %d taken for one under a cursor", name, i+1)
			}
			texts = append(texts, textHash(n, bx))
			heights = append(heights, bx.Dy())
		}
		return texts, heights
	}
	for name, want := range map[string]int{"css-5p-dark-portraits.jpg": 5, "css-2p-dark-portrait.jpg": 2} {
		texts, heights := open(name)
		if len(texts) != want {
			t.Fatalf("%s: %d boxes, want %d", name, len(texts), want)
		}
		for i := range texts {
			if texts[i] == 0 {
				t.Errorf("%s: no text found in box %d", name, i+1)
			}
			if d := heights[i] - heights[len(heights)-1]; d > 4 || d < -4 {
				t.Errorf("%s: box %d is %d px tall, the last %d", name, i+1, heights[i], heights[len(heights)-1])
			}
		}
	}
	// はるか's tag reads the same beside Donkey Kong as it did beside Shulk
	// six seconds before, and so does たあしい's on 4P beside Samus
	after, _ := open("css-5p-dark-portraits.jpg")
	before, _ := open("css-5p-dark-portraits-before.jpg")
	two, _ := open("css-2p-dark-portrait.jpg")
	if len(after) != 5 || len(before) != 5 || len(two) != 2 {
		t.Fatal("boxes not found")
	}
	if d := Hamming(after[0], before[0]); d > textSure {
		t.Errorf("はるか's text beside Donkey Kong is %d bits from the one beside Shulk", d)
	}
	if d := Hamming(two[0], before[0]); d > textSure {
		t.Errorf("はるか's text on the 2-player screen is %d bits from the 5-player one", d)
	}
	if d := Hamming(after[0], after[1]); d <= textThreshold {
		t.Errorf("はるか's and かねこ's texts are %d bits apart: not told apart", d)
	}
}
