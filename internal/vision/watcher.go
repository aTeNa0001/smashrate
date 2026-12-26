package vision

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aTeNa0001/smashrate/internal/characters"
	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/ocr"
)

// pendingCrop is an unrecognised region waiting for a human label.
type pendingCrop struct {
	Kind string
	Hash uint64
	Path string
	Seen time.Time
}

// Watcher turns frames into recorded matches.
type Watcher struct {
	cfg      config.VisionConfig
	core     *core.Core
	det      *Detector
	dataDir  string
	lastRing time.Time // when the ring buffer last took a frame (see bursts.go)
	ringN    int
	// the record worker (see record): async is set by Run and RunLoop
	async       bool
	workerOnce  sync.Once
	jobs        chan *recordJob
	pendingJobs sync.WaitGroup
	// the shadow pipeline (see shadow.go): victoryAt on the capture loop,
	// kitStart on the record worker, the rest under mu
	victoryAt      time.Time
	kitStart       time.Time
	jobDir         string // the burst folder of the vote the worker is on
	lastRecordedAt time.Time
	lastRecordedID int64
	kitVictoryAt   time.Time
	// the victory screen (see victory.go)
	vFrames int
	vSeen   time.Time    // when it was last seen
	v1      *victorySeen // a 2-player one nothing was recorded for yet (victory1v1.go)
	// the background writer (ring, results frames): see background
	bgOnce    sync.Once
	bg        chan func()
	bgDropped int
	bgPending sync.WaitGroup
	notify    func(string)
	ocr       ocr.Engine // nil = disabled

	mu         sync.Mutex
	pending    map[string]pendingCrop
	lastFrame  image.Image
	stats      Status
	events     []Event           // ring of recent notifications
	burst      *burst            // readings collected while the results screen is visible
	hudAt      time.Time         // when the HUD was last looked at (capture loop; see hud.go)
	hudMarks   []hudMark         // what it showed, oldest first
	hudLooks   map[int][]hudLook // its name labels by player count, oldest first (capture loop; see hudname.go)
	lastSeen   string            // the last recorded match's placements by port (see sameMatch)
	lastMatch  int64             // its id
	lastPeople map[int]string    // its entries that are people, not CPUs, by port
	cooldown   time.Time
	lastAt     time.Time // when its results screen appeared
	// restored: the last match was read back from the database at start,
	// not recorded by this process: what was played between it and the
	// start is not known (see sameMatch)
	restored   bool
	restoredAt time.Time // when that match was played
	// playTotal is how long a moving picture other than the results screen
	// has been seen in all, playMarks the running total over time: the play
	// between two results
	// screens is evidence that another match was played (see sameMatch).
	// It is taken by the time each screen appeared, not when the record
	// worker gets to it (2026-11-26: records ran 1.5-2.5 minutes behind).
	// playHash and playAt sample the picture once a second (capture
	// goroutine only).
	playTotal time.Duration
	playMarks []playMark
	playHash  uint64
	playAt    time.Time
	// No Signal (see nosignal.go; capture goroutine only)
	asleep     bool
	nsSince    time.Time
	sleepCheck time.Time
	asleepAt   time.Time // when reading stopped for No Signal
	// picture-change tracking for idling
	lastHash   uint64
	lastChange time.Time
	now        func() time.Time // tests
	// the picture inside the console's border (capture goroutine only)
	area areaTracker
	// the latest frames of the character select screen (see roster.go;
	// capture goroutine only)
	selFrames                 []selFrame
	selSeen                   [][]selFrame
	selBoxes                  []image.Rectangle // the name boxes, with no name list open
	selList                   []time.Time       // by port of selBoxes: when its name list was last seen open
	selAt, selAdded, selCheck time.Time
	selSlept                  time.Duration   // the Switch asleep, or another machine shown, since selAt (see selectFrames)
	selArea                   image.Rectangle // the picture's area when the select screen was seen
	awayAt                    time.Time       // the latest frame, when it was another machine's (see noteAway)
	// the select screen kept on disk over a restart (see roster_kept.go)
	keepSel  bool
	keeper   selectKeeper
	keptMark time.Time
}

// burst is one appearance of the results screen: every reading made while
// it was visible, so that the most frequent one is recorded even when the
// screen was shown for a single frame or the panels were still animating.
type burst struct {
	start, last time.Time
	frames      int
	readings    map[string]*burstEntry
	order       []string
	// recorded: the screen has already been recorded during this
	// appearance (after SettleSeconds); readings keep being counted for
	// the status page but nothing more is recorded until the screen goes
	// away and comes back.
	recorded bool
	// dir is where this appearance's frames are being saved (see bursts.go)
	dir   string
	saved int
}

type burstEntry struct {
	reading *Reading
	img     image.Image
	// samples are a few frames of this reading (the first and the latest
	// two): a sparkle or a panel still animating on one frame must not
	// decide what OCR reads from a tag seen for the first time
	samples []image.Image
	count   int
	last    time.Time
}

// changedBits is how many bits of the whole-frame dHash must differ for the
// picture to count as changed, both for entering idle and for leaving it.
const changedBits = 6

// goneGrace is how long the results screen may fail to be recognised before
// its appearance is considered over. A single frame that misses the
// thresholds (a panel mid-animation, a dropped line from the board) used to
// split one appearance into two bursts, and the second was recorded again
// because the reading had changed meanwhile (a caption learned by OCR in
// between).
const goneGrace = 500 * time.Millisecond

// errIdle is returned by runUntilIdle when the picture stopped changing.
var errIdle = errors.New("picture unchanged")

// NewWatcher wires the detector to the core. notify may be nil.
func NewWatcher(cfg config.VisionConfig, c *core.Core, dataDir string, notify func(string)) (*Watcher, error) {
	det, err := NewDetector(cfg, c)
	if err != nil {
		return nil, err
	}
	if notify == nil {
		notify = func(s string) { log.Println("vision:", s) }
	}
	eng, err := ocr.New(cfg.OCR)
	if err != nil {
		return nil, err
	}
	if eng != nil {
		log.Printf("vision: name-tag OCR engine %q", eng.Name())
	} else {
		log.Printf("vision: name-tag OCR disabled; unknown tags must be labelled by hand")
	}
	w := &Watcher{cfg: cfg, core: c, det: det, dataDir: dataDir, notify: notify, ocr: eng, pending: map[string]pendingCrop{}, now: time.Now}
	// the last match recorded before a restart: its results screen may be
	// the first thing seen when capture starts again
	if ms, err := c.Matches(1, 0); err == nil && len(ms) == 1 {
		var in core.MatchInput
		for _, e := range ms[0].Entries {
			in.Entries = append(in.Entries, core.EntryInput{Player: e.PlayerName, Port: e.Port, Rank: e.Rank, CPU: e.CPU})
		}
		w.lastSeen, w.lastPeople = placementKey(in)
		w.lastMatch = ms[0].ID
		w.restored, w.restoredAt = true, ms[0].PlayedAt
	}
	return w, nil
}

// SetOCR replaces the OCR engine (tests, or a custom engine).
func (w *Watcher) SetOCR(e ocr.Engine) { w.ocr = e }

// recognizeCaption reads a fighter caption: English text, so the English
// OCR model is asked for when the engine supports languages.
func (w *Watcher) recognizeCaption(crop image.Image) string {
	if le, ok := w.ocr.(ocr.LangEngine); ok {
		text, err := le.RecognizeLang(crop, "en")
		if err == nil {
			return text
		}
		log.Printf("vision: ocr (en): %v", err)
	}
	return w.recognize(crop)
}

// recognize runs OCR on a crop; "" when OCR is disabled or fails.
func (w *Watcher) recognize(crop image.Image) string {
	if w.ocr == nil {
		return ""
	}
	text, err := w.ocr.Recognize(crop)
	if err != nil {
		log.Printf("vision: ocr: %v", err)
		return ""
	}
	return text
}

// learn stores a hash under a label and reloads the detector.
func (w *Watcher) learn(kind, label string, hash uint64) {
	if (kind == KindName || kind == KindRosterName) && !tagSeen(hash) {
		return // no text: it would match every unreadable tag
	}
	if err := w.core.AddTemplate(kind, label, hash); err == nil {
		_ = w.det.Reload(w.core)
	}
}

