// Package httpapi serves the web UI and the JSON API.
package httpapi

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	"image/png"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aTeNa0001/smashrate/internal/balance"
	"github.com/aTeNa0001/smashrate/internal/characters"
	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
	"github.com/aTeNa0001/smashrate/internal/rating"
	"github.com/aTeNa0001/smashrate/internal/vision"
)

//go:embed templates/*.html
var templateFS embed.FS

// Server is the HTTP layer.
type Server struct {
	core    *core.Core
	tpl     *template.Template
	mux     *http.ServeMux
	auth    *auth
	vision  Vision
	version string
	dataDir string
}

// Options configures the server.
type Options struct {
	Auth config.AuthConfig
	// Vision is the capture watcher (nil when capture is disabled).
	Vision Vision
	// Version is shown on the status page.
	Version string
	// DataDir is where the watcher keeps evidence images; "" disables them.
	DataDir string
}

// Vision is what the web UI needs from the capture watcher.
type Vision interface {
	LastFrame() image.Image
	Status() vision.Status
	Events() []vision.Event
	PendingCrops() []vision.PendingCrop
	CropPath(id string) (string, bool)
	Learn(id, label string) error
	Discard(id string)
	TeachScreen(players int, mode string) error
	// Reload re-reads the learned templates; the web UI calls it after a
	// player is renamed or merged, which relabels their name-tag templates
	// in the database but not in the running detector.
	Reload() error
}

// New builds the handler.
func New(c *core.Core, opt Options) (*Server, error) {
	funcs := template.FuncMap{
		"pct": func(f float64) string { return fmt.Sprintf("%.0f%%", f*100) },
		"f1":  func(f float64) string { return fmt.Sprintf("%.1f", f) },
		"date": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Local().Format("01/02 15:04")
		},
		"modeName":  modeName,
		"hasPrefix": strings.HasPrefix,
		"inc":       func(i int) int { return i + 1 },
		"mul":       func(a, b int) int { return a * b },
		"sub":       func(a, b int) int { return a - b },
		// the edit form has 8 fixed rows; rows past the entries are blank
		"entryAt": func(entries []core.Entry, i int) *core.Entry {
			if i < 0 || i >= len(entries) {
				return nil
			}
			return &entries[i]
		},
		"div": func(a, b int) float64 {
			if b == 0 {
				return 0
			}
			return float64(a) / float64(b)
		},
		"delta": func(e core.Entry) string {
			d := e.DisplayAfter - e.DisplayBefore
			if e.DisplayAfter == 0 && e.DisplayBefore == 0 {
				return ""
			}
			if d >= 0 {
				return fmt.Sprintf("+%d", d)
			}
			return strconv.Itoa(d)
		},
		"byRank": byRank,
		// arguments for a sub-template: dict "Key" value "Key2" value2
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[fmt.Sprint(kv[i])] = kv[i+1]
			}
			return m
		},
		"seq": func(n int) []int {
			s := make([]int, n)
			for i := range s {
				s[i] = i + 1
			}
			return s
		},
		"json": func(v any) template.JS {
			b, _ := json.Marshal(v)
			return template.JS(b)
		},
	}
	tpl, err := template.New("").Funcs(funcs).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s := &Server{core: c, tpl: tpl, mux: http.NewServeMux(), auth: newAuth(opt.Auth), vision: opt.Vision, version: opt.Version, dataDir: opt.DataDir}
	s.routes()
	return s, nil
}

func (s *Server) statusPage(w http.ResponseWriter, r *http.Request) {
	players, _ := s.core.Players()
	ms, _ := s.core.Matches(1, 0)
	var last *core.Match
	if len(ms) > 0 {
		last = &ms[0]
	}
	data := map[string]any{"HasWatcher": s.vision != nil, "Players": len(players), "LastMatch": last, "Version": s.version,
		"Done": r.URL.Query().Get("done"), "Error": r.URL.Query().Get("error")}
	if s.vision != nil {
		data["Status"] = s.vision.Status()
		data["Events"] = s.vision.Events()
		data["Pending"] = s.vision.PendingCrops()
	}
	s.render(w, r, "status", data)
}

func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"version": s.version, "vision": nil}
	if s.vision != nil {
		out["vision"] = s.vision.Status()
		out["events"] = s.vision.Events()
		out["pending"] = s.vision.PendingCrops()
	}
	players, _ := s.core.Players()
	out["players"] = len(players)
	writeJSON(w, 200, out)
}

// ---------- learning unknown crops from the web ----------

