package ocr

import (
	"image"
	"image/color"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/characters"
)

// The captions on the results screen of a Japanese console, as seen live
// (2026-11-17/18): some use the Japanese romanisation (MURABITO, PURIN,
// KOOPA, PACKUN FLOWER), two-line ones arrive with a line break.
func TestMatchCharacterReadsJapaneseConsoleCaptions(t *testing.T) {
	cases := map[string]string{
		"LUCINA": "lucina", "PURIN": "jigglypuff", "IKE": "ike", "MURABITO": "villager",
		"BANJO\n& KAZOOIE": "banjo_kazooie", "BYLETH": "byleth", "YOUNG LINK": "young_link",
		"TERRY": "terry", "SEPHIROTH": "sephiroth", "SORA": "sora", "Wii Fit\nTRAINER": "wii_fit_trainer",
		"DONKEY\nKONG": "donkey_kong", "LITTLE MAC": "little_mac", "MARIO": "mario",
		"PACKUN\nFLOWER": "piranha_plant", "KOOPA": "bowser", "ZERO SUIT\nSAMUS": "zero_suit_samus",
		"LINK": "link", "WARIO": "wario", "YOSHI": "yoshi", "MARTH": "marth", "SIMON": "simon",
		"KIRBY": "kirby", "ZELDA": "zelda", "HERO": "hero", "MINMIN": "min_min", "SAMUS": "samus",
		"RYU": "ryu", "KAZUYA": "kazuya", "HIKARI": "pyra_mythra",
	}
	for text, want := range cases {
		got, ok := MatchCharacter(text)
		if !ok || got != want {
			t.Errorf("%q: got %q (%v), want %q", text, got, ok, want)
		}
	}
}

func TestPlausibleName(t *testing.T) {
	for _, s := range []string{"はるか", "ぎんぴか", "レンジでチンたなはわ", "つゆだく", "Taro", "ゆげどおしをまたあか"} {
		if !PlausibleName(s) {
			t.Errorf("%q should be a plausible name", s)
		}
	}
	for _, s := range []string{"ア.ン", "a", "、、、るか", "◆◆", ""} {
		if PlausibleName(s) {
			t.Errorf("%q should not become a player", s)
		}
	}
}

func TestMatchNameFoldsWhatSmallTagsLose(t *testing.T) {
	known := []string{"ぎんぴか", "つゆだく", "はるか", "レンジでチンたなはわ", "ゆげどおしをまたあか"}
	for text, want := range map[string]string{
		"きんひか": "ぎんぴか", "つゆたく": "つゆだく", "っゆだく": "つゆだく",
		"ゆけとおしをまたあか": "ゆげどおしをまたあか", "レンシでチンたなはわ": "レンジでチンたなはわ",
	} {
		if got := MatchName(text, known); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if got := MatchName("たろう", known); got != "" {
		t.Errorf("a different name must not match: %q", got)
	}
}

// Readings OCR made of the narrow 7- and 8-player captions on 2026-11-18:
// the garbled ones must not be matched to anyone, the merely misspelt ones
// still must be.
func TestMatchCharacterRejectsGarbledCaptions(t *testing.T) {
	for _, s := range []string{"◎R", "AC", "A◎", "Rー◎", "町礼EMAC", "盟U盟引す", "2E55", "uNK", "JS◎RA"} {
		if got, ok := MatchCharacter(s); ok {
			t.Errorf("%q matched %q; a garbled reading must not name a fighter", s, got)
		}
	}
	for s, want := range map[string]string{"SEPHIRTH": "sephiroth", "PONKEVKONG": "donkey_kong", "DADSY": "daisy", "SAMUSj": "samus", "WiiFitTRAINERI": "wii_fit_trainer", "IKAZUYAI": "kazuya", `\@EACH`: "peach", "sORA": "sora"} {
		if got, ok := MatchCharacter(s); !ok || got != want {
			t.Errorf("%q: got %q (%v), want %q", s, got, ok, want)
		}
	}
}

func TestMatchNamePrefixTakesAGarbledTail(t *testing.T) {
	known := []string{"はるか", "あかなはらや", "つゆだく", "ゆげどおしをまたあか", "レンジでチンたなはわ"}
	for text, want := range map[string]string{
		"あかなワ":  "あかなはらや", // live 2026-11-21
		"あかなは":  "あかなはらや",
		"っゆだ":   "つゆだく", // folded
		"レンシで1": "レンジでチンたなはわ",
	} {
		if got := MatchNamePrefix(text, known); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	for _, text := range []string{"あか", "たろう", "あかなはらやまだ", ""} {
		if got := MatchNamePrefix(text, known); got != "" {
			t.Errorf("%q must stay a new name, got %q", text, got)
		}
	}
	// two known names share the start: ambiguous, nothing is guessed
	if got := MatchNamePrefix("あかなワ", append(known, "あかなし")); got != "" {
		t.Errorf("ambiguous prefix matched %q", got)
	}
}

// The white-text variant keeps a margin of at least half the text's height
// on every side: Windows OCR drops text that touches the image's edge.
func TestWhiteTextVariantHasAWideMargin(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 120, 30))
	for y := 8; y < 22; y++ {
		for x := 10; x < 110; x++ {
			img.Set(x, y, color.RGBA{240, 240, 240, 255})
		}
	}
	vs := Variants(img)
	wt, ok := vs[len(vs)-1].(*image.Gray)
	if !ok {
		t.Fatalf("last variant is %T, want the white-text one", vs[len(vs)-1])
	}
	minX, minY, maxX, maxY := wt.Rect.Dx(), wt.Rect.Dy(), -1, -1
	for y := 0; y < wt.Rect.Dy(); y++ {
		for x := 0; x < wt.Rect.Dx(); x++ {
			if wt.GrayAt(x, y).Y == 0 {
				minX, minY, maxX, maxY = min(minX, x), min(minY, y), max(maxX, x), max(maxY, y)
			}
		}
	}
	h := maxY - minY + 1
	if minY < h/2 || wt.Rect.Dy()-1-maxY < h/2 || minX < h/2 || wt.Rect.Dx()-1-maxX < h/2 {
		t.Fatalf("ink %d..%d x %d..%d in %v: margin under half the height %d", minX, maxX, minY, maxY, wt.Rect, h)
	}
}

