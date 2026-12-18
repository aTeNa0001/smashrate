package vision

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// The office's Switch shrinks its picture to 95% inside a black border
// (2026-11-22: nothing recorded all day). These are its frames.

func officeFrame(t *testing.T, name string) image.Image {
	t.Helper()
	img, err := OpenFiles(filepath.Join("testdata", name)).Next()
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// The border is found on the office's frames, on full-size and half-size
// ones alike, and on none of the frames captured at full size at home.
func TestTheShrunkPictureIsFound(t *testing.T) {
	for name, want := range map[string]image.Rectangle{
		"office/results-3p-bordered-mii-pikachu-lucas.jpg": image.Rect(48, 27, 1872, 1053),
		"victory/victory-2p-zss.jpg":                       image.Rect(48, 27, 1872, 1053),
		"cards/cards-3p-zelda-joker-pikachu.jpg":           image.Rect(24, 14, 936, 527),
		"cards/cards-2p-lucina-iceclimbers-a.jpg":          image.Rect(24, 14, 936, 527),
	} {
		got, ok := ActiveArea(officeFrame(t, name))
		if !ok || !near(got, want) {
			t.Errorf("%s: area %v (%v), want %v", name, got, ok, want)
		}
	}
	home, _ := filepath.Glob(filepath.Join("testdata", "corpus", "*.jpg"))
	for _, f := range home {
		img, _ := OpenFiles(f).Next()
		if r, ok := ActiveArea(img); ok && r != img.Bounds() {
			t.Errorf("%s: a border found on a full picture: %v", filepath.Base(f), r)
		}
	}
}

// The 3-player results screen on the shrunk picture is read with the
// templates learned at home on a full one: three players, placements
// 1/3/2. Read as the frame came, it was not.
func TestThreePlayerResultsOnTheShrunkPicture(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	home := officeFrame(t, "corpus/results-3p-humans.jpg")
	if err := TeachPage(c, cfg, home, 3, "", PageResults, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	det, _ := NewDetector(cfg, c)
	office := officeFrame(t, "office/results-3p-bordered-mii-pikachu-lucas.jpg")
	r, ok := det.Detect(Normalize(office))
	if !ok || r.Players != 3 || r.Page != PageResults {
		t.Fatalf("not read as the 3-player results screen: %+v", r)
	}
	for i, want := range []int{1, 3, 2} {
		if r.Slots[i].Rank != want {
			t.Errorf("P%d: placement %d, want %d (dist %d)", i+1, r.Slots[i].Rank, want, r.Slots[i].RankDist)
		}
	}
}

// A screen template with next to nothing in it is never learned and, if
// one is in the database already, never used: the ones learned at the
// office by pressing "results screen, 2 players" on the 3-player screen
// took that screen (and a computer desktop) for a 2-player one.
func TestBlankScreenTemplatesAreIgnored(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	cfg := config.Default().Vision
	office := Normalize(officeFrame(t, "office/results-3p-bordered-mii-pikachu-lucas.jpg"))
	if err := TeachPage(c, cfg, office, 2, "", PageResults, nil, nil, nil); err == nil {
		t.Error("the 3-player screen was learned as the 2-player one")
	}
	// the templates as they were learned live
	_ = c.AddTemplate(KindScreen, "results:2", 0x0101000000000000)
	_ = c.AddTemplate(KindBand, "results:2", 0xe1c1f07f6040330f)
	if err := TeachPage(c, cfg, officeFrame(t, "corpus/results-3p-humans.jpg"), 3, "", PageResults, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	det, _ := NewDetector(cfg, c)
	if n := det.TemplateCount(KindScreen); n != 1 {
		t.Errorf("%d screen templates loaded, want only the 3-player one", n)
	}
	if r, ok := det.Detect(office); !ok || r.Players != 3 {
		t.Errorf("read as %+v, want the 3-player screen", r)
	}
	dark := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	if r, ok := det.Detect(dark); ok {
		t.Errorf("a black frame read as %+v", r)
	}
}

// The 3-player card page (shown at the start of the results screen, and
// left up for a minute at the office) is read: placements 3/2/1, no CPU.
func TestThreePlayerCardPageIsRead(t *testing.T) {
	c, _ := core.Open(":memory:")
	defer c.Close()
	det, _ := NewDetector(config.Default().Vision, c)
	r, ok := det.Detect(Normalize(officeFrame(t, "cards/cards-3p-zelda-joker-pikachu.jpg")))
	if !ok || !r.Cards || r.Players != 3 {
		t.Fatalf("not read as the 3-player card page: %+v", r)
	}
	for i, want := range []int{3, 2, 1} {
		s := r.Slots[i]
		if s.Rank != want || s.GreyPanel || s.Placeholder {
			t.Errorf("card %d: placement %d grey %v, want %d and a person", i+1, s.Rank, s.GreyPanel, want)
		}
	}
}

// One match read several times as its panels flip (2026-11-23 23:21: a
// 4-player match recorded three times, with one, two and three people) is
// one record: a reading naming more people corrects it, one naming fewer
// is dropped.
func TestOneMatchReadAgainIsOneRecord(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	clock := time.Date(2026, 11, 23, 23, 21, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	layout, _ := w.cfg.Layout(2, "")
	read := func(second SlotReading) {
		w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
			{Port: 1, Rank: 2, Name: "Taro", Char: "mario"}, second}})
	}
	read(SlotReading{Port: 2, Rank: 1, Placeholder: true, Char: "link"}) // read as a CPU
	read(SlotReading{Port: 2, Rank: 1, Name: "Hanako", Char: "link"})
	read(SlotReading{Port: 2, Rank: 1, Placeholder: true}) // a half-flipped panel
	ms, _ := c.Matches(10, 0)
	if len(ms) != 1 {
		t.Fatalf("%d matches recorded, want 1", len(ms))
	}
	for _, e := range ms[0].Entries {
		if e.Port == 2 && (e.PlayerName != "Hanako" || e.CPU) {
			t.Errorf("P2 is %q (CPU %v), want Hanako", e.PlayerName, e.CPU)
		}
	}
	if !ms[0].Rated {
		t.Error("the corrected match is not rated")
	}
	// other placements for the same people with no match played since: the
	// same screen read better (an inferred placement read directly), the
	// record is corrected
	flipped := &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 1, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 2, Name: "Hanako", Char: "link"}}}
	w.handle(f1, nil, flipped)
	ms, _ = c.Matches(10, 0)
	if len(ms) != 1 {
		t.Fatalf("%d matches after re-reading the placements, want 1", len(ms))
	}
	for _, e := range ms[0].Entries {
		if e.Port == 1 && e.Rank != 1 {
			t.Errorf("P1 placed %d after the correction, want 1", e.Rank)
		}
	}
	// a match played, then another result: a new record
	for i := 0; i < 40; i++ {
		clock = clock.Add(time.Second)
		img := image.NewRGBA(image.Rect(0, 0, 640, 360))
		paint(img, img.Bounds(), int64(2000+i))
		w.Process(img)
	}
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 2, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 1, Name: "Hanako", Char: "link"}}})
	if ms, _ := c.Matches(10, 0); len(ms) != 2 {
		t.Errorf("%d matches after another match, want 2", len(ms))
	}
}

