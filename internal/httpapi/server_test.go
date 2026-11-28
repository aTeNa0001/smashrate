package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aTeNa0001/smashrate/internal/config"
	"github.com/aTeNa0001/smashrate/internal/core"
)

func newTestServer(t *testing.T) (*Server, *core.Core) {
	t.Helper()
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	s, err := New(c, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func TestAuthGatesWrites(t *testing.T) {
	c, err := core.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := New(c, Options{Auth: config.AuthConfig{Password: "secret", APIToken: "tok", TrustCloudflareAccess: true}})
	if err != nil {
		t.Fatal(err)
	}
	body := func() *strings.Reader {
		return strings.NewReader(`{"entries":[{"player":"A","team":1,"rank":1},{"player":"B","team":2,"rank":2}]}`)
	}

	// reads are open, API writes are 401, form writes redirect to /login
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ログイン") {
		t.Fatalf("index without login: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/matches", body()))
	if rec.Code != 401 {
		t.Fatalf("api write without login: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/record", strings.NewReader("p1_name=A&p1_team=1&p1_rank=1&p2_name=B&p2_team=2&p2_rank=2"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Fatalf("form write without login: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// balancing is a query: allowed without login even though it is a POST
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/balance", strings.NewReader(`{"members":["A","B","C","D"],"teams":2}`)))
	if rec.Code != 200 {
		t.Fatalf("balance without login: %d %s", rec.Code, rec.Body)
	}
	if _, err := c.PlayerByName("A"); err == nil {
		t.Fatal("balancing must not create players")
	}

	// bearer token works
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/matches", body())
	req.Header.Set("Authorization", "Bearer tok")
	s.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("api write with token: %d %s", rec.Code, rec.Body)
	}

	// Cloudflare Access header works when trusted
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("DELETE", "/api/matches/1", nil)
	req.Header.Set("Cf-Access-Authenticated-User-Email", "someone@example.com")
	s.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete via access header: %d %s", rec.Code, rec.Body)
	}

	// wrong password rejected, right password sets a cookie that unlocks writes
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/login", strings.NewReader("password=wrong&next=/record"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.ServeHTTP(rec, req)
	if !strings.Contains(rec.Header().Get("Location"), "error=1") || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("wrong password: %s", rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/login", strings.NewReader("password=secret&next=/record"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if rec.Header().Get("Location") != "/record" || len(cookies) != 1 {
		t.Fatalf("login: %d %s cookies=%d", rec.Code, rec.Header().Get("Location"), len(cookies))
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/matches", body())
	req.AddCookie(cookies[0])
	s.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("api write with cookie: %d %s", rec.Code, rec.Body)
	}

	// open redirect is neutralised
	if safeNext("//evil.example") != "/" || safeNext("https://evil") != "/" || safeNext("/matches") != "/matches" {
		t.Fatal("safeNext")
	}
	for _, n := range []string{`/\evil.example`, "/\t/evil.example", "/\n/evil.example", `/\/evil.example`, "/%5C/x\\y"} {
		if safeNext(n) != "/" {
			t.Fatalf("safeNext(%q) = %q: browsers read it as another host", n, safeNext(n))
		}
	}
	if safeNext("/?scope=char:mario") != "/?scope=char:mario" || safeNext("/players/%E3%81%82") != "/players/%E3%81%82" {
		t.Fatal("safeNext must keep ordinary local paths")
	}
}

func TestAPIRecordAndPages(t *testing.T) {
	s, _ := newTestServer(t)
	body := `{"entries":[{"player":"Taro","character":"マリオ","team":1,"rank":1},{"player":"Hanako","character":"link","team":2,"rank":2}]}`
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/matches", strings.NewReader(body)))
	if rec.Code != 201 {
		t.Fatalf("record: %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/api/leaderboard", nil))
	var lb []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &lb); err != nil || len(lb) != 2 || lb[0]["name"] != "Taro" {
		t.Fatalf("leaderboard: %s", rec.Body)
	}

	for _, path := range []string{"/", "/players/Taro", "/matches", "/record", "/balance", "/status", "/api/status", "/learn", "/players", "/api/players/Hanako", "/api/characters"} {
		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		if strings.HasPrefix(path, "/players/") && !strings.Contains(rec.Body.String(), "マリオ") {
			t.Fatalf("player page should list the character: %s", rec.Body)
		}
	}

	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/players/nobody", nil))
	if rec.Code != 404 {
		t.Fatalf("missing player: %d", rec.Code)
	}
}

func TestAPIBalance(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/balance", strings.NewReader(`{"members":["A","B","C","D"],"teams":2}`)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "WinProb") {
		t.Fatalf("balance: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/balance", strings.NewReader(`{"members":["A","B","C","D","E","F","G"],"teams":3,"allow_uneven":true}`)))
	if rec.Code != 200 {
		t.Fatalf("uneven balance: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/balance", strings.NewReader(`{"members":["A","B","C","D","E"],"teams":5}`)))
	if rec.Code != 400 {
		t.Fatalf("5 teams should be rejected: %d", rec.Code)
	}
}

func TestEditAndScopes(t *testing.T) {
	s, c := newTestServer(t)
	m, err := c.RecordMatch(core.MatchInput{Entries: []core.EntryInput{{Player: "A", Character: "mario", Team: 1, Rank: 1}, {Player: "B", Team: 2, Rank: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/matches/1/edit", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `value="マリオ"`) {
		t.Fatalf("edit form: %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest("POST", "/matches/1/edit", strings.NewReader("p1_name=A&p1_char=&p1_team=1&p1_rank=2&p2_name=B&p2_char=link&p2_team=2&p2_rank=1&note=swapped"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/matches") || strings.Contains(rec.Header().Get("Location"), "error") {
		t.Fatalf("edit submit: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	got, _ := c.MatchByID(m.ID)
	if got.Winners()[0] != "B" || got.Note != "swapped" {
		t.Fatalf("after edit: %+v", got)
	}

	// JSON update
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/matches/1", strings.NewReader(`{"entries":[{"player":"A","team":1,"rank":1},{"player":"B","team":2,"rank":2}]}`)))
	if rec.Code != 200 {
		t.Fatalf("api update: %d %s", rec.Code, rec.Body)
	}

	// ranking scope selector
	for _, scope := range []string{"", "mode:1v1", "char:link", "mode:ffa"} {
		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", "/?scope="+scope, nil))
		if rec.Code != 200 {
			t.Fatalf("scope %q: %d", scope, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/?scope=mode:ffa", nil))
	if strings.Contains(rec.Body.String(), `<td class="n"><b>`) {
		t.Fatal("ffa ranking should be empty")
	}
	// the default ranking is by player and fighter
	if _, err := c.RecordMatch(core.MatchInput{Entries: []core.EntryInput{{Player: "A", Character: "mario", Team: 1, Rank: 1}, {Player: "B", Character: "link", Team: 2, Rank: 2}}}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if b := rec.Body.String(); !strings.Contains(b, "<th>キャラ</th>") || !strings.Contains(b, "<td>マリオ</td>") || !strings.Contains(b, "<td>リンク</td>") {
		t.Fatalf("the default ranking shows no fighters:\n%s", b)
	}
	// the sidebar counts each player's matches of the last day and week
	if b := rec.Body.String(); !strings.Contains(b, "24時間の試合数") || !strings.Contains(b, "1週間の試合数") || !strings.Contains(b, `<a href="/players/A">A</a></td><td class="n nw"><b class="cnt">`) {
		t.Fatalf("no play counts in the sidebar:\n%s", b)
	}
	// read-only pages reload themselves; a form must not lose what was typed
	if !strings.Contains(rec.Body.String(), `id="auto-refresh"`) {
		t.Fatal("the ranking page does not refresh itself")
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/record", nil))
	if strings.Contains(rec.Body.String(), `id="auto-refresh"`) {
		t.Fatal("the record form reloads itself and would lose what was typed")
	}
}

func TestPlayersAdminAndLearnPages(t *testing.T) {
	s, c := newTestServer(t)
	_, _ = c.RecordMatch(core.MatchInput{Entries: []core.EntryInput{{Player: "Hanak0", Team: 1, Rank: 1}, {Player: "B", Team: 2, Rank: 2}}})
	_, _ = c.RecordMatch(core.MatchInput{Entries: []core.EntryInput{{Player: "Hanako", Team: 1, Rank: 1}, {Player: "B", Team: 2, Rank: 2}}})
	post := func(path, form string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	if rec := post("/players", "action=rename&from=Hanak0&to=Hana"); !strings.Contains(rec.Header().Get("Location"), "done=") {
		t.Fatalf("rename: %s", rec.Header().Get("Location"))
	}
	if rec := post("/players", "action=merge&from=Hana&to=Hanako"); !strings.Contains(rec.Header().Get("Location"), "done=") {
		t.Fatalf("merge: %s", rec.Header().Get("Location"))
	}
	if _, err := c.PlayerByName("Hana"); err == nil {
		t.Fatal("merged player should be gone")
	}
	if rec := post("/players", "action=merge&from=nobody&to=Hanako"); !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("merge error: %s", rec.Header().Get("Location"))
	}
	// no capture: learn page renders empty, submit is refused
	if rec := post("/learn", "id=x&label=y&action=learn"); rec.Code != 400 {
		t.Fatalf("learn without capture: %d", rec.Code)
	}
}

func TestFormRecord(t *testing.T) {
	s, c := newTestServer(t)
	form := "p1_name=A&p1_char=&p1_team=1&p1_rank=1&p2_name=B&p2_team=2&p2_rank=2&p3_name=C&p3_team=3&p3_rank=3"
	req := httptest.NewRequest("POST", "/record", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("form record: %d %s", rec.Code, rec.Body)
	}
	ms, _ := c.Matches(1, 0)
	if len(ms) != 1 || ms[0].Mode != core.ModeFFA {
		t.Fatalf("matches: %+v", ms)
	}
}