// readTag OCRs a name-tag crop and resolves it to a player name, creating
// the player when the text matches nobody. The tag's hash is stored so the
// next appearance is matched without OCR. placeholder is true for default
// labels (プレイヤー1, コンピューター2, P1, CPU), which are remembered too.
func (w *Watcher) readTag(crops []image.Image, hashes []uint64, need int) (name string, created, placeholder bool) {
	return w.readTagAs(KindName, crops, hashes, need)
}

// readTagAs is readTag learning the hashes as templates of kind (the
// select screen's name boxes have their own).
func (w *Watcher) readTagAs(kind string, crops []image.Image, hashes []uint64, need int) (name string, created, placeholder bool) {
	if w.ocr == nil || len(crops) == 0 {
		return "", false, false
	}
	hash := hashes[0]
	// remember the tag as it looked on every sampled frame: the panel's
	// sparkles cross the text on some frames and shift its hash
	learnAll := func(label string) {
		for _, h := range hashes {
			w.learn(kind, label, h)
		}
	}
	players, _ := w.core.Players()
	names := make([]string, 0, len(players))
	for _, p := range players {
		names = append(names, p.Name)
	}
	// Every frame and every variant: the first reading that is a
	// placeholder or matches a known player wins. A new player is only
	// registered from a reading that came out the same at least need times
	// (2 on the narrow panels: two frames, or two variants of one frame):
	// small tags there read differently each time when OCR is guessing (つゆだく as
	// "っゆ1こ" and "つゆに、"), and a guess must not become a player. Among
	// agreeing readings the longest wins: a sparkle crossing a glyph loses
	// it, never adds one.
	// A reading naming a known player beats a placeholder one: a garbled
	// variant ("・ー", "p") looks like a default tag, and on 2026-11-24 one
	// such variant made あへ・っく's tag a placeholder (a CPU from then on).
	seen := map[string]int{}
	placeholderSeen := false
	for _, crop := range crops {
		for _, v := range ocr.Variants(crop) {
			clean := ocr.NormalizeName(w.recognize(v))
			if clean == "" {
				continue
			}
			if ocr.IsPlaceholder(clean) {
				placeholderSeen = true
				continue
			}
			if m := ocr.MatchName(clean, names); m != "" {
				learnAll(m)
				return m, false, false
			}
			seen[clean]++
		}
	}
	if placeholderSeen {
		learnAll(PlaceholderLabel)
		return "", false, true
	}
	first := ""
	for s, n := range seen {
		if n >= need && ocr.PlausibleName(s) && (len([]rune(s)) > len([]rune(first)) || (len([]rune(s)) == len([]rune(first)) && s < first)) {
			first = s
		}
	}
	if first == "" {
		return "", false, false
	}
	// the start right and the tail garbled: an existing player, not a new one
	if m := ocr.MatchNamePrefix(first, names); m != "" {
		log.Printf("vision: name tag read as %q, taken as %s (same start)", first, m)
		learnAll(m)
		return m, false, false
	}
	p, err := w.core.GetOrCreatePlayer(first)
	if err != nil {
		log.Printf("vision: create player %q: %v", first, err)
		return "", false, false
	}
	learnAll(p.Name)
	_ = hash
	return p.Name, true, false
}

// confirmTag OCRs a tag's crops and returns the known player the reading
// names, "" if it names nobody known (or OCR is off). It never creates a
// player: it only checks a name the vote already gave.
func (w *Watcher) confirmTag(crops []image.Image) string {
	m, _ := w.confirmTagRead(crops)
	return m
}

// confirmTagRead is confirmTag, also telling whether OCR read any text at
// all on the tag.
func (w *Watcher) confirmTagRead(crops []image.Image) (match string, read bool) {
	if w.ocr == nil {
		return "", false
	}
	players, _ := w.core.Players()
	names := make([]string, 0, len(players))
	for _, p := range players {
		names = append(names, p.Name)
	}
	for _, crop := range crops {
		for _, v := range ocr.Variants(crop) {
			text := ocr.NormalizeName(w.recognize(v))
			if text != "" {
				read = true
			}
			if m := ocr.MatchName(text, names); m != "" {
				return m, true
			}
		}
	}
	return "", read
}

// checkRoster settles a column whose results-screen tag (name, or a CPU
// when placeholder) disagrees with the person the select screen named for
// it. The tag is read again with OCR: a reading of the results' own name
// keeps it; otherwise the select screen's person is taken, except that a
// column whose tag read as a CPU becomes a person only when OCR reads that
// person (a CPU on the select screen can be misread too). A column taken
// for a CPU only for its panel's colour (no tag read) is the select
// screen's person: that panel can be another one's colour while sliding in
// or already flipped to the ready page (2026-11-27 #44: かねこ's, flipped,
// recorded as a CPU). Without OCR the results screen's reading stands
// otherwise.
func (w *Watcher) checkRoster(s SlotReading, name string, placeholder bool, e RosterEntry, tagCrops []image.Image, hashes []uint64) (string, bool) {
	if e.Name == "" || e.CPU || (!placeholder && name == e.Name) {
		return name, placeholder
	}
	if placeholder && s.GreyPanel {
		log.Printf("vision: P%d: the panel looks like a CPU's, the select screen had %q: taking %q", s.Port, e.Name, e.Name)
		return e.Name, false
	}
	if w.ocr == nil {
		return name, placeholder
	}
	alt, read := w.confirmTagRead(tagCrops)
	results := name
	if placeholder {
		results = "a CPU"
	}
	switch {
	case !placeholder && name != "" && alt == name:
		// (an unread tag, name "", is the select screen's person: OCR
		// reading nothing there either is no reason to drop them)
		log.Printf("vision: P%d: the select screen had %q, the results tag reads %q: keeping %q", s.Port, e.Name, name, name)
		// two readers against the select screen's templates: the ones that
		// named this box are not e.Name's (2026-12-01: a text of りょっぴ's
		// learned as おつき named him おつき on every select screen; the
		// results kept him right, but a match they skipped went to おつき)
		n := w.unlearnWithin(KindRosterText, e.Name, e.texts, textThreshold) +
			w.unlearnWithin(KindRosterName, e.Name, e.hashes, w.cfg.NameThreshold)
		if n > 0 {
			log.Printf("vision: P%d: forgot %d of %s's select-screen templates that matched %s's box", s.Port, n, e.Name, name)
		}
		for _, t := range e.texts {
			w.learnText(name, t)
		}
		for _, h := range e.hashes {
			if lbl, _, ok := w.det.classify(KindRosterName, h, w.cfg.NameThreshold); !ok || lbl != name {
				w.learn(KindRosterName, name, h)
			}
		}
		return name, placeholder
	case placeholder && alt != e.Name && read:
		// (a CPU's tag reads as text, "CPU" or "コンピューター"; one OCR
		// reads nothing on is a tag it cannot read, 「あ」 on 2026-11-27,
		// whose near-empty tag passed for a CPU's: the select screen's
		// person)
		log.Printf("vision: P%d: the select screen had %q, the results show a CPU: keeping the CPU", s.Port, e.Name)
		return name, placeholder
	}
	by := "the select screen"
	if alt == e.Name {
		by += " and OCR"
		if !placeholder && name != "" {
			// two readers against one learned tag: that tag is not name's
			// (2026-11-28: ゆげどおしをまたあか's templates took たあしい's and
			// ゆうちゃん's tags, a mistake the select screen undid every match)
			if n := w.unlearn(KindName, name, hashes); n > 0 {
				log.Printf("vision: P%d: forgot %d of %s's name-tag templates that matched %s's tag", s.Port, n, name, e.Name)
			}
			for _, h := range hashes {
				w.learn(KindName, e.Name, h)
			}
		}
	}
	log.Printf("vision: P%d: the results read %s, %s %q: taking %q", s.Port, results, by, e.Name, e.Name)
	return e.Name, false
}

