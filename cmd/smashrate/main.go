// Command smashrate is the single binary that runs everything: the web UI,
// the JSON API, the Slack bot and the capture-board watcher.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/httpapi"
	"github.com/aTeNa0001/smashrate/internal/ocr"
	"github.com/aTeNa0001/smashrate/internal/parse"
	"github.com/aTeNa0001/smashrate/internal/slackbot"
	"github.com/aTeNa0001/smashrate/internal/vision"
)

// version is set by the release build (-ldflags "-X main.version=v1.2.3").
var version = "dev"

const usage = `smashrate - Smash Bros. local rating system

Usage:
  smashrate [-config smashrate.toml] <command> [args]

Commands:
  version                     print the build version
  doctor                      check that everything the config needs is available (ffmpeg, device, OCR, Slack, ...)
  serve                       run web UI / API (+ Slack bot and capture watcher if enabled)
  record "A:mario > B:link"   record a match (same syntax as Slack)
  rank [1v1|ffa|team]         print the leaderboard
  stats <name>                print a player's statistics
  history [n]                 print recent matches
  balance <teams> <names...> [uneven]
                              propose balanced teams (2-4 teams, up to 8 players; "uneven" allows unequal sizes)
  delete <match-id>           delete a match and recompute
  fix <match-id> <name|P<port>> <char>  correct a character (P4: the entry on port 4)
  reassign <match-id> P<port> <player>  give the entry on a port to another existing player (a tag read as the wrong person)
  rename <old> <new>          fix a misread player name
  merge <duplicate> <keep>    merge a duplicate player into another and recompute
  recompute                   rebuild every rating from the match history
  backup <file.db>            write a consistent copy of the database (safe while serve runs)
  reset-matches --yes         delete all matches and ratings, keep players and learned templates (after a trial run)
  vision devices              list capture devices seen by ffmpeg
  vision snapshot [-out f]    grab one frame from the capture board to a PNG
  vision regions -image f [-players N] [-mode team]
                              write crops of every layout region (for tuning smashrate.toml)
  vision teach -image f -players N [-page results|detail|ready]
                              learn what the results screen looks like (once per player count);
                              characters, placements and name tags are then learned automatically.
                              Team battles need nothing extra: tied placements mean one team.
                              Optional: -chars a,b -ranks 1,2 -names Taro,Hanako to pre-teach them.
  vision teach -image f -page select [-names a,,c] [-chars x,,z]
                              learn the select screen's name boxes (left to right, "" skips one)
                              as those players: for a tag OCR cannot read (a one-letter name);
                              -chars learns the portraits as those fighters (the select screen
                              then knows them without reading their names)
  vision test -image f [-ocr] run the detector on a screenshot and print what it sees (-ocr: also what OCR reads)
  vision replay [dir ...]       replay saved appearances (data/bursts) through the detector; no recording
  vision ocr -image f         run the name-tag OCR engine on an image and print the text
  vision watch                run only the capture watcher (no web server)
`

