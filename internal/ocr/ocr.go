// Package ocr reads the player name tag when it is not yet known.
//
// The tag is tried against learned hashes first (see package vision); OCR
// only runs the first time a new tag appears. The recognised name is then
// stored as a hash template, so each tag is OCR'd once. Engines:
//
//   - windows: the OCR built into Windows 10/11 (Windows.Media.Ocr) through a
//     small PowerShell script. No installation, Japanese supported.
//   - command: any external program given as a template, e.g.
//     "tesseract {image} - -l jpn" or a RapidOCR wrapper script.
//   - none: disabled; unknown tags are stashed for manual labelling.
package ocr

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"image/png"
)

// Config selects and tunes the engine.
type Config struct {
	// Engine: "auto" (windows on Windows, none elsewhere), "windows", "command", "none".
	Engine string `toml:"engine"`
	// Command template for engine=command; {image} is replaced by a PNG path.
	Command string `toml:"command"`
	// Language tag for the Windows engine (e.g. "ja", "en").
	Language string `toml:"language"`
	// Scale enlarges the crop before recognition (small tags read better at 3-4x).
	Scale int `toml:"scale"`
	// TimeoutSeconds bounds one recognition.
	TimeoutSeconds int `toml:"timeout_seconds"`
}

// Engine recognises text in an image.
type Engine interface {
	// Recognize returns the recognised lines joined by newlines ("" if nothing).
	Recognize(img image.Image) (string, error)
	Name() string
}

// New builds the configured engine; (nil, nil) when disabled.
func New(cfg Config) (Engine, error) {
	eng := strings.ToLower(strings.TrimSpace(cfg.Engine))
	if eng == "" || eng == "auto" {
		if runtime.GOOS == "windows" {
			eng = "windows"
		} else {
			eng = "none"
		}
	}
	if cfg.Scale <= 0 {
		cfg.Scale = 3
	}
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = 15
	}
	switch eng {
	case "none", "off", "false":
		return nil, nil
	case "windows":
		if runtime.GOOS != "windows" {
			return nil, errors.New("ocr: engine \"windows\" only works on Windows")
		}
		lang := cfg.Language
		if lang == "" {
			lang = "ja"
		}
		return &windowsEngine{lang: lang, scale: cfg.Scale, timeout: time.Duration(cfg.TimeoutSeconds) * time.Second}, nil
	case "command":
		if !strings.Contains(cfg.Command, "{image}") {
			return nil, errors.New("ocr: command must contain {image}")
		}
		return &commandEngine{tmpl: cfg.Command, scale: cfg.Scale, timeout: time.Duration(cfg.TimeoutSeconds) * time.Second}, nil
	}
	return nil, fmt.Errorf("ocr: unknown engine %q", cfg.Engine)
}

// ---------- shared helpers ----------

// prepare enlarges small crops so that text is at least ~50 px tall; crops
// that are already large (pre-processed by the caller) are passed through.
func prepare(img image.Image, scale int) image.Image {
	if img.Bounds().Dy() >= 50 || scale <= 1 {
		return img
	}
	return Upscale(img, scale)
}

// Variants returns the images to try, in order, when reading a label:
// the smooth 4x enlargement (best for katakana name tags) and the isolated
// bright ink on white (best for the bold Latin fighter captions).
//
// A third variant keeps only the white text (near-white and unsaturated)
// as black on white: on the narrow 5-8 player panels the big grey series
// logo behind a caption and the panel's pattern behind a tag pass the
// brightness threshold of the second variant and garble the reading
// (SORA read as "◎RA").
//
// The white text gets a wide white margin, half the text's height: Windows
// OCR drops text that touches the image's edge. Measured on the live
// captions of 2026-11-21 (STEVE, HERO, LINK, MARIO, MINMIN) a 16px margin
// read none of them and a margin of half the height read STEVE, HERO and
// MARIO.
func Variants(crop image.Image) []image.Image {
	up := Upscale(crop, 4)
	out := []image.Image{up}
	if iso, ok := IsolateBright(up, 180, 12); ok {
		out = append(out, iso)
	}
	if wt, ok := isolate(WhiteText(up), 0); ok {
		out = append(out, padWhite(wt, max(16, wt.Rect.Dy()/2)))
	}
	return out
}

// padWhite surrounds g with a white border m pixels wide.
func padWhite(g *image.Gray, m int) *image.Gray {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	out := image.NewGray(image.Rect(0, 0, w+2*m, h+2*m))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	for y := 0; y < h; y++ {
		copy(out.Pix[out.PixOffset(m, y+m):out.PixOffset(m+w, y+m)], g.Pix[g.PixOffset(g.Rect.Min.X, g.Rect.Min.Y+y):g.PixOffset(g.Rect.Min.X+w, g.Rect.Min.Y+y)])
	}
	return out
}