// rosterFor is the select screen's entry for results column i, without its
// name when the results screen read that name on another column's tag: the
// select screen took this box for someone already seated elsewhere, and
// the column's own tag decides (2026-12-04 16:50: たいし's box read as
// かねこ, whose tag the results showed on P2, and the 4-player match was
// refused, "かねこ appears twice").
//
// Not when the select screen seated a different person on that other
// column: then it is the tag there that is in doubt, and checkRoster
// settles it against its own box (2026-12-11 20:19 and 20:29: on the
// 5-player panels りょっぴ's and なり's tags read as みね, whom the select
// screen had on P4; P4 lost its name, its own tag was unread, and neither
// match was recorded).
func rosterFor(roster []RosterEntry, slots []SlotReading, i int) RosterEntry {
	e := roster[i]
	if e.Name == "" || e.CPU {
		return e
	}
	for j, s := range slots {
		if j != i && s.Name == e.Name && !s.Placeholder {
			if j < len(roster) && roster[j].Name != "" && !roster[j].CPU && roster[j].Name != e.Name {
				continue
			}
			log.Printf("vision: P%d: the select screen had %q, whose tag the results show on P%d: reading the tag", slots[i].Port, e.Name, s.Port)
			e.Name = ""
			return e
		}
	}
	return e
}

// unlearn forgets the templates of kind labelled label that match any of
// hashes, and says how many there were.
func (w *Watcher) unlearn(kind, label string, hashes []uint64) int {
	return w.unlearnWithin(kind, label, hashes, w.cfg.NameThreshold)
}

// unlearnWithin is unlearn with its own threshold (a select box's text
// hashes have theirs). A zero hash, no text found, matches nothing.
func (w *Watcher) unlearnWithin(kind, label string, hashes []uint64, threshold int) int {
	ts, err := w.core.Templates(kind)
	if err != nil {
		return 0
	}
	n := 0
	for _, t := range ts {
		if t.Label != label {
			continue
		}
		for _, h := range hashes {
			if h != 0 && Hamming(t.Hash, h) <= threshold {
				if w.core.DeleteTemplate(t.ID) == nil {
					n++
				}
				break
			}
		}
	}
	if n > 0 {
		_ = w.det.Reload(w.core)
	}
	return n
}

// readChar OCRs the fighter-name caption and learns its hash. The isolated
// ink variant reads the bold Latin captions best, so it is tried first.
// A bare KOOPA asks the other variants too: KOOPA Jr.'s "Jr." shows on
// some of them only (see ocr.MatchCharacter), and a Bowser learned from a
// Bowser Jr. panel names every later one Bowser.
func (w *Watcher) readChar(crop image.Image, hash uint64) string {
	if w.ocr == nil {
		return ""
	}
	vs := ocr.Variants(crop)
	found := ""
	for i := len(vs) - 1; i >= 0; i-- {
		key, ok := ocr.MatchCharacter(w.recognizeCaption(vs[i]))
		if !ok {
			continue
		}
		if key == "bowser" {
			found = key
			continue
		}
		w.learn(KindChar, key, hash)
		return key
	}
	if found != "" {
		w.learn(KindChar, found, hash)
	}
	return found
}

// checkChar settles a fighter the caption's learned hash names against a
// different one the select screen showed for the port: the caption is read
// with OCR. A reading of another fighter is taken, and the templates that
// named the caption wrongly are forgotten; no reading, or the same one,
// keeps the hash's fighter (the select screen's can be one only hovered
// before the last pick). KING K. ROOL's caption beside the DK emblem
// hashes within a few bits of DONKEY KONG's: すがおー's King K. Rool was
// recorded as Donkey Kong on 2026-12-10 (#375) and 12-11 (#381) while the
// select screen had him right.
func (w *Watcher) checkChar(port int, char, selected string, crop image.Image, hash uint64) string {
	if selected == "" || selected == char || w.ocr == nil {
		return char
	}
	alt := w.readChar(crop, hash)
	if alt == "" || alt == char {
		return char
	}
	n := w.unlearnWithin(KindChar, char, []uint64{hash}, w.cfg.CharThreshold)
	log.Printf("vision: P%d: the caption matched %s, the select screen had %s, OCR reads %s: taking %s (forgot %d caption templates)", port, char, selected, alt, alt, n)
	return alt
}

// LastFrame returns the most recent frame seen (nil before the first) as an
// RGBA image ready for PNG encoding.
func (w *Watcher) LastFrame() image.Image {
	w.mu.Lock()
	img := w.lastFrame
	w.mu.Unlock()
	return toRGBA(img) // outside the lock: a 1080p conversion takes ~10 ms
}

// Status is a snapshot of what the watcher has been doing, for /status.
type Status struct {
	Frames          int64     `json:"frames"`
	LastFrameAt     time.Time `json:"last_frame_at"`
	Detections      int64     `json:"detections"`
	LastDetectionAt time.Time `json:"last_detection_at"`
	// LastScreenFrames / LastScreenMs: how long the results screen was
	// visible the last time it appeared (frames seen, milliseconds).
	LastScreenFrames int `json:"last_screen_frames"`
	LastScreenMs     int `json:"last_screen_ms"`
	// Idle: ffmpeg is stopped because the picture has not changed; the board
	// is probed periodically.
	Idle      bool      `json:"idle"`
	IdleSince time.Time `json:"idle_since"`
	// Asleep: the board shows No Signal (the Switch is off or asleep);
	// nothing is read until the picture comes back (see nosignal.go).
	Asleep        bool           `json:"asleep"`
	AsleepSince   time.Time      `json:"asleep_since"`
	LastMessage   string         `json:"last_message"`
	LastMessageAt time.Time      `json:"last_message_at"`
	Pending       []string       `json:"pending"`
	Templates     map[string]int `json:"templates"`
	OCR           string         `json:"ocr"`
}

// ScreenTemplates is how many results-screen templates are known (0 = the
// watcher cannot recognise anything yet).
func (s Status) ScreenTemplates() int { return s.Templates[KindScreen] }

// ScreenSeconds is LastScreenMs in seconds, for templates.
func (s Status) ScreenSeconds() float64 { return float64(s.LastScreenMs) / 1000 }

// Status returns the current counters and the learned-template counts.
func (w *Watcher) Status() Status {
	w.mu.Lock()
	s := w.stats
	w.mu.Unlock()
	s.Pending = w.Pending()
	s.Templates = map[string]int{}
	for _, k := range []string{KindScreen, KindChar, KindRank, KindName} {
		s.Templates[k] = w.det.TemplateCount(k)
	}
	s.OCR = "none"
	if w.ocr != nil {
		s.OCR = w.ocr.Name()
	}
	return s
}

// StatusText is the one-paragraph form used by Slack `status`.
func (w *Watcher) StatusText() string {
	s := w.Status()
	var sb strings.Builder
	if s.LastFrameAt.IsZero() {
		sb.WriteString("キャプチャ: 映像がまだ来ていない（Switch の電源とキャプチャボードの USB を確認）")
	} else if s.Asleep {
		fmt.Fprintf(&sb, "キャプチャ: Switch オフ（%s から No Signal。取り込みを止め、電源が入ると十数秒で再開）", s.AsleepSince.Local().Format("15:04"))
	} else if s.Idle {
		fmt.Fprintf(&sb, "キャプチャ: 待機中（%s から映像に変化なし。定期的に確認し、変化があれば再開）", s.IdleSince.Local().Format("15:04"))
	} else {
		fmt.Fprintf(&sb, "キャプチャ: 受信中（最後のフレーム %s、%d 枚）", s.LastFrameAt.Local().Format("15:04:05"), s.Frames)
	}
	if s.LastScreenFrames > 0 {
		fmt.Fprintf(&sb, "\nリザルト画面が前回見えていた時間: %.1f 秒（%d フレーム）", float64(s.LastScreenMs)/1000, s.LastScreenFrames)
	}
	if s.Templates[KindScreen] == 0 {
		sb.WriteString("\nリザルト画面: 未学習（vision teach が必要）")
	} else if s.LastDetectionAt.IsZero() {
		fmt.Fprintf(&sb, "\nリザルト画面: 学習済み %d 種、まだ検出なし", s.Templates[KindScreen])
	} else {
		fmt.Fprintf(&sb, "\nリザルト画面: 最後の検出 %s（累計 %d 回）", s.LastDetectionAt.Local().Format("01/02 15:04"), s.Detections)
	}
	fmt.Fprintf(&sb, "\n学習済み: キャラ %d、名前 %d、OCR %s", s.Templates[KindChar], s.Templates[KindName], s.OCR)
	if len(s.Pending) > 0 {
		fmt.Fprintf(&sb, "\nラベル待ち: %s", strings.Join(s.Pending, ", "))
	}
	if s.LastMessage != "" {
		fmt.Fprintf(&sb, "\n最後の通知 (%s): %s", s.LastMessageAt.Local().Format("15:04"), s.LastMessage)
	}
	return sb.String()
}