// Capture stopped on the results screen shows that screen again when it
// resumes, minutes later or after a restart: it is not a new match unless
// one was played in between (a moving picture for playedEnough).
func TestTheSameResultsAfterAPauseIsOneRecord(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	clock := time.Date(2026, 11, 23, 23, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	layout, _ := w.cfg.Layout(2, "")
	result := &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 1, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 2, Name: "Hanako", Char: "link"}}}
	count := func() int {
		ms, _ := c.Matches(10, 0)
		return len(ms)
	}
	w.handle(f1, nil, result)
	clock = clock.Add(10 * time.Minute) // paused, then resumed on the same screen
	w.handle(f1, nil, result)
	if n := count(); n != 1 {
		t.Fatalf("after a pause: %d matches, want 1", n)
	}
	// a restart: the last match is read back from the database
	w2, err := NewWatcher(w.cfg, c, t.TempDir(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	w2.now = func() time.Time { return clock }
	w2.handle(f1, nil, result)
	if n := count(); n != 1 {
		t.Fatalf("after a restart: %d matches, want 1", n)
	}
	// a static picture (No Signal) for minutes is no match
	still := noise()
	for i := 0; i < 120; i++ {
		clock = clock.Add(time.Second)
		w2.Process(still)
	}
	w2.handle(f1, nil, result)
	if n := count(); n != 1 {
		t.Fatalf("after a still picture: %d matches, want 1", n)
	}
	// a match played: the same result again is a new match
	for i := 0; i < 40; i++ {
		clock = clock.Add(time.Second)
		img := image.NewRGBA(image.Rect(0, 0, 640, 360))
		paint(img, img.Bounds(), int64(1000+i))
		w2.Process(img)
	}
	w2.handle(f1, nil, result)
	if n := count(); n != 2 {
		t.Fatalf("after a match: %d matches, want 2", n)
	}
}

// After a restart the play seen before it is forgotten: the same two
// people with the other one winning, hours after the last record, is
// another match and not that record read better (2026-12-12: #423 at
// 05:35, two rematches, the Switch asleep on the last one's victory
// screen, the PC restarted at 06:31; at the 16:51 wake the last match's
// results replaced #423's). Minutes after the record it still corrects it
// (a restart right after a record, its screen still up).
func TestOtherPlacementsLongAfterARestartIsAnotherMatch(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	layout, _ := w.cfg.Layout(2, "")
	reading := func(first int) *Reading {
		return &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
			{Port: 1, Rank: first, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 3 - first, Name: "Hanako", Char: "link"}}}
	}
	restart := func(after time.Duration) *Watcher {
		t.Helper()
		w2, err := NewWatcher(w.cfg, c, t.TempDir(), func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(after)
		w2.now = func() time.Time { return at }
		return w2
	}
	w.handle(f1, nil, reading(2)) // recorded now: Hanako won
	restart(time.Minute).handle(f1, nil, reading(1))
	ms, _ := c.Matches(10, 0)
	if len(ms) != 1 {
		t.Fatalf("a minute after the record: %d matches, want the one corrected", len(ms))
	}
	for _, e := range ms[0].Entries {
		if e.Port == 1 && e.Rank != 1 {
			t.Errorf("P1 placed %d after the correction, want 1", e.Rank)
		}
	}
	restart(11*time.Hour).handle(f1, nil, reading(2))
	if ms, _ = c.Matches(10, 0); len(ms) != 2 {
		t.Fatalf("eleven hours after the record: %d matches, want 2", len(ms))
	}
	// the same placements as the last record is still that screen again
	restart(12*time.Hour).handle(f1, nil, reading(2))
	if ms, _ = c.Matches(10, 0); len(ms) != 2 {
		t.Errorf("the last record's screen after a restart: %d matches, want 2", len(ms))
	}
	// ... unless a victory screen came first: a rematch with the same
	// winner (2026-12-15 23:31, after #486)
	w3 := restart(13 * time.Hour)
	w3.kitVictoryAt = w3.now().Add(-5 * time.Second)
	w3.handle(f1, nil, reading(2))
	if ms, _ = c.Matches(10, 0); len(ms) != 3 {
		t.Errorf("a victory screen, then the last record's placements, after a restart: %d matches, want 3", len(ms))
	}
}

