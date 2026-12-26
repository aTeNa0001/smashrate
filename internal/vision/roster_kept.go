package vision

import (
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The select screen is kept in memory only, so a restart while the Switch
// sleeps on an unrecorded ready page loses the names of that match: on wake
// the page is read with no roster (2026-12-06 23:45: a 3-player ready page
// slept on, the 01:11 deploy restarted the server, and at the 14:37 wake
// 3P was unknown). So the select screen is written to disk when the Switch
// goes to sleep, and read back at start when the server was down only a
// short while, with the Switch asleep throughout.
//
// data/select-kept/ holds state.json and one PNG (lossless: name boxes are
// matched by hash) per frame. While the Switch sleeps, the file's time is
// touched at every probe; when it wakes, the folder is removed: a select
// screen kept from before a wake is never read back.

const (
	keptDirName = "select-kept"
	keptState   = "state.json"
	// keptDown is how long the server may have been down (since the last
	// probe that saw No Signal) for the kept select screen to be read back:
	// a swap takes about a minute; a longer gap may have seen play.
	keptDown = 10 * time.Minute
)

type keptFrame struct {
	File string
	At   time.Time
	Min  image.Point // the frame's bounds start inside the full capture
}

type keptSelect struct {
	SelAt, SelAdded time.Time
	Slept           time.Duration // selSlept when the Switch went to sleep
	AsleepAt        time.Time
	Area            image.Rectangle
	Frames          []keptFrame
	Seen            [][]keptFrame
	Boxes           []image.Rectangle
	List            []time.Time
}

// selectKeeper serialises the writes; gen is the newest request, and a save
// overtaken by a later save or removal writes nothing.
type selectKeeper struct {
	mu  sync.Mutex
	gen uint64
	wg  sync.WaitGroup
}

func (w *Watcher) keptDir() string { return filepath.Join(w.dataDir, keptDirName) }

// saveSelect writes the select screen to disk in the background. Called
// when the Switch goes to sleep. Capture goroutine only.
func (w *Watcher) saveSelect(asleepAt time.Time) {
	if !w.keepSel || w.dataDir == "" {
		return
	}
	if len(w.selFrames) == 0 || asleepAt.Sub(w.selAt)-w.selSlept > rosterMaxAge {
		w.dropKeptSelect() // nothing a wake could still use
		return
	}
	st := keptSelect{SelAt: w.selAt, SelAdded: w.selAdded, Slept: w.selSlept, AsleepAt: asleepAt, Area: w.selArea, Boxes: w.selBoxes, List: w.selList}
	files := map[image.Image]string{}
	var imgs []image.Image
	ref := func(f selFrame) keptFrame {
		name, ok := files[f.img]
		if !ok {
			name = fmt.Sprintf("%02d.png", len(imgs))
			files[f.img] = name
			imgs = append(imgs, f.img)
		}
		return keptFrame{File: name, At: f.at, Min: f.img.Bounds().Min}
	}
	for _, f := range w.selFrames {
		st.Frames = append(st.Frames, ref(f))
	}
	for _, fs := range w.selSeen {
		var row []keptFrame
		for _, f := range fs {
			row = append(row, ref(f))
		}
		st.Seen = append(st.Seen, row)
	}
	k := &w.keeper
	k.mu.Lock()
	k.gen++
	gen := k.gen
	k.mu.Unlock()
	k.wg.Add(1)
	go func() {
		defer k.wg.Done()
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.gen != gen {
			return
		}
		if err := writeKept(w.keptDir(), st, imgs); err != nil {
			log.Printf("vision: keeping the select screen: %v", err)
		}
	}()
}

func writeKept(dir string, st keptSelect, imgs []image.Image) error {
	tmp := dir + ".tmp"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	for i, img := range imgs {
		f, err := os.Create(filepath.Join(tmp, fmt.Sprintf("%02d.png", i)))
		if err != nil {
			return err
		}
		err = enc.Encode(f, asRGBA(img)) // the pixels rgbAt reads, the border cut off
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, keptState), b, 0o644); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	return os.Rename(tmp, dir)
}

// dropKeptSelect removes the kept select screen (the Switch woke: what it
// shows from now on is seen by this process). Capture goroutine only.
func (w *Watcher) dropKeptSelect() {
	if !w.keepSel || w.dataDir == "" {
		return
	}
	k := &w.keeper
	k.mu.Lock()
	k.gen++
	k.mu.Unlock()
	k.wg.Add(1)
	go func() {
		defer k.wg.Done()
		k.mu.Lock()
		defer k.mu.Unlock()
		_ = os.RemoveAll(w.keptDir())
	}()
}