func (w *Watcher) note(msg string) {
	w.mu.Lock()
	w.stats.LastMessage, w.stats.LastMessageAt = msg, time.Now()
	w.events = append(w.events, Event{At: time.Now(), Text: msg})
	if len(w.events) > 50 {
		w.events = w.events[len(w.events)-50:]
	}
	w.mu.Unlock()
	w.notify(msg)
}

// Run consumes frames until ctx ends or the source is exhausted. It never
// idles; see RunLoop for the capture-board loop used by `serve`.
func (w *Watcher) Run(ctx context.Context, src FrameSource) error {
	w.warnUntaught()
	w.async = true
	err := w.consume(ctx, src, false)
	w.Flush()
	w.Drain()
	return err
}

func (w *Watcher) warnUntaught() {
	if w.det.TemplateCount(KindScreen) == 0 {
		w.notify("リザルト画面のテンプレートが未登録です。リザルト画面のスクショで `smashrate vision teach -image shot.png -players N` を一度実行してください（キャラ・順位・名前は以後自動で学習します）。")
	}
}

// consume processes frames from src until it ends, ctx is cancelled or, when
// idling is enabled, the picture has not changed for IdleAfterSeconds
// (errIdle). The source is not closed.
func (w *Watcher) consume(ctx context.Context, src FrameSource, idling bool) error {
	idleAfter := time.Duration(w.cfg.IdleAfterSeconds) * time.Second
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		img, err := src.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		w.Process(img)
		// the Switch off (No Signal) idles at once (see nosignal.go)
		if idling && w.burst == nil && (w.asleep || (idleAfter > 0 && w.now().Sub(w.lastChange) >= idleAfter)) {
			return errIdle
		}
	}
}

// RunLoop keeps the capture board open through `serve`: it reopens the
// source when it fails, and when the picture has not changed for
// IdleAfterSeconds it closes ffmpeg (the decoding costs CPU and heat even
// when the Switch is off) and only probes the board for a few seconds every
// IdlePollSeconds until something changes.
func (w *Watcher) RunLoop(ctx context.Context, open func() (FrameSource, error)) {
	w.warnUntaught()
	w.async = true
	defer w.Drain()
	retry := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Second):
			return true
		}
	}
	var src FrameSource
	ended := 0 // source ends in a row without going idle
	for ctx.Err() == nil {
		if src == nil {
			s, err := open()
			if err != nil {
				log.Printf("vision: %v (retrying in 10s)", err)
				if !retry() {
					return
				}
				continue
			}
			src = s
			w.lastChange = w.now()
		}
		err := w.consume(ctx, src, true)
		src.Close()
		src = nil
		w.Flush()
		if w.bgDropped > 0 {
			log.Printf("vision: %d frame writes (ring, results frames) dropped: the writer was behind", w.bgDropped)
			w.bgDropped = 0
		}
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, errIdle) {
			ended++
			if reportEnded(ended) {
				log.Printf("vision: source ended: %v (restarting in 10s; %d times in a row)", err, ended)
			}
			if ended == endedHint {
				// 2026-12-02: after the office move the capture board was
				// unplugged, and this line repeated every 10 s saying nothing
				log.Printf("vision: the capture keeps ending at once: is the capture board plugged in and the device name right? (`smashrate vision devices` lists what ffmpeg sees)")
			}
			if !retry() {
				return
			}
			continue
		}
		ended = 0
		src = w.idle(ctx, open)
	}
}

// endedHint is how many source ends in a row (10 s apart) say the board is
// not giving a picture at all.
const endedHint = 3

// reportEnded says whether the n-th source end in a row is logged: the
// first few, then one every half hour (180 retries).
func reportEnded(n int) bool {
	return n <= endedHint || n%180 == 0
}

// idle waits for the picture to change. It returns an open source positioned
// on live video, or nil when ctx ended.
func (w *Watcher) idle(ctx context.Context, open func() (FrameSource, error)) FrameSource {
	ref := w.lastHash
	w.mu.Lock()
	w.stats.Idle, w.stats.IdleSince = true, w.now()
	w.mu.Unlock()
	off := w.asleep // the Switch is off: wait for anything but No Signal
	if off {
		log.Printf("vision: No Signal (the Switch is off or asleep); capture stopped, probing every %ds", w.pollSeconds())
	} else {
		log.Printf("vision: picture unchanged for %ds; capture paused, probing every %ds", w.cfg.IdleAfterSeconds, w.pollSeconds())
	}
	defer func() {
		w.mu.Lock()
		w.stats.Idle = false
		w.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(w.pollSeconds()) * time.Second):
		}
		src, err := open()
		if err != nil {
			log.Printf("vision: probe: %v", err)
			continue
		}
		// The board replays its logo for a couple of seconds after every
		// open, so the decision is made on the last frame of a few-second
		// window, not on the first frame that differs (the logo always does).
		// Every probe frame still goes through detection, so a results
		// screen that happens to be up during the probe is recorded too.
		deadline := w.now().Add(4 * time.Second)
		w.mu.Lock()
		detections := w.stats.Detections
		w.mu.Unlock()
		live, got := false, false
		var last image.Image
		for w.now().Before(deadline) && ctx.Err() == nil {
			img, err := src.Next()
			if err != nil {
				break
			}
			got, last = true, img
			if off {
				continue // decided on the last frame: the logo is no picture
			}
			w.Process(img)
			// same threshold as the one that declared the picture static
			live = Hamming(DHash(img, img.Bounds()), ref) > changedBits
		}
		if off && got {
			if live = !IsNoSignal(w.area.frame(last)); live {
				w.wake(w.now())
				w.Process(last)
			} else {
				w.markKeptAsleep(w.now())
			}
		}
		w.Flush()
		w.mu.Lock()
		seenScreen := w.stats.Detections > detections
		w.mu.Unlock()
		if got && (live || seenScreen) {
			log.Printf("vision: picture changed; capture resumed")
			w.lastChange = w.now()
			return src
		}
		src.Close()
	}
}

func (w *Watcher) pollSeconds() int {
	if w.cfg.IdlePollSeconds > 0 {
		return w.cfg.IdlePollSeconds
	}
	return 30
}

// Process handles one frame. Readings of the results screen are collected
// into a burst; the burst is recorded when the screen disappears or has
// been visible for SettleSeconds (see Flush). Exported for tests.
func (w *Watcher) Process(img image.Image) {
	now := w.now()
	// everything below reads the picture, not the border around it
	img = w.area.frame(img)
	if w.noSignal(img, now) {
		w.mu.Lock()
		w.lastFrame = img
		w.stats.LastFrameAt = now
		w.mu.Unlock()
		return
	}
	w.noteAway(now)
	h := DHash(img, img.Bounds())
	w.mu.Lock()
	w.lastFrame = img
	w.stats.Frames++
	w.stats.LastFrameAt = now
	w.mu.Unlock()
	w.ring(img, now)
	w.watchForMiss(now, w.victory(img, now))
	if w.lastChange.IsZero() || Hamming(h, w.lastHash) > changedBits {
		w.lastHash, w.lastChange = h, now
	}
	reading, ok := w.det.Detect(img)
	if !ok {
		w.notePlay(h, now)
		w.noteHUD(img, now)
		w.noteSelect(img, now)
		// the screen is gone: record what was collected, unless it was seen
		// a moment ago (one unrecognised frame does not end an appearance)
		if b := w.burst; b == nil || now.Sub(b.last) >= goneGrace {
			w.Flush()
		}
		return
	}
	w.mu.Lock()
	w.stats.Detections++
	w.stats.LastDetectionAt = now
	w.mu.Unlock()
	if w.burst == nil {
		w.burst = &burst{start: now, readings: map[string]*burstEntry{}}
	}
	b := w.burst
	b.last = now
	b.frames++
	key := reading.Key()
	e := b.readings[key]
	if e == nil {
		e = &burstEntry{}
		b.readings[key] = e
		b.order = append(b.order, key)
	}
	w.saveBurstFrame(b, b.frames, img, reading)
	e.reading, e.img, e.last = reading, img, now
	if len(e.samples) < 3 {
		e.samples = append(e.samples, img)
	} else {
		e.samples[1], e.samples[2] = e.samples[2], img
	}
	e.count++
	settle := time.Duration(w.cfg.SettleSeconds * float64(time.Second))
	if settle <= 0 {
		settle = 1500 * time.Millisecond
	}
	if m, _ := mergeBurst(b); !b.recorded && now.Sub(b.start) >= settle && ranksComplete(m) && !mixedCounts(b) {
		// the panels have settled: record now rather than waiting for the
		// screen to go away (which may take as long as the players like)
		w.record(b)
		b.recorded = true
	}
}