// A garbled fragment of one to three letters names no fighter unless it is
// a fighter's full name: live, an IKE caption misread short was resolved
// by prefix to Olimar ("alph") and learned.
func TestShortCaptionReadingsNeedAnExactName(t *testing.T) {
	letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for _, a := range letters {
		for _, b := range append([]rune{0}, []rune(letters)...) {
			for _, c := range append([]rune{0}, []rune(letters)...) {
				s := string(a)
				if b != 0 {
					s += string(b)
				}
				if c != 0 {
					if b == 0 {
						continue
					}
					s += string(c)
				}
				if key, ok := MatchCharacter(s); ok {
					if ch, exact := characters.ResolveExact(s); !exact || ch.Key != key {
						t.Errorf("%q named %s without being its name", s, key)
					}
				}
			}
		}
	}
	for s, want := range map[string]string{"IKE": "ike", "RYU": "ryu", "ROB": "rob", "IKE0": "ike"} {
		if got, ok := MatchCharacter(s); !ok || got != want {
			t.Errorf("%q: got %q (%v), want %s", s, got, ok, want)
		}
	}
}

// 2026-12-01/02: ぱん's KOOPA Jr. caption, its "Jr." half under the
// placement numeral, read by Windows OCR on the live panels; Bowser's own
// caption read a clean KOOPA in every variant.
func TestKoopaWithAStrayGlyphIsKoopaJr(t *testing.T) {
	for _, s := range []string{"KOOPA山", "KOOPA第", "kOOPA』", "KOOPA Jr.", "K00PA山"} {
		if key, ok := MatchCharacter(s); !ok || key != "bowser_jr" {
			t.Errorf("%q read as %q (%v), want bowser_jr", s, key, ok)
		}
	}
	for _, s := range []string{"KOOPA", "BOWSER"} {
		if key, ok := MatchCharacter(s); !ok || key != "bowser" {
			t.Errorf("%q read as %q (%v), want bowser", s, key, ok)
		}
	}
}

// 2026-12-02 17:31 (#188): ぱん on Ludwig, a Bowser Jr. costume, captioned
// LUDWIG, and the fighter went unread.
func TestKoopalingCaptionsAreBowserJr(t *testing.T) {
	for _, s := range []string{"LUDWIG", "LARRY", "WENDY", "IGGY", "MORTON", "LEMMY"} {
		if key, ok := MatchCharacter(s); !ok || key != "bowser_jr" {
			t.Errorf("%q read as %q (%v), want bowser_jr", s, key, ok)
		}
	}
	if key, ok := MatchCharacter("ROY"); !ok || key != "roy" {
		t.Errorf("ROY read as %q (%v), want roy", key, ok)
	}
}