// WhiteText is black where img is white text (every channel above 185 and
// within 45 of each other), white elsewhere.
func WhiteText(img image.Image) *image.Gray {
	b := img.Bounds()
	out := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			r8, g8, b8 := int(r>>8), int(g>>8), int(bl>>8)
			mx, mn := max(r8, max(g8, b8)), min(r8, min(g8, b8))
			v := uint8(255)
			if mn > 185 && mx-mn < 45 {
				v = 0
			}
			out.Pix[out.PixOffset(x, y)] = v
		}
	}
	return out
}

// Upscale enlarges img by an integer factor with bilinear interpolation.
// OCR engines read small UI text far better when it is enlarged smoothly
// (nearest-neighbour blocks confuse them).
func Upscale(img image.Image, factor int) *image.RGBA {
	b := img.Bounds()
	if factor <= 1 {
		out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				out.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return out
	}
	// source as RGBA for fast access
	src := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			src.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	sw, sh := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, sw*factor, sh*factor))
	px := func(x, y int) (float64, float64, float64) {
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		if x >= sw {
			x = sw - 1
		}
		if y >= sh {
			y = sh - 1
		}
		i := src.PixOffset(x, y)
		return float64(src.Pix[i]), float64(src.Pix[i+1]), float64(src.Pix[i+2])
	}
	for y := 0; y < sh*factor; y++ {
		fy := (float64(y)+0.5)/float64(factor) - 0.5
		y0 := int(fy)
		if fy < 0 {
			y0 = -1
		}
		ty := fy - float64(y0)
		for x := 0; x < sw*factor; x++ {
			fx := (float64(x)+0.5)/float64(factor) - 0.5
			x0 := int(fx)
			if fx < 0 {
				x0 = -1
			}
			tx := fx - float64(x0)
			r00, g00, b00 := px(x0, y0)
			r10, g10, b10 := px(x0+1, y0)
			r01, g01, b01 := px(x0, y0+1)
			r11, g11, b11 := px(x0+1, y0+1)
			lerp := func(a, b, t float64) float64 { return a + (b-a)*t }
			r := lerp(lerp(r00, r10, tx), lerp(r01, r11, tx), ty)
			g := lerp(lerp(g00, g10, tx), lerp(g01, g11, tx), ty)
			bl := lerp(lerp(b00, b10, tx), lerp(b01, b11, tx), ty)
			i := out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(r+0.5), uint8(g+0.5), uint8(bl+0.5), 255
		}
	}
	return out
}

// Binarize turns a crop into black text on a white background. Game UI
// text is light on dark with gradients and outlines, which OCR engines
// read poorly; a hard threshold (above thr = text) followed by inversion
// gives them the printed-page look they are trained on.
func Binarize(img image.Image, thr uint8) *image.Gray {
	b := img.Bounds()
	out := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			l := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			v := uint8(255)
			if uint8(l) >= thr {
				v = 0
			}
			out.Pix[out.PixOffset(x, y)] = v
		}
	}
	return out
}

// IsolateBright binarizes img (bright pixels = ink), crops to the ink's
// bounding box with a margin, and returns black ink on white. Used for the
// placement numeral: the bright digit is kept while the dark outline,
// laurels and the semi-transparent series icon behind it are dropped.
// ok is false when nothing bright was found.
func IsolateBright(img image.Image, thr uint8, margin int) (*image.Gray, bool) {
	return isolate(Binarize(img, thr), margin)
}

// isNumeralInk keeps the silver / gold placement numeral and drops the
// green laurels of 1st place and the dark red series icon behind it.
func isNumeralInk(r, g, b uint8) bool {
	l := (299*int(r) + 587*int(g) + 114*int(b)) / 1000
	if l < 120 {
		return false
	}
	green := int(g) > int(r)*115/100 && int(g) > int(b)*3/2
	return !green
}

// isNumeralColour is stricter: the numeral itself is either silver (near
// grey) or gold (yellow with little blue). Skin, hair and most portrait
// colours fail it, which separates the digit from the fighter behind it.
func isNumeralColour(r, g, b uint8) bool {
	mx, mn := int(r), int(r)
	for _, v := range []int{int(g), int(b)} {
		if v > mx {
			mx = v
		}
		if v < mn {
			mn = v
		}
	}
	silver := mx-mn <= 40 && mx >= 120
	gold := int(r) >= 170 && int(g) >= 140 && int(b) <= 110 && int(r)-int(g) <= 70
	bronze := int(r) >= 150 && int(g) >= 80 && int(g) <= 175 && int(b) <= 100 && int(r)-int(g) > 40 && int(r)-int(g) <= 120 // 3rd place
	return silver || gold || bronze
}

// NumeralMask exposes the numeral isolation for inspection (vision regions).
func NumeralMask(img image.Image) (*image.Gray, bool) { return isolateNumeral(img) }