// mixedCounts tells whether the burst holds readings of more than one
// player count: one of them is a misreading, and which one is only clear
// once the screen has gone (see outvotedCounts), so such a burst is not
// recorded early. (2026-12-16 22:01: the first frame of a 6-player card
// page read as "cards:3" with all three placements, the 6-player ready
// page from the next frame on; the burst was recorded at the second frame
// as a 3-player match nobody could be named in, and the ready page's
// fifteen frames came too late.)
func mixedCounts(b *burst) bool {
	n := 0
	for _, e := range b.readings {
		if n != 0 && e.reading.Players != n {
			return true
		}
		n = e.reading.Players
	}
	return false
}

// Flush ends the current appearance of the results screen: the status page
// gets how long it was visible, and it is recorded unless the settle
// timer already did that. Exported for tests.
func (w *Watcher) Flush() {
	b := w.burst
	if b == nil {
		return
	}
	w.burst = nil
	ms := int(b.last.Sub(b.start)/time.Millisecond) + int(1000/w.frameRate())
	w.mu.Lock()
	w.stats.LastScreenFrames, w.stats.LastScreenMs = b.frames, ms
	w.mu.Unlock()
	if !b.recorded {
		w.record(b)
	}
}

// record stores the burst's most frequent reading (the latest on a tie),
// provided it was seen at least StableFrames times and the same screen was
// not recorded a moment ago.
//
// The vote is taken here, on the capture loop; the slow part (OCR of new
// tags and captions, the database, the evidence image) runs on the record
// worker when the watcher runs asynchronously (Run, RunLoop). It used to
// run here and hold up the capture loop for as long as OCR took (11 s
// live on 2026-11-21 04:29), so the screens right after a results screen
// were never looked at.
func (w *Watcher) record(b *burst) {
	merged, best := mergeBurst(b)
	dir := w.burstDir(b)
	if best == nil {
		return
	}
	need := w.cfg.StableFrames
	if need <= 0 {
		need = 1
	}
	vote := fmt.Sprintf("vote: %d frames, %d readings, best seen %d times", b.frames, len(b.readings), best.count)
	if best.count < need {
		ms := int(b.last.Sub(b.start)/time.Millisecond) + int(1000/w.frameRate())
		w.note(fmt.Sprintf("リザルト画面が %.1f 秒（%d フレーム）だけ見えましたが、同じ読み取りが %d 回未満だったので記録しませんでした。smashrate.toml の stable_frames を 1 にすると 1 フレームでも記録します。", float64(ms)/1000, b.frames, need))
		burstLogDir(dir, vote)
		return
	}
	w.dispatch(&recordJob{dir: dir, img: best.img, samples: append([]image.Image(nil), best.samples...), merged: merged, vote: vote, start: b.start, sel: w.selectFrames(b.start)})
}

// dispatch records job: on the record worker when the watcher runs
// asynchronously, else at once.
func (w *Watcher) dispatch(job *recordJob) {
	if !w.async {
		w.runRecord(job)
		return
	}
	w.workerOnce.Do(func() {
		w.jobs = make(chan *recordJob, 8)
		go func() {
			for j := range w.jobs {
				w.runRecord(j)
				w.pendingJobs.Done()
			}
		}()
	})
	w.pendingJobs.Add(1)
	w.jobs <- job
}

// recordJob is one vote handed to the record worker. Everything in it is
// owned by the job: the frames are never written again, merged is a copy.
type recordJob struct {
	dir     string
	img     image.Image
	samples []image.Image
	merged  *Reading
	vote    string
	start   time.Time   // when the results screen appeared
	sel     *selectShot // the select screen before the match (see roster.go)
}

func (w *Watcher) runRecord(j *recordJob) {
	w.kitStart, w.jobDir = j.start, j.dir
	w.handleWith(j.img, j.samples, j.merged, j.sel)
	w.mu.Lock()
	last := w.stats.LastMessage
	w.mu.Unlock()
	burstLogDir(j.dir, "result: "+last)
	burstLogDir(j.dir, j.vote)
}

// Drain waits until every vote handed to the record worker is recorded.
// The background writes (ring, burst frames) are waited for too.
func (w *Watcher) Drain() {
	w.pendingJobs.Wait()
	w.bgPending.Wait()
}

// playedEnough is how long a moving picture (other than the results
// screen) must be seen after a match is recorded before the same result
// counts as a new match: a match plus the screens around it take longer.
const playedEnough = 30 * time.Second

// notePlay samples a frame that is not the results screen once a second
// and adds the time to the play timeline when the picture moved. A pause (capture
// idle, the Switch asleep, No Signal) adds nothing, however long.
func (w *Watcher) notePlay(h uint64, now time.Time) {
	gap := now.Sub(w.playAt)
	if !w.playAt.IsZero() && gap < time.Second {
		return
	}
	if !w.playAt.IsZero() && Hamming(h, w.playHash) > changedBits {
		w.mu.Lock()
		w.playTotal += min(gap, 2*time.Second)
		if len(w.playMarks) >= maxPlayMarks {
			w.playMarks = append(w.playMarks[:0], w.playMarks[maxPlayMarks/2:]...)
		}
		w.playMarks = append(w.playMarks, playMark{at: now, total: w.playTotal})
		w.mu.Unlock()
	}
	w.playHash, w.playAt = h, now
}

// playMark is the play seen in all by one moment.
type playMark struct {
	at    time.Time
	total time.Duration
}

// maxPlayMarks bounds the play timeline: one mark a second of play, so
// over an hour of it, far longer than a record waits for the worker.
const maxPlayMarks = 4096

// playedBy is the play seen in all by t (w.mu held). Before the first mark
// kept it is 0: a time that old only makes the play since it look longer.
func (w *Watcher) playedBy(t time.Time) time.Duration {
	i := sort.Search(len(w.playMarks), func(i int) bool { return w.playMarks[i].at.After(t) })
	if i == 0 {
		return 0
	}
	return w.playMarks[i-1].total
}