// markKeptAsleep notes that the Switch is still asleep at now (a probe saw
// No Signal). Not waited on: the newest request wins anyway.
func (w *Watcher) markKeptAsleep(now time.Time) {
	if !w.keepSel || w.dataDir == "" {
		return
	}
	if now.Sub(w.keptMark) < keptMarkEvery {
		return
	}
	k := &w.keeper
	if !k.mu.TryLock() {
		return // a save is being written; its own time is fresh
	}
	defer k.mu.Unlock()
	w.keptMark = now
	_ = os.Chtimes(filepath.Join(w.keptDir(), keptState), now, now)
}

// keptMarkEvery is how often the kept select screen's time is touched while
// the Switch sleeps (well inside keptDown).
const keptMarkEvery = time.Minute

// KeepSelectOverRestarts makes this watcher keep the select screen on disk
// while the Switch sleeps, and reads back the one a previous process kept
// (see restoreSelect). The server only: a CLI command reading frames with
// the same data folder must neither write nor remove it.
func (w *Watcher) KeepSelectOverRestarts() {
	w.keepSel = true
	w.restoreSelect(w.now())
}

// waitKept waits for the background writes (tests, shutdown).
func (w *Watcher) waitKept() { w.keeper.wg.Wait() }

// restoreSelect reads back the select screen kept when the Switch went to
// sleep, if the server was down at most keptDown since a probe last saw it
// asleep. The time from its sleep to now counts as asleep (see wake): the
// Switch is taken to have slept throughout. The folder is removed either
// way; this process writes its own when the Switch sleeps again.
func (w *Watcher) restoreSelect(now time.Time) {
	if !w.keepSel || w.dataDir == "" {
		return
	}
	dir := w.keptDir()
	defer os.RemoveAll(dir)
	fi, err := os.Stat(filepath.Join(dir, keptState))
	if err != nil {
		return
	}
	if down := now.Sub(fi.ModTime()); down > keptDown || down < -keptDown {
		log.Printf("vision: the select screen kept at sleep is %s old: not read back", down.Round(time.Second))
		return
	}
	b, err := os.ReadFile(filepath.Join(dir, keptState))
	if err != nil {
		return
	}
	var st keptSelect
	if err := json.Unmarshal(b, &st); err != nil {
		log.Printf("vision: kept select screen: %v", err)
		return
	}
	imgs := map[string]image.Image{}
	load := func(f keptFrame) (selFrame, error) {
		key := fmt.Sprintf("%s@%v", f.File, f.Min)
		img, ok := imgs[key]
		if !ok {
			var err error
			if img, err = readKeptPNG(filepath.Join(dir, f.File), f.Min); err != nil {
				return selFrame{}, err
			}
			imgs[key] = img
		}
		return selFrame{img: img, at: f.At}, nil
	}
	var frames []selFrame
	var seen [][]selFrame
	for _, f := range st.Frames {
		sf, err := load(f)
		if err != nil {
			log.Printf("vision: kept select screen: %v", err)
			return
		}
		frames = append(frames, sf)
	}
	for _, row := range st.Seen {
		var out []selFrame
		for _, f := range row {
			sf, err := load(f)
			if err != nil {
				log.Printf("vision: kept select screen: %v", err)
				return
			}
			out = append(out, sf)
		}
		seen = append(seen, out)
	}
	w.selFrames, w.selSeen = frames, seen
	w.selBoxes, w.selList = st.Boxes, st.List
	w.selAt, w.selAdded, w.selArea = st.SelAt, st.SelAdded, st.Area
	w.selSlept = st.Slept
	if now.After(st.AsleepAt) {
		w.selSlept += now.Sub(st.AsleepAt)
	}
	log.Printf("vision: read back the select screen of %s (%d frames), kept when the Switch went to sleep at %s",
		st.SelAt.Format("01-02 15:04:05"), len(imgs), st.AsleepAt.Format("01-02 15:04:05"))
}

// readKeptPNG decodes a kept frame back to the bounds it had.
func readKeptPNG(path string, min image.Point) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	rgba, ok := img.(*image.RGBA)
	if !ok {
		rgba = image.NewRGBA(img.Bounds())
		draw.Draw(rgba, rgba.Rect, img, img.Bounds().Min, draw.Src)
	}
	rgba.Rect = rgba.Rect.Sub(rgba.Rect.Min).Add(min)
	return rgba, nil
}