// isolateNumeral finds the placement numeral in a crop that may also
// contain part of the portrait, the series icon or the panel's edge. The
// numeral is bright silver/gold ink surrounded by a dark outline, so it
// forms its own connected component; among the bright components the one
// shaped like a digit (tall, roughly half as wide as high, a good part of
// the crop's height) with the largest area is taken, and only its pixels
// go into the returned black-on-white mask.
func isolateNumeral(img image.Image) (*image.Gray, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ink := make([]bool, w*h)
	coloured := make([]bool, w*h)
	dark := make([]bool, w*h)
	// the crops handed in are opaque RGBA: read their bytes directly (the
	// colour interface allocated per pixel; this runs on many columns of
	// many frames)
	rgba, _ := img.(*image.RGBA)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r8, g8, b8 uint8
			if rgba != nil && rgba.Pix[rgba.PixOffset(b.Min.X+x, b.Min.Y+y)+3] == 255 {
				i := rgba.PixOffset(b.Min.X+x, b.Min.Y+y)
				r8, g8, b8 = rgba.Pix[i], rgba.Pix[i+1], rgba.Pix[i+2]
			} else {
				r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				r8, g8, b8 = uint8(r>>8), uint8(g>>8), uint8(bl>>8)
			}
			ink[y*w+x] = isNumeralInk(r8, g8, b8)
			coloured[y*w+x] = isNumeralColour(r8, g8, b8)
			// the outline is black but anti-aliased, and 1st place's laurels
			// (green) may touch the numeral: both count as "outline"
			green := int(g8) > int(r8)*115/100 && int(g8) > int(b8)*3/2
			dark[y*w+x] = (299*int(r8)+587*int(g8)+114*int(b8))/1000 < 110 || green
		}
	}
	label := make([]int32, w*h)
	type comp struct{ minX, minY, maxX, maxY, area, metallic, border, borderDark int }
	var comps []comp
	stack := make([]int, 0, 256)
	for start := range ink {
		if !ink[start] || label[start] != 0 {
			continue
		}
		id := int32(len(comps) + 1)
		c := comp{minX: w, minY: h, maxX: -1, maxY: -1}
		stack = append(stack[:0], start)
		label[start] = id
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			px, py := p%w, p/w
			c.area++
			if coloured[p] {
				c.metallic++
			}
			if px < c.minX {
				c.minX = px
			}
			if px > c.maxX {
				c.maxX = px
			}
			if py < c.minY {
				c.minY = py
			}
			if py > c.maxY {
				c.maxY = py
			}
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := px+d[0], py+d[1]
				if nx < 0 || ny < 0 || nx >= w || ny >= h {
					c.border++ // the crop edge counts as "not outlined"
					continue
				}
				q := ny*w + nx
				if ink[q] {
					if label[q] == 0 {
						label[q] = id
						stack = append(stack, q)
					}
					continue
				}
				// a pixel just outside the component: the numeral's black outline
				c.border++
				if dark[q] {
					c.borderDark++
				}
			}
		}
		comps = append(comps, c)
	}
	// Among digit-shaped candidates prefer the one most completely ringed by
	// the outline (a portrait's silver armour is bright and large but its
	// surroundings are not uniformly dark); area breaks ties.
	best, bestScore := -1, -1.0
	for i, c := range comps {
		cw, ch := c.maxX-c.minX+1, c.maxY-c.minY+1
		if ch < h*45/100 || ch > h*98/100 {
			continue // too short to be the numeral, or the whole crop
		}
		ratio := float64(cw) / float64(ch)
		if ratio < 0.3 || ratio > 1.0 {
			continue
		}
		if c.area*10 < cw*ch*3 { // digits fill at least 30% of their box
			continue
		}
		if c.metallic*10 < c.area*7 { // mostly silver or gold, unlike skin or hair
			continue
		}
		if c.border == 0 || c.borderDark*2 < c.border { // ringed by the dark outline
			continue
		}
		score := float64(c.borderDark)/float64(c.border) + float64(c.area)/float64(w*h)*0.1
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return nil, false
	}
	c := comps[best]
	out := image.NewGray(image.Rect(0, 0, c.maxX-c.minX+1, c.maxY-c.minY+1))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	id := int32(best + 1)
	for y := c.minY; y <= c.maxY; y++ {
		for x := c.minX; x <= c.maxX; x++ {
			if label[y*w+x] == id {
				out.Pix[out.PixOffset(x-c.minX, y-c.minY)] = 0
			}
		}
	}
	return out, true
}