func (s *Server) learnPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Characters": characters.All, "Error": r.URL.Query().Get("error"), "Done": r.URL.Query().Get("done")}
	if s.vision != nil {
		data["Pending"] = s.vision.PendingCrops()
	}
	players, _ := s.core.Players()
	data["Players"] = players
	s.render(w, r, "learn", data)
}

func (s *Server) learnSubmit(w http.ResponseWriter, r *http.Request) {
	if s.vision == nil {
		http.Error(w, "capture is disabled", 400)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	id := r.FormValue("id")
	if r.FormValue("action") == "discard" {
		s.vision.Discard(id)
		http.Redirect(w, r, "/learn?done="+url.QueryEscape(id+" を破棄"), http.StatusSeeOther)
		return
	}
	label := strings.TrimSpace(r.FormValue("label"))
	if err := s.vision.Learn(id, label); err != nil {
		http.Redirect(w, r, "/learn?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/learn?done="+url.QueryEscape(id+" → "+label), http.StatusSeeOther)
}

// learnScreen is the status page's "the picture on screen now is a results
// screen for N players" button.
func (s *Server) learnScreen(w http.ResponseWriter, r *http.Request) {
	if s.vision == nil {
		http.Error(w, "capture is disabled", 400)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	players, err := strconv.Atoi(r.FormValue("players"))
	if err != nil || players < 2 || players > 8 {
		http.Redirect(w, r, "/status?error="+url.QueryEscape("人数は 2〜8"), http.StatusSeeOther)
		return
	}
	mode := ""
	if r.FormValue("team") != "" {
		mode = "team"
	}
	if err := s.vision.TeachScreen(players, mode); err != nil {
		http.Redirect(w, r, "/status?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/status?done="+url.QueryEscape(fmt.Sprintf("%d 人のリザルト画面として学習した", players)), http.StatusSeeOther)
}

func (s *Server) cropImage(w http.ResponseWriter, r *http.Request) {
	if s.vision == nil {
		http.NotFound(w, r)
		return
	}
	path, ok := s.vision.CropPath(strings.TrimSuffix(r.PathValue("id"), ".png"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, path)
}

// ---------- player administration ----------

func (s *Server) playersPage(w http.ResponseWriter, r *http.Request) {
	players, _ := s.core.Players()
	lb, _ := s.core.Leaderboard(core.ScopeOverall)
	games := map[int64]int{}
	for _, row := range lb {
		games[row.Player.ID] = row.Games
	}
	s.render(w, r, "players", map[string]any{"Players": players, "Games": games, "Error": r.URL.Query().Get("error"), "Done": r.URL.Query().Get("done")})
}

func (s *Server) playersSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var err error
	var done string
	switch r.FormValue("action") {
	case "rename":
		err = s.core.RenamePlayer(r.FormValue("from"), r.FormValue("to"))
		done = r.FormValue("from") + " → " + r.FormValue("to") + " に変更"
	case "merge":
		err = s.core.MergePlayers(r.FormValue("from"), r.FormValue("to"))
		done = r.FormValue("from") + " を " + r.FormValue("to") + " に統合して再計算"
	default:
		err = fmt.Errorf("unknown action")
	}
	if err != nil {
		http.Redirect(w, r, "/players?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	if s.vision != nil {
		// otherwise the next results screen would recreate the misread name
		_ = s.vision.Reload()
	}
	http.Redirect(w, r, "/players?done="+url.QueryEscape(done), http.StatusSeeOther)
}

func (s *Server) apiSnapshot(w http.ResponseWriter, r *http.Request) {
	if s.vision == nil {
		writeErr(w, 404, fmt.Errorf("capture watcher is not running (vision.enabled = false)"))
		return
	}
	img := s.vision.LastFrame()
	if img == nil {
		writeErr(w, 503, fmt.Errorf("no frame received yet"))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	png.Encode(w, img)
}

func modeName(m string) string {
	switch m {
	case core.Mode1v1:
		return "1on1"
	case core.ModeFFA:
		return "乱闘"
	case core.ModeTeam:
		return "チーム"
	}
	return m
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.requireLogin(w, r) {
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /login", s.loginForm)
	s.mux.HandleFunc("POST /login", s.loginSubmit)
	s.mux.HandleFunc("POST /logout", s.logout)
	s.mux.HandleFunc("GET /{$}", s.index)
	s.mux.HandleFunc("GET /players/{name}", s.player)
	s.mux.HandleFunc("GET /matches", s.matches)
	s.mux.HandleFunc("GET /record", s.recordForm)
	s.mux.HandleFunc("POST /record", s.recordSubmit)
	s.mux.HandleFunc("POST /matches/{id}/delete", s.deleteMatch)
	s.mux.HandleFunc("GET /matches/{id}/edit", s.editForm)
	s.mux.HandleFunc("GET /matches/{id}/evidence.jpg", s.evidence(""))
	s.mux.HandleFunc("GET /matches/{id}/evidence-thumb.jpg", s.evidence("_thumb"))
	s.mux.HandleFunc("POST /matches/{id}/edit", s.editSubmit)
	s.mux.HandleFunc("GET /balance", s.balanceForm)
	s.mux.HandleFunc("POST /balance", s.balanceSubmit)

	s.mux.HandleFunc("GET /api/leaderboard", s.apiLeaderboard)
	s.mux.HandleFunc("GET /api/players/{name}", s.apiPlayer)
	s.mux.HandleFunc("GET /api/matches", s.apiMatches)
	s.mux.HandleFunc("POST /api/matches", s.apiRecord)
	s.mux.HandleFunc("DELETE /api/matches/{id}", s.apiDelete)
	s.mux.HandleFunc("PUT /api/matches/{id}", s.apiUpdate)
	s.mux.HandleFunc("POST /api/balance", s.apiBalance)
	s.mux.HandleFunc("GET /api/characters", s.apiCharacters)
	s.mux.HandleFunc("GET /api/vision/snapshot", s.apiSnapshot)
	s.mux.HandleFunc("GET /status", s.statusPage)
	s.mux.HandleFunc("GET /api/status", s.apiStatus)
	s.mux.HandleFunc("GET /learn", s.learnPage)
	s.mux.HandleFunc("POST /learn", s.learnSubmit)
	s.mux.HandleFunc("POST /learn/screen", s.learnScreen)
	s.mux.HandleFunc("GET /api/vision/pending/{id}", s.cropImage)
	s.mux.HandleFunc("GET /players", s.playersPage)
	s.mux.HandleFunc("POST /players", s.playersSubmit)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["Page"] = name
	data["AuthEnabled"] = s.auth.enabled()
	data["LoggedIn"] = s.auth.enabled() && s.auth.loggedIn(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tpl.ExecuteTemplate(w, name+".html", data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// ---------- pages ----------

// scopeOption is one entry of the ranking selector.
type scopeOption struct {
	Scope string
	Label string
	Char  bool // a per-character rating (shown in its own row)
}

func (s *Server) scopeOptions() []scopeOption {
	opts := []scopeOption{
		{core.ScopeEveryChar, "キャラ別", false},
		{core.ScopeOverall, "総合", false},
		{core.ScopeMode(core.Mode1v1), "1on1", false},
		{core.ScopeMode(core.ModeFFA), "乱闘", false},
		{core.ScopeMode(core.ModeTeam), "チーム", false},
	}
	usage, _ := s.core.CharacterUsage()
	for _, u := range usage {
		opts = append(opts, scopeOption{core.ScopeChar(u.Key), u.Name, true})
	}
	return opts
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		// each player's rating with each fighter they play (asked for on
		// 2026-11-27); 総合 and the modes are a click away
		scope = core.ScopeEveryChar
	}
	lb, err := s.core.Leaderboard(scope)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	recent, _ := s.core.Matches(10, 0)
	usage, _ := s.core.CharacterUsage()
	// first-run guidance and pending labels
	needTeach, pending := false, 0
	if s.vision != nil {
		needTeach = s.vision.Status().ScreenTemplates() == 0
		pending = len(s.vision.PendingCrops())
	}
	label := scope
	opts := s.scopeOptions()
	for _, o := range opts {
		if o.Scope == scope {
			label = o.Label
		}
	}
	// the sidebar: who played most lately (asked for on 2026-11-28)
	day, _ := s.core.PlayCounts(time.Now().Add(-24*time.Hour), 10)
	week, _ := s.core.PlayCounts(time.Now().Add(-7*24*time.Hour), 10)
	s.render(w, r, "index", map[string]any{"Leaderboard": lb, "Recent": recent, "Usage": usage, "Scope": scope, "ScopeLabel": label, "Scopes": opts, "NeedTeach": needTeach, "PendingCount": pending, "PlayedDay": day, "PlayedWeek": week})
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	m, err := s.core.MatchByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	players, _ := s.core.Players()
	s.render(w, r, "edit", map[string]any{"M": m, "Players": players, "Characters": characters.All, "Error": r.URL.Query().Get("error")})
}

func (s *Server) editSubmit(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	in := core.MatchInput{Note: r.FormValue("note"), Entries: entriesFromForm(r)}
	if err := s.core.UpdateMatch(id, in); err != nil {
		http.Redirect(w, r, fmt.Sprintf("/matches/%d/edit?error=%s", id, url.QueryEscape(err.Error())), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/matches#m%d", id), http.StatusSeeOther)
}

// entriesFromForm reads the 8-row participant table shared by /record and /edit.
func entriesFromForm(r *http.Request) []core.EntryInput {
	var out []core.EntryInput
	for i := 1; i <= 8; i++ {
		name := strings.TrimSpace(r.FormValue(fmt.Sprintf("p%d_name", i)))
		if name == "" {
			continue
		}
		team, _ := strconv.Atoi(r.FormValue(fmt.Sprintf("p%d_team", i)))
		rank, _ := strconv.Atoi(r.FormValue(fmt.Sprintf("p%d_rank", i)))
		port, _ := strconv.Atoi(r.FormValue(fmt.Sprintf("p%d_port", i)))
		out = append(out, core.EntryInput{Player: name, Character: r.FormValue(fmt.Sprintf("p%d_char", i)), Team: team, Rank: rank, Port: port})
	}
	return out
}

func (s *Server) player(w http.ResponseWriter, r *http.Request) {
	st, err := s.core.Stats(r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, "player", map[string]any{"S": st})
}

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 0 {
		page = 0
	}
	ms, err := s.core.Matches(50, page*50)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	// "Page" is taken by render (the nav highlight), hence PageNo
	s.render(w, r, "matches", map[string]any{"Matches": ms, "PageNo": page, "Next": page + 1, "Prev": page - 1})
}

func (s *Server) recordForm(w http.ResponseWriter, r *http.Request) {
	players, _ := s.core.Players()
	s.render(w, r, "record", map[string]any{"Players": players, "Characters": characters.All, "Error": r.URL.Query().Get("error")})
}

func (s *Server) recordSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	in := core.MatchInput{Source: "web", Note: r.FormValue("note"), Entries: entriesFromForm(r)}
	m, err := s.core.RecordMatch(in)
	if err != nil {
		http.Redirect(w, r, "/record?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/matches#m%d", m.ID), http.StatusSeeOther)
}

func (s *Server) deleteMatch(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.core.DeleteMatch(id); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	http.Redirect(w, r, "/matches", http.StatusSeeOther)
}

func (s *Server) balanceForm(w http.ResponseWriter, r *http.Request) {
	players, _ := s.core.Players()
	s.render(w, r, "balance", map[string]any{"Players": players, "Teams": 2})
}

func (s *Server) balanceSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	k, _ := strconv.Atoi(r.FormValue("teams"))
	uneven := r.FormValue("uneven") != ""
	names := r.Form["members"]
	names = append(names, strings.FieldsFunc(r.FormValue("extra"), func(c rune) bool { return c == ',' || c == '\n' || c == ' ' || c == '　' })...)
	props, err := s.Balance(names, k, uneven)
	players, _ := s.core.Players()
	data := map[string]any{"Players": players, "Teams": k, "Uneven": uneven, "Selected": names, "Proposals": props}
	if err != nil {
		data["Error"] = err.Error()
	}
	s.render(w, r, "balance", data)
}

// Balance resolves names to ratings and proposes team splits. With uneven,
// team sizes may differ freely (Smash allows e.g. 4 vs 2 vs 1).
func (s *Server) Balance(names []string, k int, uneven bool) ([]balance.Proposal, error) {
	var members []balance.Member
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[strings.ToLower(n)] {
			continue
		}
		seen[strings.ToLower(n)] = true
		// Unknown names take the prior rating; balancing never creates players.
		m := balance.Member{Name: n, Rating: rating.NewRating()}
		if p, err := s.core.PlayerByName(n); err == nil {
			m.Name = p.Name
			m.Rating = s.core.PlayerRating(p.ID, core.ScopeOverall).Rating
		}
		members = append(members, m)
	}
	return balance.Propose(members, k, balance.Options{TopN: 3, AllowUneven: uneven})
}

// ---------- JSON API ----------

type apiEntry struct {
	Player    string `json:"player"`
	Character string `json:"character,omitempty"`
	Team      int    `json:"team"`
	Rank      int    `json:"rank"`
	Port      int    `json:"port,omitempty"`
	Stocks    *int   `json:"stocks,omitempty"`
	CPU       bool   `json:"cpu,omitempty"` // a computer fighter (player may be omitted)
}

type apiMatchIn struct {
	PlayedAt string     `json:"played_at,omitempty"`
	Source   string     `json:"source,omitempty"`
	Note     string     `json:"note,omitempty"`
	Entries  []apiEntry `json:"entries"`
}

func (s *Server) apiLeaderboard(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		scope = core.ScopeOverall
	}
	lb, err := s.core.Leaderboard(scope)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	type row struct {
		Name    string  `json:"name"`
		Display int     `json:"rating"`
		Mu      float64 `json:"mu"`
		Sigma   float64 `json:"sigma"`
		Games   int     `json:"games"`
		Wins    int     `json:"wins"`
		WinRate float64 `json:"win_rate"`
	}
	out := make([]row, 0, len(lb))
	for _, x := range lb {
		out = append(out, row{x.Player.Name, x.Display, x.Rating.Mu, x.Rating.Sigma, x.Games, x.Wins, x.WinRate()})
	}
	writeJSON(w, 200, out)
}

func (s *Server) apiPlayer(w http.ResponseWriter, r *http.Request) {
	st, err := s.core.Stats(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"name": st.Player.Name, "rating": st.Overall.Display, "mu": st.Overall.Rating.Mu, "sigma": st.Overall.Rating.Sigma,
		"rank": st.Rank, "games": st.Overall.Games, "wins": st.Overall.Wins, "win_rate": st.Overall.WinRate(),
		"modes": st.Modes, "characters": st.Characters, "head_to_head": st.HeadToHead,
		"current_streak": st.CurrentStreak, "best_streak": st.BestStreak, "avg_placement": st.AvgPlacement,
		"history": st.History,
	})
}

func (s *Server) apiMatches(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	ms, err := s.core.Matches(limit, offset)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, ms)
}

func (s *Server) apiRecord(w http.ResponseWriter, r *http.Request) {
	var in apiMatchIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, err)
		return
	}
	mi := core.MatchInput{Source: in.Source, Note: in.Note}
	if mi.Source == "" {
		mi.Source = "api"
	}
	if in.PlayedAt != "" {
		t, err := time.Parse(time.RFC3339, in.PlayedAt)
		if err != nil {
			writeErr(w, 400, fmt.Errorf("played_at: %w", err))
			return
		}
		mi.PlayedAt = t
	}
	for _, e := range in.Entries {
		mi.Entries = append(mi.Entries, core.EntryInput{Player: e.Player, Character: e.Character, Team: e.Team, Rank: e.Rank, Port: e.Port, Stocks: e.Stocks, CPU: e.CPU})
	}
	m, err := s.core.RecordMatch(mi)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, m)
}

func (s *Server) apiUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in apiMatchIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, err)
		return
	}
	mi := core.MatchInput{Note: in.Note}
	if in.PlayedAt != "" {
		t, err := time.Parse(time.RFC3339, in.PlayedAt)
		if err != nil {
			writeErr(w, 400, fmt.Errorf("played_at: %w", err))
			return
		}
		mi.PlayedAt = t
	}
	for _, e := range in.Entries {
		mi.Entries = append(mi.Entries, core.EntryInput{Player: e.Player, Character: e.Character, Team: e.Team, Rank: e.Rank, Port: e.Port, Stocks: e.Stocks})
	}
	if err := s.core.UpdateMatch(id, mi); err != nil {
		writeErr(w, 400, err)
		return
	}
	m, err := s.core.MatchByID(id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) apiDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.core.DeleteMatch(id); err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) apiBalance(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Members     []string `json:"members"`
		Teams       int      `json:"teams"`
		AllowUneven bool     `json:"allow_uneven"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, err)
		return
	}
	props, err := s.Balance(in.Members, in.Teams, in.AllowUneven)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, props)
}

func (s *Server) apiCharacters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, characters.All)
}

// evidence serves the results screen a match was read from (suffix "" for
// the full frame, "_thumb" for the history page's thumbnail). The file
// name comes from the match row, never from the request, and must stay
// under the data directory.
func (s *Server) evidence(suffix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		m, err := s.core.MatchByID(id)
		if err != nil || m.Evidence == "" || s.dataDir == "" {
			http.NotFound(w, r)
			return
		}
		rel := filepath.FromSlash(m.Evidence)
		if suffix != "" {
			rel = strings.TrimSuffix(rel, ".jpg") + suffix + ".jpg"
		}
		path := filepath.Join(s.dataDir, rel)
		if !strings.HasPrefix(path, filepath.Clean(s.dataDir)+string(filepath.Separator)) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeFile(w, r, path)
	}
}
