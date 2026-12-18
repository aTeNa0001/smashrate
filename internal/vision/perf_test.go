package vision

import (
	"fmt"
	"hash/fnv"
	"image"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

// TestPerfCaptureLoop measures what the capture loop costs per frame, on
// saved footage replayed the way the office mini PC sees it: 1080p YUYV
// frames with the Switch's 95% picture inside a black border, 30 a second.
// It does nothing unless SMASHRATE_PERF names the footage (a glob of 1 fps
// ring JPEGs, comma-separated globs allowed); run it with -cpuprofile to see
// where the time goes:
//
//	SMASHRATE_PERF='/ft/6p/*/ring/*.jpg' [SMASHRATE_PERF_DB=prod-copy.db] \
//	  [SMASHRATE_PERF_REPEAT=30] go test -run TestPerfCaptureLoop -cpuprofile cpu.out ./internal/vision
//
// SMASHRATE_PERF_DB is a copy of the production database (its learned
// templates make detection cost what it costs live); without it the
// detector knows nothing. Each ring frame stands for one second: it is fed
// SMASHRATE_PERF_REPEAT times (default 30), the clock advancing 1/30 s.
func TestPerfCaptureLoop(t *testing.T) {
	globs := os.Getenv("SMASHRATE_PERF")
	if globs == "" {
		t.Skip("SMASHRATE_PERF not set")
	}
	var files []string
	for _, g := range strings.Split(globs, ",") {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatalf("no footage under %s", globs)
	}
	repeat := 30
	if n, err := strconv.Atoi(os.Getenv("SMASHRATE_PERF_REPEAT")); err == nil && n > 0 {
		repeat = n
	}
	dbPath := ":memory:"
	if p := os.Getenv("SMASHRATE_PERF_DB"); p != "" {
		// a scratch copy: the watcher learns and records into it
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		dbPath = filepath.Join(t.TempDir(), "perf.db")
		if err := os.WriteFile(dbPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, err := core.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var lastID int64
	before, _ := c.Matches(100000, 0)
	for _, m := range before {
		lastID = max(lastID, m.ID)
	}
	cfg := config.Default().Vision
	cfg.FPS = 30
	w, err := NewWatcher(cfg, c, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.async = true // as live: recording runs on the worker, off the loop
	if os.Getenv("SMASHRATE_PERF_OCR") == "empty" {
		// an OCR that reads nothing: the paths live takes when Windows OCR
		// cannot read a tag (a one-letter one) run, which nil OCR skips
		w.SetOCR(constantOCR(""))
	}

	// one frame at a time: held all at once, a long session's frames
	// (4 MB each as YUYV) take gigabytes
	at := time.Date(2026, 11, 27, 12, 0, 0, 0, time.Local)
	w.SetClock(func() time.Time { return at })
	step := time.Second / time.Duration(repeat)
	type kind struct {
		n   int
		sum time.Duration
		max time.Duration
	}
	kinds := map[string]*kind{}
	var all []time.Duration
	// what was read, to compare runs: a speed-up must not change it
	digest := fnv.New64a()
	for _, file := range files {
		img, err := OpenFiles(file).Next()
		if err != nil {
			t.Logf("skipped: %v", err) // a ring file cut short when the PC went down
			continue
		}
		f := boardFrame(img) // the board hands over raw frames, not JPEGs
		label := frameKind(w, f)
		k := kinds[label]
		if k == nil {
			k = &kind{}
			kinds[label] = k
		}
		for i := 0; i < repeat; i++ {
			t0 := time.Now()
			w.Process(f)
			d := time.Since(t0)
			all = append(all, d)
			k.n++
			k.sum += d
			k.max = max(k.max, d)
			at = at.Add(step)
		}
		n := Normalize(f)
		key := "-"
		if r, ok := w.det.Detect(n); ok {
			key = r.Key()
		}
		fmt.Fprintf(digest, "%s|%v|%v|%v\n", key, IsCharacterSelect(n), w.det.IsVictory(n), IsNoSignal(n))
	}
	w.Flush()
	w.Drain()
	fmt.Printf("readings digest %016x\n", digest.Sum64())
	ms, _ := c.Matches(1000, 0)
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		if m.ID <= lastID {
			continue // the copy's own history
		}
		var es []string
		for _, e := range m.Entries {
			es = append(es, fmt.Sprintf("P%d %s(%s) %d", e.Port, e.PlayerName, e.Character, e.Rank))
		}
		fmt.Printf("recorded: %s\n", strings.Join(es, ", "))
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	var total time.Duration
	for _, d := range all {
		total += d
	}
	pct := func(p int) time.Duration { return all[len(all)*p/100] }
	fmt.Printf("%d ring frames x %d = %d frames: mean %v, p50 %v, p90 %v, p99 %v, max %v\n",
		len(files), repeat, len(all), total/time.Duration(len(all)), pct(50), pct(90), pct(99), all[len(all)-1])
	labels := make([]string, 0, len(kinds))
	for l := range kinds {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	for _, l := range labels {
		k := kinds[l]
		fmt.Printf("  %-12s %6d frames  mean %8v  max %8v  (%4.1f%% of the time)\n", l, k.n, k.sum/time.Duration(k.n), k.max, 100*float64(k.sum)/float64(total))
	}
}

// boardFrame is a saved picture as the capture board delivers it: 1080p
// YUYV with the picture inside the office Switch's black border.
func boardFrame(pic image.Image) *YUYV {
	out := NewYUYV(1920, 1080)
	for i := 0; i < len(out.Pix); i += 4 { // black, BT.601 limited range
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = 16, 128, 16, 128
	}
	b := pic.Bounds()
	ox, oy := 48, 27
	if b.Dx() >= 1920 { // a full-size frame: no border to add
		ox, oy = 0, 0
	}
	for y := 0; y < b.Dy() && oy+y < 1080; y++ {
		row := (oy + y) * out.Stride
		for x := 0; x+1 < b.Dx() && ox+x+1 < 1920; x += 2 {
			r0, g0, b0 := rgbAt(pic, b.Min.X+x, b.Min.Y+y)
			r1, g1, b1 := rgbAt(pic, b.Min.X+x+1, b.Min.Y+y)
			y0, u0, v0 := rgbToYUV(r0, g0, b0)
			y1, u1, v1 := rgbToYUV(r1, g1, b1)
			i := row + (ox+x)/2*4
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = y0, uint8((int(u0)+int(u1))/2), y1, uint8((int(v0)+int(v1))/2)
		}
	}
	return out
}

// rgbToYUV is the BT.601 limited-range inverse of yuvToRGB.
func rgbToYUV(r, g, b uint8) (y, u, v uint8) {
	R, G, B := int(r), int(g), int(b)
	return clamp8((66*R+129*G+25*B+128)>>8 + 16),
		clamp8((-38*R-74*G+112*B+128)>>8 + 128),
		clamp8((112*R-94*G-18*B+128)>>8 + 128)
}

// frameKind names what a frame shows, for the per-kind breakdown.
func frameKind(w *Watcher, f *YUYV) string {
	img := Normalize(f)
	switch {
	case IsNoSignal(img):
		return "no-signal"
	case IsCharacterSelect(img):
		return "select"
	}
	if r, ok := w.det.Detect(img); ok {
		return "screen:" + r.Page
	}
	return "other"
}