// sameMatch reports whether in is the match recorded last, read again: the
// same placement on every port, no port with two different people on it,
// and no match played since (within CooldownSeconds, or with less than
// playedEnough of moving picture seen since; 2026-11-23: capture stopped on
// the results screen shows that screen again when it resumes, minutes
// later or after a restart). A port read as a CPU on one reading and
// as a person on another is no contradiction: one screen reads that way as
// its panels flip (a tag read on one page and not on the next, a
// half-flipped panel taken for a CPU's), and on 2026-11-23 one 4-player
// match was recorded three times, with one, two and three people in it.
// better is true when this reading names more people than the recorded
// one; the record is then corrected rather than kept. at is when this
// reading's screen appeared.
func (w *Watcher) sameMatch(in core.MatchInput, at time.Time) (id int64, better, reread bool) {
	key, people := placementKey(in)
	w.mu.Lock()
	defer w.mu.Unlock()
	played := w.playedBy(at) - w.playedBy(w.lastAt)
	if w.lastMatch == 0 || (!at.Before(w.cooldown) && played >= playedEnough) {
		return 0, false, false
	}
	if w.restored && !w.kitVictoryAt.IsZero() && !w.kitVictoryAt.After(at) {
		// A victory screen since the start, and the last record was made
		// before it: its results screen comes after its victory screen, so
		// this one ended a later match, whatever the placements.
		// (2026-12-15: #486 at 23:16, a rematch with the same winner, the
		// Switch asleep on its victory screen at 23:19, the server
		// restarted at 23:29; at the 23:31 wake the rematch's results were
		// taken for #486's.)
		return 0, false, false
	}
	if key != w.lastSeen {
		// Other placements, but the very same people on the very same ports
		// and no match played since: the same screen read again, better
		// (2026-11-25, seven players with two tied 6th: one column unread on
		// the first frames, its placement inferred as 7th, read as 6th a
		// moment later, and recorded twice). The later reading replaces it.
		// Not after a restart, unless the record is minutes old: the play
		// seen before the restart is forgotten, and the same people may
		// have played again. (2026-12-12: two 1-on-1 rematches after
		// #423, the Switch asleep on the last one's victory screen, the PC
		// restarted at 06:31; at the 16:51 wake that match's results, the
		// other player winning, replaced #423's.)
		if w.restored && at.Sub(w.restoredAt) > restoredFresh {
			return 0, false, false
		}
		if played < playedEnough && len(people) >= 2 && len(people) == len(in.Entries) && maps.Equal(people, w.lastPeople) {
			w.lastSeen = key
			return w.lastMatch, true, true
		}
		return 0, false, false
	}
	var differ []string
	for port, name := range people {
		if was, ok := w.lastPeople[port]; ok && was != name {
			if played >= playedEnough {
				return 0, false, false // other people: another match
			}
			differ = append(differ, fmt.Sprintf("P%d %s / %s", port, was, name))
		}
	}
	if len(differ) > 0 {
		// The same placement on every port and no match played since: one
		// match whose tags read differently (2026-11-26: the results page
		// read 1P's tag as another name, the ready page and the select
		// screen read it right, 6 s later; recorded twice). The record
		// stays; which reading is right is for a person to say.
		sort.Strings(differ)
		log.Printf("vision: #%d read again with other names (%s: recorded / now); kept as recorded, `reassign` if it is wrong", w.lastMatch, strings.Join(differ, ", "))
		return w.lastMatch, false, false
	}
	if len(people) > len(w.lastPeople) {
		w.lastPeople = people
		return w.lastMatch, true, false
	}
	return w.lastMatch, false, false
}