func main() {
	log.SetFlags(log.Ltime)
	cfgPath := flag.String("config", "smashrate.toml", "config file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if flag.Arg(0) == "version" {
		fmt.Println("smashrate", version)
		return
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(cfg.Server.DataDir, 0o755); err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Server.Database), 0o755); err != nil {
		fatal(err)
	}
	c, err := core.Open(cfg.Server.Database)
	if err != nil {
		fatal(err)
	}
	defer c.Close()

	args := flag.Args()[1:]
	switch flag.Arg(0) {
	case "serve":
		err = serve(cfg, c)
	case "doctor":
		err = doctor(*cfgPath, cfg, c)
	case "record":
		// record [-at RFC3339] <placements>: -at for a match the capture missed
		var at time.Time
		if len(args) >= 2 && args[0] == "-at" {
			if at, err = time.Parse(time.RFC3339, args[1]); err != nil {
				break
			}
			args = args[2:]
		}
		err = record(c, at, strings.Join(args, " "))
	case "rank":
		err = rank(c, strings.Join(args, " "))
	case "stats":
		err = stats(c, strings.Join(args, " "))
	case "history":
		err = history(c, args)
	case "balance":
		err = balanceCmd(c, args)
	case "delete":
		err = deleteCmd(c, args)
	case "fix":
		err = fixCmd(c, args)
	case "reassign":
		// reassign <match-id> P<port> <player> [-new]: a tag read as the
		// wrong person (or as a CPU); -new registers a player not seen yet
		const usage = "usage: reassign <match-id> P<port> <player> [-new]"
		isNew := len(args) == 4 && args[3] == "-new"
		if (len(args) != 3 && !isNew) || len(args[1]) < 2 || (args[1][0] != 'P' && args[1][0] != 'p') {
			err = errors.New(usage)
			break
		}
		id, e1 := strconv.ParseInt(args[0], 10, 64)
		port, e2 := strconv.Atoi(args[1][1:])
		if e1 != nil || e2 != nil {
			err = errors.New(usage)
			break
		}
		if isNew {
			if _, err = c.GetOrCreatePlayer(args[2]); err != nil {
				break
			}
		}
		err = c.ReassignEntry(id, port, args[2])
	case "remove-player":
		if len(args) != 1 {
			err = errors.New("usage: remove-player <name>   (only a player with no matches, e.g. a misread name tag)")
		} else {
			err = c.RemovePlayer(args[0])
		}
	case "rename":
		if len(args) != 2 {
			err = errors.New("usage: rename <old> <new>")
		} else {
			err = c.RenamePlayer(args[0], args[1])
		}
	case "merge":
		if len(args) != 2 {
			err = errors.New("usage: merge <duplicate> <keep>")
		} else {
			err = c.MergePlayers(args[0], args[1])
		}
	case "recompute":
		err = c.Recompute()
		if err == nil {
			fmt.Println("recomputed")
		}
	case "backup":
		// safe while serve is running; deploy/backup.ps1 runs it daily
		if len(args) != 1 {
			err = errors.New("usage: backup <file.db>")
		} else {
			var n int
			if n, err = c.Backup(args[0]); err == nil {
				fmt.Printf("backup written to %s (%d matches, integrity ok)\n", args[0], n)
			}
		}
	case "reset-matches":
		if len(args) != 1 || args[0] != "--yes" {
			err = errors.New("this deletes every match and rating (players and learned templates are kept); run: reset-matches --yes")
		} else if err = c.ResetMatches(); err == nil {
			fmt.Println("all matches and ratings deleted; players and vision templates kept")
		}
	case "vision":
		err = visionCmd(cfg, c, args)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

// openLog appends log output to data/smashrate.log, rotating it once at
// startup when it has grown past 10 MB (the previous file is kept as .1).
func openLog(dataDir string) (*os.File, error) {
	path := filepath.Join(dataDir, "smashrate.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 10<<20 {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

func serve(cfg config.Config, c *core.Core) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if f, err := openLog(cfg.Server.DataDir); err == nil {
		defer f.Close()
		log.SetOutput(io.MultiWriter(os.Stderr, f))
		log.SetFlags(log.Ldate | log.Ltime)
	} else {
		log.Printf("log file: %v (logging to stderr only)", err)
	}
	log.Printf("smashrate %s starting", version)

	var watcher *vision.Watcher
	var bot *slackbot.Bot
	opts := httpapi.Options{Auth: cfg.Server.Auth, Version: version, DataDir: cfg.Server.DataDir}
	if cfg.Vision.Enabled {
		// the watcher is created below; the web UI only ever sees it through
		// this value, so build it first
		w, err := vision.NewWatcher(cfg.Vision, c, cfg.Server.DataDir, func(s string) {
			log.Println("vision:", s)
			if bot != nil {
				bot.Notify(s)
			}
		})
		if err != nil {
			return err
		}
		w.KeepSelectOverRestarts()
		watcher = w
		opts.Vision = w
	}
	srv, err := httpapi.New(c, opts)
	if err != nil {
		return err
	}
	if cfg.Server.Auth.Enabled() {
		log.Printf("web login enabled (read_requires_login=%v, trust_cloudflare_access=%v)", cfg.Server.Auth.ReadRequiresLogin, cfg.Server.Auth.TrustCloudflareAccess)
	} else {
		log.Printf("web login disabled: anyone who can reach %s can record and delete", cfg.Server.Addr)
	}

	if cfg.Slack.Enabled {
		if cfg.Slack.BotToken == "" || cfg.Slack.AppToken == "" {
			return errors.New("slack.enabled but bot_token/app_token missing")
		}
	}
	if cfg.Slack.Enabled {
		var learner slackbot.Learner
		if watcher != nil {
			learner = watcher
		}
		bot = slackbot.New(cfg.Slack, cfg.Server.BaseURL, c, learner)
		go func() {
			// Run only returns once the connection is gone; that is an error
			// unless we are shutting down
			if err := bot.Run(ctx); ctx.Err() == nil {
				log.Printf("slack: %v", err)
			}
		}()
	}
	if watcher != nil {
		go watcher.RunLoop(ctx, func() (vision.FrameSource, error) { return vision.OpenFFmpeg(cfg.Vision) })
	}

	hs := &http.Server{Addr: cfg.Server.Addr, Handler: srv}
	go func() {
		<-ctx.Done()
		hs.Close()
	}()
	ln, err := listenRetry(ctx, cfg.Server.Addr, 20*time.Second)
	if err != nil {
		log.Printf("fatal: %v", err)
		return err
	}
	log.Printf("web UI on http://%s", ln.Addr())
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("fatal: %v", err)
		return err
	}
	return nil
}

// localClient talks to the running serve process on this machine. When the
// web login is on it signs in with the configured password first, so the
// CLI can use the API (doctor, vision snapshot) like a logged-in browser.
func localClient(cfg config.Config) (*http.Client, string) {
	host, port, _ := net.SplitHostPort(cfg.Server.Addr)
	if host == "" {
		host = "localhost"
	}
	base := fmt.Sprintf("http://%s:%s", host, port)
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Timeout: 3 * time.Second, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if cfg.Server.Auth.Password != "" {
		form := url.Values{"password": {cfg.Server.Auth.Password}, "next": {"/"}}
		if resp, err := cl.PostForm(base+"/login", form); err == nil {
			resp.Body.Close()
		}
	}
	return cl, base
}

// listenRetry keeps trying to bind addr for up to wait. Right after
// "schtasks /End; schtasks /Run" the previous process may still hold the
// port for a moment, and the scheduled task does not restart the new one
// if it gives up immediately.
func listenRetry(ctx context.Context, addr string, wait time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(wait)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil || time.Now().After(deadline) {
			return ln, err
		}
		log.Printf("%v (retrying)", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func record(c *core.Core, at time.Time, text string) error {
	es, err := parse.Match(text, nil)
	if err != nil {
		return err
	}
	m, err := c.RecordMatch(core.MatchInput{PlayedAt: at, Source: "cli", Entries: es})
	if err != nil {
		return err
	}
	fmt.Printf("recorded #%d [%s]\n", m.ID, m.Mode)
	for _, e := range m.Entries {
		fmt.Printf("  %d位 %-12s %-10s %4d → %4d\n", e.Rank, e.PlayerName, e.CharacterName(), e.DisplayBefore, e.DisplayAfter)
	}
	return nil
}

func rank(c *core.Core, scopeArg string) error {
	scope := core.ScopeOverall
	switch strings.ToLower(scopeArg) {
	case "1v1":
		scope = core.ScopeMode(core.Mode1v1)
	case "ffa":
		scope = core.ScopeMode(core.ModeFFA)
	case "team":
		scope = core.ScopeMode(core.ModeTeam)
	}
	lb, err := c.Leaderboard(scope)
	if err != nil {
		return err
	}
	for i, r := range lb {
		fmt.Printf("%2d. %-14s %4d  %3d戦 %3d勝 %3.0f%%  (μ=%.2f σ=%.2f)\n", i+1, r.Player.Name, r.Display, r.Games, r.Wins, r.WinRate()*100, r.Rating.Mu, r.Rating.Sigma)
	}
	return nil
}

func stats(c *core.Core, name string) error {
	st, err := c.Stats(name)
	if err != nil {
		return err
	}
	fmt.Printf("%s  rating %d (rank %d)  %d勝%d敗  streak %d (best %d)  avg place %.2f\n",
		st.Player.Name, st.Overall.Display, st.Rank, st.Overall.Wins, st.Overall.Games-st.Overall.Wins, st.CurrentStreak, st.BestStreak, st.AvgPlacement)
	for _, m := range st.Modes {
		fmt.Printf("  %-5s %4d  %d/%d\n", m.Mode, m.Display, m.Wins, m.Games)
	}
	for _, ch := range st.Characters {
		fmt.Printf("  %-14s %4d  %d/%d (%.0f%%)\n", ch.Name, ch.Display, ch.Wins, ch.Games, ch.WinRate()*100)
	}
	for _, h := range st.HeadToHead {
		fmt.Printf("  vs %-12s %d/%d\n", h.Opponent.Name, h.Wins, h.Games)
	}
	return nil
}

func history(c *core.Core, args []string) error {
	n := 10
	if len(args) > 0 {
		n, _ = strconv.Atoi(args[0])
	}
	ms, err := c.Matches(n, 0)
	if err != nil {
		return err
	}
	for _, m := range ms {
		fmt.Printf("#%d %s [%s]", m.ID, m.PlayedAt.Local().Format("2006-01-02 15:04"), m.Mode)
		if !m.Rated {
			fmt.Print(" (CPU戦・レート対象外)")
		}
		for _, e := range m.Entries {
			fmt.Printf("  %d:%s", e.Rank, e.PlayerName)
			if e.Character != "" {
				fmt.Printf("(%s)", e.CharacterName())
			}
		}
		fmt.Println()
	}
	return nil
}

func balanceCmd(c *core.Core, args []string) error {
	uneven := false
	var rest []string
	for _, a := range args {
		if a == "uneven" || a == "-uneven" || a == "--uneven" {
			uneven = true
		} else {
			rest = append(rest, a)
		}
	}
	args = rest
	if len(args) < 3 {
		return errors.New("usage: balance <teams 2-4> <name> <name> ... [uneven]")
	}
	k, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	srv, err := httpapi.New(c, httpapi.Options{})
	if err != nil {
		return err
	}
	props, err := srv.Balance(args[1:], k, uneven)
	if err != nil {
		return err
	}
	for i, p := range props {
		fmt.Printf("proposal %d (spread %.1f)\n", i+1, p.Spread)
		for t, team := range p.Teams {
			var names []string
			for _, m := range team {
				names = append(names, fmt.Sprintf("%s(%d)", m.Name, m.Rating.Display()))
			}
			fmt.Printf("  team %d (%d)  %3.0f%%  %s\n", t+1, len(team), p.WinProb[t]*100, strings.Join(names, ", "))
		}
	}
	return nil
}

func deleteCmd(c *core.Core, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: delete <match-id>")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return err
	}
	return c.DeleteMatch(id)
}

func fixCmd(c *core.Core, args []string) error {
	if len(args) < 3 {
		return errors.New("usage: fix <match-id> <name|P<port>> <character>")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return err
	}
	// P4 names the entry on port 4: several CPUs share the name "CPU"
	if len(args[1]) >= 2 && (args[1][0] == 'P' || args[1][0] == 'p') {
		if port, err := strconv.Atoi(args[1][1:]); err == nil {
			return c.UpdateEntryCharacterByPort(id, port, strings.Join(args[2:], " "))
		}
	}
	return c.UpdateEntryCharacter(id, args[1], strings.Join(args[2:], " "))
}

func visionCmd(cfg config.Config, c *core.Core, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: vision <devices|snapshot|regions|teach|test|watch>")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("vision "+sub, flag.ExitOnError)
	imagePath := fs.String("image", "", "screenshot file (PNG/JPEG)")
	out := fs.String("out", "", "output file or directory")
	players := fs.Int("players", 2, "number of players on the results screen")
	mode := fs.String("mode", "", `"" for 1on1 / free-for-all, "team" for the team-battle results screen`)
	chars := fs.String("chars", "", "comma-separated characters per column (P1,P2,...)")
	ranks := fs.String("ranks", "", "comma-separated placements per column, e.g. 1,2")
	names := fs.String("names", "", "comma-separated player names per column (the name tags)")
	scratch := fs.Bool("scratch", false, "simulate: the configured database is a scratch copy (it gets recorded into)")
	scale := fs.Int("scale", 0, "regions: also write up_*.png crops enlarged by this factor (what the OCR engine sees)")
	withOCR := fs.Bool("ocr", false, "test: also run the OCR engine on each column's name tag and caption and print what it reads")
	winner := fs.Int("winner", 0, "regions: column (1-based) of the 1st-place panel, whose caption/tag regions are shifted down")
	page := fs.String("page", vision.PageResults, "teach: which page of the results screen the image shows: results, detail (落とした数...) or ready (READY FOR THE NEXT BATTLE); select: the character select screen's name boxes")
	from := fs.String("from", "", "relabel: the current label, e.g. results:8")
	to := fs.String("to", "", "relabel: the new label, e.g. detail:8")
	since := fs.String("since", "", "relabel: only templates learned at or after this time (RFC3339)")
	kind := fs.String("kind", "", "relabel: template kind to relabel (default: the screen and band kinds); \"name\" fixes a name tag learned under the wrong player")
	fs.Parse(rest)

	switch sub {
	case "devices":
		fmt.Print(vision.ListDevices(cfg.Vision))
		return nil
	case "snapshot":
		path := *out
		if path == "" {
			path = filepath.Join(cfg.Server.DataDir, "snapshot.png")
		}
		// Prefer the running server's current frame: the device stays open, so
		// there is no re-handshake (capture boards show their logo for a second
		// or two after being opened).
		cl, base := localClient(cfg)
		if resp, err := cl.Get(base + "/api/vision/snapshot"); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				f, err := os.Create(path)
				if err != nil {
					return err
				}
				_, err = io.Copy(f, resp.Body)
				f.Close()
				if err != nil {
					return err
				}
				fmt.Println("saved", path, "(from the running watcher)")
				if img, err := vision.OpenFiles(path).Next(); err == nil {
					b := img.Bounds()
					fmt.Printf("frame size %dx%d (config: %dx%d; restart the task after changing width/height)\n", b.Dx(), b.Dy(), cfg.Vision.Width, cfg.Vision.Height)
				}
				return nil
			}
		}
		src, err := vision.OpenFFmpeg(cfg.Vision)
		if err != nil {
			return err
		}
		defer src.Close()
		// skip the first seconds: the board's logo / the signal handshake
		var img image.Image
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) || img == nil {
			img, err = src.Next()
			if err != nil {
				return err
			}
		}
		if err := vision.SavePNG(path, img); err != nil {
			return err
		}
		fmt.Println("saved", path)
		return nil
	case "regions":
		if *imagePath == "" {
			return errors.New("-image is required")
		}
		img, err := vision.OpenFiles(*imagePath).Next()
		if err != nil {
			return err
		}
		dir := *out
		if dir == "" {
			dir = filepath.Join(cfg.Server.DataDir, "regions")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		layout, ok := cfg.Vision.Layout(*players, *mode)
		if !ok {
			return fmt.Errorf("no layout for %d players (mode %q)", *players, *mode)
		}
		img = vision.Normalize(img)
		b := img.Bounds()
		save := func(name string, r config.Region) error {
			crop := vision.Crop(img, vision.Rect(b, r))
			if *scale > 1 {
				up := ocr.Upscale(crop, *scale)
				if err := vision.SavePNG(filepath.Join(dir, "up_"+name+".png"), up); err != nil {
					return err
				}
				for _, thr := range []uint8{140, 180} {
					if err := vision.SavePNG(filepath.Join(dir, fmt.Sprintf("bw%d_%s.png", thr, name)), ocr.Binarize(up, thr)); err != nil {
						return err
					}
					if iso, ok := ocr.IsolateBright(up, thr, 12); ok {
						if err := vision.SavePNG(filepath.Join(dir, fmt.Sprintf("iso%d_%s.png", thr, name)), iso); err != nil {
							return err
						}
					}
				}
				if strings.Contains(name, "rank") {
					if m, ok := ocr.NumeralMask(crop); ok {
						if err := vision.SavePNG(filepath.Join(dir, "num_"+name+".png"), ocr.Upscale(m, *scale)); err != nil {
							return err
						}
					}
				}
			}
			return vision.SavePNG(filepath.Join(dir, name+".png"), crop)
		}
		if err := save("screen", layout.Screen); err != nil {
			return err
		}
		for i, s := range layout.Slots {
			won := *winner == i+1
			charR, nameR, rankR := vision.SlotRegions(img, layout, i, won)
			if err := save(fmt.Sprintf("p%d_char", s.Port), charR); err != nil {
				return err
			}
			if err := save(fmt.Sprintf("p%d_rank", s.Port), rankR); err != nil {
				return err
			}
			if err := save(fmt.Sprintf("p%d_name", s.Port), nameR); err != nil {
				return err
			}
		}
		fmt.Println("wrote crops to", dir)
		return nil
	case "teach":
		if *imagePath == "" {
			return errors.New("-image is required")
		}
		img, err := vision.OpenFiles(*imagePath).Next()
		if err != nil {
			return err
		}
		img = vision.Normalize(img)
		if err := vision.TeachPage(c, cfg.Vision, img, *players, *mode, *page, splitCSV(*chars), splitCSV(*ranks), splitCSV(*names)); err != nil {
			return err
		}
		fmt.Println("learned templates from", *imagePath, "(page", *page+")")
		return nil
	case "forget":
		// undo a teach: delete every template learned at or after -since
		t, err := time.Parse(time.RFC3339, *since)
		if err != nil {
			return errors.New("usage: vision forget -since RFC3339")
		}
		n, err := c.ForgetTemplates(t)
		if err != nil {
			return err
		}
		fmt.Printf("forgot %d templates learned since %s\n", n, t.Format(time.RFC3339))
		return nil
	case "drop":
		// delete single templates by id (one learned under the wrong label;
		// restart the server afterwards, it keeps its own copy)
		if len(fs.Args()) == 0 {
			return errors.New("usage: vision drop <template-id> [<template-id> ...]")
		}
		for _, a := range fs.Args() {
			id, err := strconv.ParseInt(a, 10, 64)
			if err != nil {
				return fmt.Errorf("not a template id: %q", a)
			}
			if err := c.DeleteTemplate(id); err != nil {
				return err
			}
			fmt.Println("dropped template", id)
		}
		return nil
	case "texts":
		// the select screen's name-box texts. With frames: each box's text
		// hash and whose learned texts are nearest (no OCR). Without: the
		// texts learned under two people, which name nobody until the wrong
		// ones are dropped (`vision drop`), and the rows stored twice,
		// which are removed.
		if len(fs.Args()) > 0 {
			for _, f := range fs.Args() {
				img, err := vision.OpenFiles(f).Next()
				if err != nil {
					return err
				}
				lines, err := vision.DescribeTexts(c, vision.Normalize(img))
				if err != nil {
					return err
				}
				fmt.Printf("%s: %d name boxes\n", f, len(lines))
				for _, l := range lines {
					fmt.Println("  " + l)
				}
			}
			return nil
		}
		n, err := c.DedupeTemplates()
		if err != nil {
			return err
		}
		if n > 0 {
			fmt.Printf("removed %d templates stored twice (same kind, label and hash)\n", n)
		}
		groups, err := vision.TextConflicts(c)
		if err != nil {
			return err
		}
		if len(groups) == 0 {
			fmt.Println("no select-box text is learned under two people")
			return nil
		}
		for i, g := range groups {
			fmt.Printf("text %d, learned under more than one person:\n", i+1)
			for _, t := range g {
				fmt.Printf("  template %-5d %016x  %s\n", t.ID, t.Hash, t.Label)
			}
		}
		fmt.Println("drop the wrong ones with `vision drop <id> ...`, then restart the server")
		return nil
	case "relabel":
		// fix a page taught under the wrong label (screen and band templates)
		if *from == "" || *to == "" {
			return errors.New("usage: vision relabel -from results:8 -to detail:8 [-since RFC3339]")
		}
		var t time.Time
		if *since != "" {
			var err error
			if t, err = time.Parse(time.RFC3339, *since); err != nil {
				return err
			}
		}
		kinds := []string{vision.KindScreen, vision.KindBand}
		if *kind != "" {
			kinds = []string{*kind}
		}
		n, err := c.RelabelTemplates(kinds, *from, *to, t)
		if err != nil {
			return err
		}
		fmt.Printf("relabelled %d templates %s -> %s\n", n, *from, *to)
		return nil
	case "test":
		if *imagePath == "" {
			return errors.New("-image is required")
		}
		det, err := vision.NewDetector(cfg.Vision, c)
		if err != nil {
			return err
		}
		img, err := vision.OpenFiles(*imagePath).Next()
		if err != nil {
			return err
		}
		if a, ok := vision.ActiveArea(img); ok && a != img.Bounds() {
			fmt.Printf("picture inside a border: %v of %v\n", a, img.Bounds())
		}
		img = vision.Normalize(img)
		r, ok := det.Detect(img)
		if !ok {
			fmt.Printf("not a results screen (needs panel dist <= %d and band dist <= %d), image %dx%d\n", cfg.Vision.ScreenThreshold, cfg.Vision.BandThreshold, img.Bounds().Dx(), img.Bounds().Dy())
			for _, m := range det.ScreenMatches(img) {
				if m.Best == "" {
					fmt.Printf("  %-16s no screen template learned yet\n", m.Want)
				} else {
					fmt.Printf("  %-16s panel: nearest %-14s dist %2d   band: nearest %-14s dist %2d\n", m.Want, m.Best, m.Dist, m.BandBest, m.BandDist)
				}
			}
			fmt.Println("if this is a results screen: smashrate vision teach -image <this file> -players N")
			return nil
		}
		kind := "1on1 / free-for-all"
		if r.Team {
			kind = "team battle"
		}
		fmt.Printf("results screen, %d players (%s), page %s, image %dx%d\n", r.Players, kind, r.Page, img.Bounds().Dx(), img.Bounds().Dy())
		for _, s := range r.Slots {
			fmt.Printf("  P%d  name=%-12q (dist %2d)  char=%-16q (dist %2d)  rank=%d%s (dist %2d, glyph %016x)  caption at %.3f\n", s.Port, s.Name, s.NameDist, s.Char, s.CharDist, s.Rank, map[bool]string{true: " (inferred)"}[s.Inferred], s.RankDist, s.RankHash, s.CaptionTop)
		}
		if *withOCR {
			eng, err := ocr.New(cfg.Vision.OCR)
			if err != nil {
				return err
			}
			if eng == nil {
				return errors.New("ocr is disabled in config (vision.ocr.engine)")
			}
			b := img.Bounds()
			for i, slot := range r.Slots {
				_ = i
				var names, caps []string
				for _, v := range ocr.Variants(vision.Crop(img, vision.Rect(b, slot.NameRegion))) {
					t, _ := eng.Recognize(v)
					names = append(names, fmt.Sprintf("%q", ocr.NormalizeName(t)))
				}
				for _, v := range ocr.Variants(vision.Crop(img, vision.Rect(b, slot.CharRegion))) {
					t, _ := recognizeCaption(eng, v)
					key, _ := ocr.MatchCharacter(t)
					caps = append(caps, fmt.Sprintf("%q→%s", ocr.NormalizeJoined(t), key))
				}
				verdict := "new player"
				if ocr.IsPlaceholder(strings.Trim(names[0], `"`)) {
					verdict = "placeholder/CPU"
				}
				fmt.Printf("  P%d  OCR name: %s (%s)   caption: %s\n", slot.Port, strings.Join(names, " / "), verdict, strings.Join(caps, " / "))
			}
		}
		return nil
	case "ocr":
		if *imagePath == "" {
			return errors.New("-image is required")
		}
		eng, err := ocr.New(cfg.Vision.OCR)
		if err != nil {
			return err
		}
		if eng == nil {
			return errors.New("ocr is disabled in config (vision.ocr.engine)")
		}
		img, err := vision.OpenFiles(*imagePath).Next()
		if err != nil {
			return err
		}
		text, err := eng.Recognize(img)
		if err != nil {
			return err
		}
		fmt.Printf("engine: %s\nraw: %q\nname: %q\n", eng.Name(), text, ocr.NormalizeName(text))
		return nil
	case "replay":
		// replay every saved appearance (or the ones named) through the
		// detector and say what would have been recorded
		dirs := fs.Args()
		if len(dirs) == 0 {
			dirs, _ = filepath.Glob(filepath.Join(cfg.Server.DataDir, "bursts", "*"))
		}
		det, err := vision.NewDetector(cfg.Vision, c)
		if err != nil {
			return err
		}
		for _, dir := range dirs {
			res, err := vision.Replay(det, dir)
			if err != nil {
				fmt.Printf("%s: %v\n", dir, err)
				continue
			}
			fmt.Printf("%s: %d frames\n", filepath.Base(dir), res.Frames)
			for k, n := range res.Readings {
				fmt.Printf("  %3d  %s\n", n, k)
			}
			if res.Best != nil {
				fmt.Printf("  -> would record: %d players", res.Best.Players)
				for _, s := range res.Best.Slots {
					fmt.Printf("  P%d %s/%s/%d", s.Port, s.Name, s.Char, s.Rank)
				}
				fmt.Println()
			}
		}
		return nil
	case "roster":
		// what the character select screen in these frames says (OCR, and
		// it learns the boxes like the watcher does)
		var frames []image.Image
		for _, f := range fs.Args() {
			img, err := vision.OpenFiles(f).Next()
			if err != nil {
				return err
			}
			frames = append(frames, vision.Normalize(img))
		}
		w, err := vision.NewWatcher(cfg.Vision, c, cfg.Server.DataDir, nil)
		if err != nil {
			return err
		}
		for _, e := range w.ReadRoster(frames) {
			fmt.Printf("%dP name=%q cpu=%v char=%q\n", e.Port, e.Name, e.CPU, e.Char)
		}
		return nil
	case "simulate":
		// feed saved frames named <yyyymmdd-hhmmss[.mmm]>.jpg (data/ring) to a
		// watcher at their own times: what would have been recorded. It
		// records into the configured database: point -config at a copy
		// whose database AND data_dir are scratch ones, and say -scratch.
		if !*scratch {
			return fmt.Errorf("simulate records into %s: use a -config whose database is a scratch copy, then add -scratch", cfg.Server.Database)
		}
		files, _ := filepath.Glob(filepath.Join(fs.Arg(0), "*.jpg"))
		sort.Strings(files)
		w, err := vision.NewWatcher(cfg.Vision, c, cfg.Server.DataDir, nil)
		if err != nil {
			return err
		}
		var at time.Time
		w.SetClock(func() time.Time { return at })
		for _, f := range files {
			base := strings.TrimSuffix(filepath.Base(f), ".jpg")
			t, err := time.ParseInLocation("20060102-150405", base[:min(15, len(base))], time.Local)
			if err != nil {
				continue
			}
			img, err := vision.OpenFiles(f).Next()
			if err != nil {
				return err
			}
			at = t
			w.Process(img)
		}
		at = at.Add(time.Minute)
		w.Flush()
		w.Drain()
		return nil
	case "watch":
		w, err := vision.NewWatcher(cfg.Vision, c, cfg.Server.DataDir, nil)
		if err != nil {
			return err
		}
		src, err := vision.OpenFFmpeg(cfg.Vision)
		if err != nil {
			return err
		}
		defer src.Close()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return w.Run(ctx, src)
	}
	return fmt.Errorf("unknown vision command %q", sub)
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// recognizeCaption reads a fighter caption with the English OCR model when
// the engine supports languages, as the watcher does.
func recognizeCaption(eng ocr.Engine, img image.Image) (string, error) {
	if le, ok := eng.(ocr.LangEngine); ok {
		return le.RecognizeLang(img, "en")
	}
	return eng.Recognize(img)
}