func isolate(bw *image.Gray, margin int) (*image.Gray, bool) {
	w, h := bw.Rect.Dx(), bw.Rect.Dy()
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bw.Pix[bw.PixOffset(x, y)] == 0 {
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < 0 || maxX-minX < 2 || maxY-minY < 4 {
		return nil, false
	}
	out := image.NewGray(image.Rect(0, 0, maxX-minX+1+2*margin, maxY-minY+1+2*margin))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			out.Pix[out.PixOffset(x-minX+margin, y-minY+margin)] = bw.Pix[bw.PixOffset(x, y)]
		}
	}
	return out, true
}

// GlyphSignature reduces the bright glyph in img (a placement numeral) to a
// 64-bit shape code: the isolated ink is scaled onto an 8x8 grid and each
// cell is 1 when more than half of it is ink. It does not depend on where
// in the crop the glyph sits, its size, or the column's background, so one
// learned signature per digit covers every column. ok is false when no
// glyph was found.
func GlyphSignature(img image.Image) (uint64, bool) {
	iso, ok := isolateNumeral(img)
	if !ok {
		return 0, false
	}
	w, h := iso.Rect.Dx(), iso.Rect.Dy()
	var sig uint64
	for gy := 0; gy < 8; gy++ {
		for gx := 0; gx < 8; gx++ {
			x0, x1 := gx*w/8, (gx+1)*w/8
			y0, y1 := gy*h/8, (gy+1)*h/8
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if y1 <= y0 {
				y1 = y0 + 1
			}
			ink, n := 0, 0
			for y := y0; y < y1 && y < h; y++ {
				for x := x0; x < x1 && x < w; x++ {
					if iso.Pix[iso.PixOffset(x, y)] == 0 {
						ink++
					}
					n++
				}
			}
			sig <<= 1
			if n > 0 && ink*2 > n {
				sig |= 1
			}
		}
	}
	return sig, true
}

func writeTempPNG(img image.Image) (string, error) {
	f, err := os.CreateTemp("", "smashrate-ocr-*.png")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func runCapture(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// ---------- windows ----------

//go:embed winocr.ps1
var winScript []byte

type windowsEngine struct {
	lang    string
	scale   int
	timeout time.Duration
	once    sync.Once
	script  string
	initErr error
	server  *lineServer // one powershell.exe kept running (see winocr.ps1 -Serve)
}

func (w *windowsEngine) Name() string { return "windows" }

func (w *windowsEngine) Recognize(img image.Image) (string, error) {
	return w.RecognizeLang(img, w.lang)
}

// RecognizeLang reads img with the OCR model of lang ("en" for the fighter
// captions). When that model is not installed Windows falls back to the
// user's languages, so asking for it is always safe.
func (w *windowsEngine) RecognizeLang(img image.Image, lang string) (string, error) {
	w.once.Do(func() {
		dir := filepath.Join(os.TempDir(), "smashrate")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			w.initErr = err
			return
		}
		w.script = filepath.Join(dir, "winocr.ps1")
		w.initErr = os.WriteFile(w.script, winScript, 0o644)
		// powershell.exe (5.1) has the WinRT projection; pwsh 7 does not.
		w.server = &lineServer{name: "powershell.exe", args: []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", w.script, "-Serve"}}
	})
	if w.initErr != nil {
		return "", w.initErr
	}
	path, err := writeTempPNG(prepare(img, w.scale))
	if err != nil {
		return "", err
	}
	defer os.Remove(path)
	text, err := w.server.ask(lang+"\t"+path, w.timeout)
	var bad errRead
	switch {
	case err == nil:
		if !utf8.ValidString(text) {
			return "", errors.New("ocr: output is not UTF-8 (console encoding); rebuild with the current winocr.ps1")
		}
		return text, nil
	case errors.As(err, &bad):
		return "", err
	}
	// the helper would not start or stopped answering: one powershell.exe
	// for this image, as before the helper
	log.Printf("ocr: %v; reading this one with a fresh powershell.exe", err)
	ctx, cancel := context.WithTimeout(context.Background(), w.timeout)
	defer cancel()
	text, err = runCapture(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", w.script, "-Path", path, "-Lang", lang)
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(text) {
		return "", errors.New("ocr: output is not UTF-8 (console encoding); rebuild with the current winocr.ps1")
	}
	return text, nil
}

// ---------- external command ----------

type commandEngine struct {
	tmpl    string
	scale   int
	timeout time.Duration
}

func (c *commandEngine) Name() string { return "command" }

func (c *commandEngine) Recognize(img image.Image) (string, error) {
	path, err := writeTempPNG(prepare(img, c.scale))
	if err != nil {
		return "", err
	}
	defer os.Remove(path)
	line := strings.ReplaceAll(c.tmpl, "{image}", path)
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return "", errors.New("ocr: empty command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	return runCapture(ctx, parts[0], parts[1:]...)
}

// LangEngine is an Engine that can be told which language to read.
type LangEngine interface {
	RecognizeLang(img image.Image, lang string) (string, error)
}