// recorded remembers the match just recorded for sameMatch.
func (w *Watcher) recorded(in core.MatchInput, id int64, at time.Time) {
	key, people := placementKey(in)
	cd := time.Duration(w.cfg.CooldownSeconds) * time.Second
	if cd <= 0 {
		cd = 60 * time.Second
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastSeen, w.lastMatch, w.lastPeople, w.lastAt, w.cooldown = key, id, people, at, at.Add(cd)
	w.restored = false
}

// restoredFresh is how old a match read back at start may be for another
// reading of the same people to still correct it (a restart right after a
// record, its screen still up); see sameMatch.
const restoredFresh = 5 * time.Minute

// placementKey is a match's placements by port, and who of its entries
// are people (not CPUs), by port.
func placementKey(in core.MatchInput) (key string, people map[int]string) {
	parts := make([]string, 0, len(in.Entries))
	people = map[int]string{}
	for _, e := range in.Entries {
		parts = append(parts, fmt.Sprintf("P%d=%d", e.Port, e.Rank))
		if !e.CPU {
			people[e.Port] = e.Player
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ";"), people
}

func (w *Watcher) frameRate() float64 {
	if w.cfg.FPS > 0 {
		return w.cfg.FPS
	}
	return 4
}

func (w *Watcher) handle(img image.Image, samples []image.Image, r *Reading) {
	w.kitStart = w.now()
	w.handleWith(img, samples, r, nil)
}

// handleWith is handle with the select screen seen before the match (nil
// when none was): its roster names every port of a vote from the ready
// page alone, and fills the names and characters the results screen left
// unread.
func (w *Watcher) handleWith(img image.Image, samples []image.Image, r *Reading, sel *selectShot) {
	// Placements first: a reading that cannot be recorded must not OCR
	// tags and register people (2026-11-22: a 3-player screen read as a
	// 2-player one, no placement on it, still created a player "ー3P骭").
	read := 0
	for _, s := range r.Slots {
		if s.Rank > 0 {
			read++
		}
	}
	if read == 0 {
		// not one numeral where this screen has them: not a results screen
		// (a desktop, a transition) whatever its template said
		log.Printf("vision: %d-player %s reading with no placement read; not recorded", r.Players, r.Page)
		w.mu.Lock()
		w.stats.LastMessage, w.stats.LastMessageAt = "順位がひとつも読めなかったためリザルト画面ではないと判断しました（記録なし）", time.Now()
		w.mu.Unlock()
		return
	}
	if read == len(r.Slots)-2 && r.Page == PageReady && w.hudPlacements(r, w.kitStart) {
		// the last two to leave the results pressed on together: the HUD
		// of the match tells which of them went out first (hud.go)
		read = len(r.Slots)
	}
	if read < len(r.Slots) {
		if r.Page == PageReady {
			// a ready page caught before every panel flipped: the next
			// appearance reads the rest; nothing to tell anyone yet
			log.Printf("vision: %d-player ready page with %d of %d placements; not recorded", r.Players, read, len(r.Slots))
			return
		}
		w.note("順位が読めなかったため記録していません。手動で `record` してください。")
		return
	}
	// The roster names every port too: it fills the names the results
	// screen left unread and is checked against the ones it read (a tag on a
	// panel still sliding in can be cut short or read as a grey CPU panel:
	// 2026-11-26 #39 recorded はるか as a CPU and かねこ as someone else,
	// while the select screen had both right).
	var roster []RosterEntry
	if sel != nil && len(sel.frames) > 0 {
		if roster = w.readRoster(sel.frames, sel.uncovered, len(r.Slots)); len(roster) != len(r.Slots) {
			log.Printf("vision: the select screen showed %d players, the results %d: roster not used", len(roster), len(r.Slots))
			roster = nil
		}
		if roster != nil {
			w.rereadListed(roster, sel)
			w.nameFromHUD(roster, sel.hud[len(roster)])
		}
		unnamed := roster == nil
		var seen []string
		for _, e := range roster {
			if e.Name == "" && !e.CPU {
				unnamed = true
			}
			who := e.Name
			switch {
			case e.CPU:
				who = "CPU"
			case who == "":
				who = "?"
			}
			seen = append(seen, fmt.Sprintf("P%d %s(%s)", e.Port, who, e.Char))
		}
		if roster != nil {
			log.Printf("vision: select screen read: %s", strings.Join(seen, ", "))
		}
		if unnamed {
			w.keepSelect(w.jobDir, sel)
		}
	}
	switch {
	case r.FromVictory && r.VictoryCards != nil && roster != nil && !victoryCardRanks(r, roster):
		log.Printf("vision: the victory screen's cards (ports %v, 0 = CPU; winner's badge %d) do not fit the select screen's seats; not recorded", r.VictoryCards, r.VictoryBadge)
		roster = nil
	case r.FromVictory && r.VictoryCards == nil && roster != nil && !victoryRanks(r, roster):
		log.Printf("vision: the victory screen's runner-up card (port %d, 0 = CPU) does not fit the select screen's seats; not recorded", r.VictoryLoser)
		roster = nil
	}
	if r.FromVictory && roster == nil {
		w.note(fmt.Sprintf("勝者画面のまま Switch がスリープしましたが、試合前のキャラ選択画面の %d 人と合わせられなかったため記録していません。手動で `record` してください。", len(r.Slots)))
		return
	}
	if r.Page == PageReady && roster == nil {
		w.note(fmt.Sprintf("試合の順位（%d 人）は読めましたが、リザルト画面が飛ばされ、試合前のキャラ選択画面も読めなかったため、誰が何Pか分からず記録していません。手動で `record` してください。", len(r.Slots)))
		return
	}
	layout := r.Layout
	var in core.MatchInput
	in.Source = "vision"
	var unknown []string
	var unidentified, placeholders []int
	guessed := false // a placement inferred, not read
	for _, s := range r.Slots {
		guessed = guessed || s.Inferred
	}
	var newcomers []string
	b := img.Bounds()
	for i, s := range r.Slots {
		if i >= len(layout.Slots) {
			break
		}
		if r.Page == PageReady {
			// no tags on this page: who is who comes from the select screen
			e := roster[i]
			name, cpu := e.Name, e.CPU
			switch {
			case cpu:
				placeholders = append(placeholders, s.Port)
				name = core.CPUName
			case name == "":
				unidentified = append(unidentified, s.Port)
				continue
			}
			in.Entries = append(in.Entries, core.EntryInput{Player: name, Port: s.Port, Team: s.Port, Rank: s.Rank, Character: e.Char, CPU: cpu})
			continue
		}
		// Regions as the detector used them (shifted for the winner's panel).
		nameRect, charRect := Rect(b, s.NameRegion), Rect(b, s.CharRegion)
		// The name tag identifies the human: learned hash first, OCR for a
		// tag never seen before, manual labelling as the last resort.
		name, placeholder := s.Name, s.Placeholder
		frames := sampleFrames(img, samples)
		var tagCrops []image.Image
		var perFrame []uint64
		if r.Cards {
			// the card page: the tag sits where the reading says
			for _, f := range frames {
				tr := Rect(f.Bounds(), s.NameRegion)
				tagCrops = append(tagCrops, Crop(f, tr))
				perFrame = append(perFrame, TagHash(f, tr))
			}
		} else {
			tagCrops = tagCropsOf(frames, layout, i, s.Winner)
			perFrame = tagHashes(frames, layout, i, s.Winner)
		}
		// the tag as it is on every sampled frame at once (sparkles drop
		// out), then as it looks on each frame on its own
		hashes := append([]uint64{TagHashFrames(tagCrops)}, perFrame...)
		if name == "" && !placeholder {
			for _, h := range hashes {
				if lbl, _, ok := w.det.classify(KindName, h, w.cfg.NameThreshold); ok {
					if strings.HasPrefix(lbl, "#") {
						placeholder = true
					} else {
						name = lbl
					}
					break
				}
			}
		}
		var re RosterEntry
		if roster != nil {
			re = rosterFor(roster, r.Slots, i)
		}
		if name == "" && !placeholder && roster != nil {
			// unread here, but the select screen named this port
			name, placeholder = re.Name, re.CPU
		}
		if roster != nil {
			name, placeholder = w.checkRoster(s, name, placeholder, re, tagCrops, hashes)
		}
		if s.NameWeak && name != "" && !placeholder {
			// one frame's vote: if OCR of the settled tag names someone
			// else, they are who it is (and their tag is learned)
			if alt := w.confirmTag(tagCrops); alt != "" && alt != name {
				log.Printf("vision: P%d: tag voted %q on one frame, OCR reads %q: taking %q", s.Port, name, alt, alt)
				for _, h := range hashes {
					w.learn(KindName, alt, h)
				}
				name = alt
			}
		}
		if name == "" && !placeholder {
			var created bool
			need := 1 // wide panels: OCR reads a tag reliably
			if layout.Slots[i].Rank.Y >= 0.1 {
				need = 2 // narrow panels (5-8 players): small text, readings must agree
			}
			name, created, placeholder = w.readTag(tagCrops, hashes, need)
			if created {
				newcomers = append(newcomers, name)
			}
		}
		cpu := false
		if placeholder {
			// a CPU (or a human without a name tag): kept in the record as
			// the CPU pseudo-player with its character and placement; the
			// match is then not rated
			placeholders = append(placeholders, s.Port)
			name, cpu = core.CPUName, true
		} else if name == "" {
			unidentified = append(unidentified, s.Port)
			id := w.stash(KindName, s.NameHash, img, nameRect)
			unknown = append(unknown, fmt.Sprintf("P%d 名前タグ → %s", s.Port, id))
			continue
		}
		// Character: learned hash, else OCR of the caption (self-learning),
		// else a crop for manual labelling.
		// The caption is read before the select screen's fighter is taken:
		// that one can be a fighter only hovered before the last pick
		// (2026-11-26 #39: two Dededes as Ryu and Donkey Kong, the caption
		// reading DEDEDE).
		char := s.Char
		if char == "" {
			char = w.readChar(Crop(img, charRect), s.CharHash)
		} else if roster != nil {
			char = w.checkChar(s.Port, char, roster[i].Char, Crop(img, charRect), s.CharHash)
		}
		if char != "" && roster != nil {
			// the caption named the fighter: the select screen's portrait
			// of it is that fighter's from now on
			w.learnPortraits(roster[i], char)
		}
		if char == "" && roster != nil {
			char = roster[i].Char
		}
		if char == "" {
			id := w.stash(KindChar, s.CharHash, img, charRect)
			unknown = append(unknown, fmt.Sprintf("P%d キャラ → %s", s.Port, id))
		}
		// Placement numerals are matched by shape (built-in 1 and 2, the
		// rest learned once); an unknown digit is stashed for `learn`.
		rank := s.Rank
		if rank == 0 {
			_, _, rankRegion := SlotRegions(img, layout, i, false)
			id := w.stash(KindRank, s.RankHash, img, Rect(b, rankRegion))
			unknown = append(unknown, fmt.Sprintf("P%d 順位 → %s", s.Port, id))
		}
		if s.Inferred && !s.FromHUD && s.RankHash != 0 {
			// the numeral was unread but its placement followed from the
			// others: remember the shape so it is read directly next time
			w.learn(KindRank, strconv.Itoa(rank), s.RankHash)
		}
		in.Entries = append(in.Entries, core.EntryInput{Player: name, Port: s.Port, Team: s.Port, Rank: rank, Character: char, CPU: cpu})
	}

	// Team battle and free-for-all share the same results screen. Teammates
	// share a placement, but so do free-for-all players knocked out at the
	// same moment: tied players are one team only when their panels share a
	// team colour (see teams.go); otherwise each is their own team with a
	// tied placement.
	seenRank := map[int]int{}
	for _, e := range in.Entries {
		seenRank[e.Rank]++
	}
	tied := false
	for rk, n := range seenRank {
		if rk > 0 && n > 1 {
			tied = true
		}
	}
	teams := r.Team
	// a victory screen's cards are each in their own port colour: a team
	// battle's (team colours) never fits the seats (victoryCardRanks)
	if tied && !teams && !r.FromVictory {
		var ranks []int
		for _, s := range r.Slots {
			ranks = append(ranks, s.Rank)
		}
		teams = tiesAreTeams(img, layout, ranks)
	}
	if teams {
		for i := range in.Entries {
			in.Entries[i].Team = in.Entries[i].Rank
		}
	}
	if tied && len(seenRank) == 1 { // everyone tied: nothing to rate, team or not
		w.note("全員が同順位のため記録しません（チーム分けが判定できません）。")
		return
	}

	var msg []string
	complete := len(in.Entries) >= 2
	for _, e := range in.Entries {
		if e.Rank == 0 {
			complete = false
		}
	}
	if len(placeholders) > 0 && len(unidentified) == 0 && complete {
		// CPU fighters or humans without a name tag: the match is kept for
		// the record (see core.Rated) but moves nobody's rating
		msg = append(msg, fmt.Sprintf("列 %v は CPU か名前タグ未設定なので、この試合はレート対象外として記録します。人同士の試合は本体の「名前」で各自の名前を選んでください。", placeholders))
	}
	if len(newcomers) > 0 {
		msg = append(msg, fmt.Sprintf("新しいプレイヤーを登録しました: %s（読み間違いなら `rename <今の名前> <正しい名前>`、既存の人なら `merge <今の名前> <既存の名前>`）", strings.Join(newcomers, ", ")))
	}
	if len(unidentified) > 0 {
		msg = append(msg, fmt.Sprintf("列 %v のプレイヤーを特定できなかったため記録していません（名前タグ未設定の P1/P2 表示や CPU も対象外です）。本人のタグなら `learn <画像ID> <名前>` で教えると次回から自動で判別します。", unidentified))
	}
	if len(unknown) > 0 {
		msg = append(msg, "未知の画像があります。`learn <画像ID> <ラベル>` で教えてください:\n  "+strings.Join(unknown, "\n  "))
	}
	if len(unidentified) == 0 && complete {
		id, better, reread := w.sameMatch(in, w.kitStart)
		if reread && guessed {
			// a placement guessed from the others must not overwrite ones
			// read directly (a tie makes the guess wrong)
			log.Printf("vision: #%d read again with a guessed placement; kept as recorded", id)
			return
		}
		if id != 0 && !better {
			log.Printf("vision: the results screen of #%d again, no match played since; not recorded", id)
			return
		}
		var m *core.Match
		var err error
		if better {
			if err = w.core.UpdateMatch(id, in); err == nil {
				m, err = w.core.MatchByID(id)
			}
			if err == nil {
				msg = append(msg, fmt.Sprintf("同じ試合を読み直したので #%d を更新しました。", id))
			}
		} else if m, err = w.core.RecordMatch(in); err == nil {
			w.recorded(in, m.ID, w.kitStart)
		}
		if err == nil && sel != nil && len(in.Entries) == len(r.Slots) {
			w.learnHUDNames(in, sel.hud[len(in.Entries)])
		}
		if err != nil {
			msg = append(msg, "自動記録に失敗: "+err.Error())
		} else {
			w.keepEvidence(m.ID, img)
			w.matchRecorded(m, r, w.kitStart)
			if m.Rated {
				msg = append(msg, "自動記録しました "+describe(*m))
			} else {
				msg = append(msg, "CPU 戦として記録しました（レート対象外） "+describe(*m))
			}
			var fromHUD []string
			for _, s := range r.Slots {
				if s.FromHUD {
					fromHUD = append(fromHUD, fmt.Sprintf("P%d", s.Port))
				}
			}
			if len(fromHUD) > 0 {
				msg = append(msg, fmt.Sprintf("%s の順位はレディ画面に出なかったため、試合中のダメージ表示が消えた順から決めました。違っていたら `fix` で直してください。", strings.Join(fromHUD, " と ")))
			}
		}
	} else if len(unidentified) == 0 {
		msg = append(msg, "順位が読めなかったため記録していません。手動で `record` してください。")
	}
	w.note(strings.Join(msg, "\n"))
}

func describe(m core.Match) string {
	es := append([]core.Entry(nil), m.Entries...)
	sort.Slice(es, func(i, j int) bool { return es[i].Rank < es[j].Rank })
	var parts []string
	for _, e := range es {
		s := fmt.Sprintf("%d位 %s", e.Rank, e.PlayerName)
		if ch, ok := characters.ByKey(e.Character); ok {
			s += "(" + ch.NameJA + ")"
		}
		if e.DisplayAfter != 0 {
			s += fmt.Sprintf(" %+d", e.DisplayAfter-e.DisplayBefore)
		}
		parts = append(parts, s)
	}
	return fmt.Sprintf("#%d [%s] %s", m.ID, m.Mode, strings.Join(parts, ", "))
}

// stash saves a crop for later labelling and returns its id.
func (w *Watcher) stash(kind string, hash uint64, img image.Image, r image.Rectangle) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	// reuse an id if the same hash is already pending
	for id, p := range w.pending {
		if p.Kind == kind && Hamming(p.Hash, hash) <= 2 {
			return id
		}
	}
	id := fmt.Sprintf("%s-%d", kind, time.Now().Unix()%100000)
	for i := 0; ; i++ {
		if _, exists := w.pending[id]; !exists {
			break
		}
		id = fmt.Sprintf("%s-%d-%d", kind, time.Now().Unix()%100000, i)
	}
	dir := filepath.Join(w.dataDir, "unknown")
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, id+".png")
	if err := SavePNG(path, Crop(img, r)); err != nil {
		log.Printf("vision: save crop: %v", err)
	}
	w.pending[id] = pendingCrop{Kind: kind, Hash: hash, Path: path, Seen: time.Now()}
	return id
}