// A reading with no placement at all is not recorded and creates nobody:
// a desktop or a transition the screen templates let through.
func TestAReadingWithoutPlacementsCreatesNobody(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	layout, _ := w.cfg.Layout(2, "")
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{{Port: 1}, {Port: 2}}})
	ps, err := c.Players()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name != "Taro" && p.Name != "Hanako" && p.Name != core.CPUName {
			t.Errorf("player %q created", p.Name)
		}
	}
	if ms, _ := c.Matches(10, 0); len(ms) != 0 {
		t.Errorf("recorded: %+v", ms)
	}
}

// A re-read whose placement was guessed from the others (one column unread)
// does not overwrite placements read directly: with a tie the guess is
// wrong.
// 2026-11-26: a 6-player match's results page read 1P's tag as another
// name; the ready page 6 s later, with the select screen, read it right.
// The same placement on every port with no match played in between is one
// match, whatever the names: it was recorded twice.
func TestOneMatchReadWithAnotherNameIsOneRecord(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	clock := time.Date(2026, 11, 26, 21, 5, 29, 0, time.UTC)
	w.now = func() time.Time { return clock }
	layout, _ := w.cfg.Layout(2, "")
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 2, Name: "Jiro", Char: "mario"}, {Port: 2, Rank: 1, Name: "Hanako", Char: "link"}}})
	clock = clock.Add(6 * time.Second)
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 2, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 1, Name: "Hanako"}}})
	if ms, _ := c.Matches(10, 0); len(ms) != 1 {
		t.Fatalf("%d matches recorded, want 1", len(ms))
	}
}