// Pending lists crop ids waiting for labels.
func (w *Watcher) Pending() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := make([]string, 0, len(w.pending))
	for id := range w.pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// PendingCrop describes one crop waiting for a label (for the web UI).
type PendingCrop struct {
	ID   string    `json:"id"`
	Kind string    `json:"kind"` // char | rank | name
	Seen time.Time `json:"seen"`
}

// PendingCrops lists the crops waiting for a label, oldest first.
func (w *Watcher) PendingCrops() []PendingCrop {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]PendingCrop, 0, len(w.pending))
	for id, p := range w.pending {
		out = append(out, PendingCrop{ID: id, Kind: p.Kind, Seen: p.Seen})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seen.Before(out[j].Seen) })
	return out
}

// CropPath returns the PNG file of a pending crop.
func (w *Watcher) CropPath(id string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.pending[id]
	return p.Path, ok
}

// Discard drops a pending crop without learning anything.
func (w *Watcher) Discard(id string) {
	w.mu.Lock()
	p, ok := w.pending[id]
	delete(w.pending, id)
	w.mu.Unlock()
	if ok {
		_ = os.Remove(p.Path)
	}
}

// Event is one notification the watcher produced.
type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Events returns the most recent notifications, newest first.
func (w *Watcher) Events() []Event {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]Event, len(w.events))
	for i, e := range w.events {
		out[len(w.events)-1-i] = e
	}
	return out
}

// Learn labels a pending crop, stores it as a template and reloads.
func (w *Watcher) Learn(id, label string) error {
	w.mu.Lock()
	p, ok := w.pending[id]
	w.mu.Unlock()
	if !ok {
		return fmt.Errorf("no pending crop %q", id)
	}
	lbl, err := NormalizeLabel(p.Kind, label)
	if err != nil {
		return err
	}
	if p.Kind == KindName {
		pl, err := w.core.GetOrCreatePlayer(lbl)
		if err != nil {
			return err
		}
		lbl = pl.Name
	}
	if err := w.core.AddTemplate(p.Kind, lbl, p.Hash); err != nil {
		return err
	}
	w.mu.Lock()
	delete(w.pending, id)
	w.mu.Unlock()
	_ = os.Remove(p.Path)
	// a corrected reading should be recorded on the next identical screen
	w.forgetLastSeen()
	return w.det.Reload(w.core)
}

func (w *Watcher) forgetLastSeen() {
	w.mu.Lock()
	w.lastSeen = ""
	w.mu.Unlock()
}

// Reload refreshes templates (after `vision teach`).
func (w *Watcher) Reload() error { return w.det.Reload(w.core) }

// TeachScreen learns the frame on screen right now as the results screen
// for the given player count (the web UI's "this is a results screen"
// button), keeps a copy under data/screens and reloads the templates.
func (w *Watcher) TeachScreen(players int, mode string) error {
	img := w.LastFrame()
	if img == nil {
		return errors.New("まだ映像が来ていない")
	}
	if err := Teach(w.core, w.cfg, img, players, mode, nil, nil, nil); err != nil {
		return err
	}
	dir := filepath.Join(w.dataDir, "screens")
	_ = os.MkdirAll(dir, 0o755)
	name := fmt.Sprintf("results-%d%s-%s.png", players, map[bool]string{true: "-team", false: ""}[mode == "team"], w.now().Format("20060102-150405"))
	if err := SavePNG(filepath.Join(dir, name), img); err != nil {
		log.Printf("vision: save screen: %v", err)
	}
	w.forgetLastSeen()
	return w.det.Reload(w.core)
}

// sampleFrames is the frame a reading was taken from followed by the other
// sampled frames of the same screen, without duplicates.
func sampleFrames(img image.Image, samples []image.Image) []image.Image {
	out := []image.Image{img}
	for _, f := range samples {
		if f != nil && f != img {
			out = append(out, f)
		}
	}
	return out
}

// tagCropsOf cuts slot i's name tag out of each frame, with the regions as
// they sit in that frame (the headers move while the screen animates in).
func tagCropsOf(frames []image.Image, layout config.Layout, i int, winner bool) []image.Image {
	out := make([]image.Image, 0, len(frames))
	for _, f := range frames {
		_, name, _ := SlotRegions(f, layout, i, winner)
		out = append(out, Crop(f, Rect(f.Bounds(), name)))
	}
	return out
}

// tagHashes is slot i's tag hash on each frame, the reading's own first.
func tagHashes(frames []image.Image, layout config.Layout, i int, winner bool) []uint64 {
	out := make([]uint64, 0, len(frames))
	for _, f := range frames {
		_, name, _ := SlotRegions(f, layout, i, winner)
		out = append(out, TagHash(f, Rect(f.Bounds(), name)))
	}
	return out
}