// The record worker ran 1.5-2.5 minutes behind the screen on 2026-11-26.
// Whether a match was played between two readings goes by when their
// screens appeared, not by when the worker reads them: play seen after a
// screen must not make it a new match (nor the next match's results, read
// late, look like a re-read).
func TestPlayIsCountedByWhenTheScreenAppeared(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	clock := time.Date(2026, 11, 26, 21, 5, 29, 0, time.UTC)
	w.now = func() time.Time { return clock }
	layout, _ := w.cfg.Layout(2, "")
	reading := func() *Reading {
		return &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
			{Port: 1, Rank: 2, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 1, Name: "Hanako", Char: "link"}}}
	}
	first := clock
	w.runRecord(&recordJob{img: f1, merged: reading(), start: first})
	play := func(seconds int) {
		for i := 0; i < seconds; i++ {
			clock = clock.Add(time.Second)
			img := image.NewRGBA(image.Rect(0, 0, 640, 360))
			paint(img, img.Bounds(), int64(3000+int(clock.Unix()%1000)))
			w.Process(img)
		}
	}
	play(90) // the next match, while the worker is still on the screen below
	w.runRecord(&recordJob{img: f1, merged: reading(), start: first.Add(6 * time.Second)})
	if ms, _ := c.Matches(10, 0); len(ms) != 1 {
		t.Fatalf("%d matches after the same screen read late, want 1", len(ms))
	}
	// the next match's results, the same placements, seen after the play
	w.runRecord(&recordJob{img: f1, merged: reading(), start: clock})
	if ms, _ := c.Matches(10, 0); len(ms) != 2 {
		t.Fatalf("%d matches after another match, want 2", len(ms))
	}
}

func TestAGuessedPlacementDoesNotOverwriteARecord(t *testing.T) {
	c, w, f1, _ := setupBurst(t, 0)
	clock := time.Date(2026, 11, 25, 17, 31, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	layout, _ := w.cfg.Layout(2, "")
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 1, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 2, Name: "Hanako", Char: "link"}}})
	w.handle(f1, nil, &Reading{Players: 2, Page: PageResults, Layout: layout, Slots: []SlotReading{
		{Port: 1, Rank: 2, Name: "Taro", Char: "mario"}, {Port: 2, Rank: 1, Inferred: true, Name: "Hanako", Char: "link"}}})
	ms, _ := c.Matches(10, 0)
	if len(ms) != 1 {
		t.Fatalf("%d matches, want 1", len(ms))
	}
	for _, e := range ms[0].Entries {
		if e.Port == 1 && e.Rank != 1 {
			t.Errorf("P1 placed %d, want 1 as read", e.Rank)
		}
	}
}
