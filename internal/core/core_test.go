package core

import (
	"testing"
	"time"
)

func openTest(t *testing.T) *Core {
	t.Helper()
	c, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func e(player, char string, team, rank int) EntryInput {
	return EntryInput{Player: player, Character: char, Team: team, Rank: rank}
}

func TestRecord1v1UpdatesAllScopes(t *testing.T) {
	c := openTest(t)
	m, err := c.RecordMatch(MatchInput{Source: "test", Entries: []EntryInput{e("Taro", "マリオ", 1, 1), e("Hanako", "link", 2, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Mode != Mode1v1 {
		t.Fatalf("mode = %s", m.Mode)
	}
	taro, _ := c.PlayerByName("taro") // case-insensitive
	hanako, _ := c.PlayerByName("Hanako")

	if r := c.PlayerRating(taro.ID, ScopeOverall); r.Display <= 1500 || r.Games != 1 || r.Wins != 1 {
		t.Fatalf("winner overall: %+v", r)
	}
	if r := c.PlayerRating(hanako.ID, ScopeOverall); r.Display >= 1500 || r.Wins != 0 {
		t.Fatalf("loser overall: %+v", r)
	}
	if r := c.PlayerRating(taro.ID, ScopeMode(Mode1v1)); r.Games != 1 {
		t.Fatalf("mode scope not updated: %+v", r)
	}
	if r := c.PlayerRating(taro.ID, ScopeChar("mario")); r.Games != 1 {
		t.Fatalf("char scope not updated: %+v", r)
	}
	if r := c.PlayerRating(taro.ID, ScopeMode(ModeFFA)); r.Games != 0 {
		t.Fatalf("ffa scope should be untouched: %+v", r)
	}
	if m.Entries[0].DisplayAfter <= m.Entries[0].DisplayBefore {
		t.Fatalf("entry rating movement not filled: %+v", m.Entries[0])
	}
}

// The per-character ranking has one row per player and fighter they have
// played, and leaves out matches with no fighter recorded.
func TestEveryCharacterRanking(t *testing.T) {
	c := openTest(t)
	for _, in := range [][]EntryInput{
		{e("Taro", "mario", 1, 1), e("Hanako", "link", 2, 2)},
		{e("Taro", "fox", 1, 2), e("Hanako", "link", 2, 1)},
		{e("Taro", "", 1, 1), e("Hanako", "", 2, 2)},
	} {
		if _, err := c.RecordMatch(MatchInput{Entries: in}); err != nil {
			t.Fatal(err)
		}
	}
	lb, err := c.Leaderboard(ScopeEveryChar)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, r := range lb {
		got[r.Player.Name+"/"+r.Char+"/"+r.CharName] = r.Games
	}
	want := map[string]int{"Taro/mario/マリオ": 1, "Taro/fox/フォックス": 1, "Hanako/link/リンク": 2}
	if len(got) != len(want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s: %d games, want %d (rows %v)", k, got[k], n, got)
		}
	}
	for i := 1; i < len(lb); i++ {
		if lb[i].Display > lb[i-1].Display {
			t.Errorf("not ranked by rating: %+v", lb)
		}
	}
}

func TestFFAAndTeamModes(t *testing.T) {
	c := openTest(t)
	m, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("A", "", 1, 1), e("B", "", 2, 2), e("C", "", 3, 3), e("D", "", 4, 4)}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Mode != ModeFFA {
		t.Fatalf("mode = %s", m.Mode)
	}
	m, err = c.RecordMatch(MatchInput{Entries: []EntryInput{e("A", "", 1, 1), e("B", "", 1, 1), e("C", "", 2, 2), e("D", "", 2, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Mode != ModeTeam {
		t.Fatalf("mode = %s", m.Mode)
	}
	if w := m.Winners(); len(w) != 2 {
		t.Fatalf("winners = %v", w)
	}
	lb, err := c.Leaderboard(ScopeOverall)
	if err != nil {
		t.Fatal(err)
	}
	if len(lb) != 4 || lb[0].Player.Name != "A" || lb[3].Player.Name != "D" {
		t.Fatalf("leaderboard order: %+v", lb)
	}
}

func TestValidation(t *testing.T) {
	c := openTest(t)
	cases := [][]EntryInput{
		{e("A", "", 1, 1)},                         // one player
		{e("A", "", 1, 1), e("A", "", 2, 2)},       // duplicate
		{e("A", "", 1, 2), e("B", "", 2, 2)},       // no winner
		{e("A", "", 1, 1), e("B", "", 1, 2)},       // inconsistent team rank
		{e("A", "", 1, 1), e("B", "", 1, 1)},       // single team
		{e("A", "nosuch", 1, 1), e("B", "", 2, 2)}, // unknown character
		{e("A", "", 1, 1), e("B", "", 2, 2), e("C", "", 3, 3), e("D", "", 4, 4), e("E", "", 5, 5), e("F", "", 6, 6), e("G", "", 7, 7), e("H", "", 8, 8), e("I", "", 9, 9)}, // 9 players
		{e("A", "", 1, 1), e("B", "", 1, 1), e("C", "", 2, 2), e("D", "", 3, 3), e("E", "", 4, 4), e("F", "", 5, 5)},                                                       // 5 teams in team battle
	}
	for i, in := range cases {
		if _, err := c.RecordMatch(MatchInput{Entries: in}); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func TestRecomputeIsDeterministicAndDeleteReverts(t *testing.T) {
	c := openTest(t)
	base := time.Date(2026, 11, 1, 20, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		w, l := "A", "B"
		if i%3 == 2 {
			w, l = "B", "A"
		}
		if _, err := c.RecordMatch(MatchInput{PlayedAt: base.Add(time.Duration(i) * time.Minute), Entries: []EntryInput{e(w, "fox", 1, 1), e(l, "falco", 2, 2)}}); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := c.PlayerByName("A")
	before := c.PlayerRating(a.ID, ScopeOverall)
	if err := c.Recompute(); err != nil {
		t.Fatal(err)
	}
	after := c.PlayerRating(a.ID, ScopeOverall)
	if before != after {
		t.Fatalf("recompute changed ratings: %+v vs %+v", before, after)
	}

	// deleting the last match must leave exactly the state after 4 matches
	ms, _ := c.Matches(1, 0)
	if err := c.DeleteMatch(ms[0].ID); err != nil {
		t.Fatal(err)
	}
	if r := c.PlayerRating(a.ID, ScopeOverall); r.Games != 4 {
		t.Fatalf("games after delete = %d", r.Games)
	}
	st, err := c.Stats("A")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 5 { // prior + 4 matches
		t.Fatalf("history len = %d", len(st.History))
	}
	if len(st.Characters) != 2 {
		t.Fatalf("characters = %+v", st.Characters)
	}
	if len(st.HeadToHead) != 1 || st.HeadToHead[0].Games != 4 {
		t.Fatalf("h2h = %+v", st.HeadToHead)
	}
	if st.Rank != 1 || st.BestStreak < 2 {
		t.Fatalf("rank/streak: %+v", st)
	}
}

func TestUpdateEntryCharacter(t *testing.T) {
	c := openTest(t)
	m, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("A", "mario", 1, 1), e("B", "", 2, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateEntryCharacter(m.ID, "A", "ルイージ"); err != nil {
		t.Fatal(err)
	}
	a, _ := c.PlayerByName("A")
	if r := c.PlayerRating(a.ID, ScopeChar("mario")); r.Games != 0 {
		t.Fatalf("old char scope should be gone after recompute: %+v", r)
	}
	if r := c.PlayerRating(a.ID, ScopeChar("luigi")); r.Games != 1 {
		t.Fatalf("new char scope missing: %+v", r)
	}
}

func TestUpdateMatch(t *testing.T) {
	c := openTest(t)
	m, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("A", "mario", 1, 1), e("B", "link", 2, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	// swap the result and add a third player: becomes a 3-player FFA won by B
	if err := c.UpdateMatch(m.ID, MatchInput{Note: "fixed", Entries: []EntryInput{e("A", "mario", 1, 2), e("B", "link", 2, 1), e("C", "", 3, 3)}}); err != nil {
		t.Fatal(err)
	}
	got, _ := c.MatchByID(m.ID)
	if got.Mode != ModeFFA || got.Note != "fixed" || len(got.Entries) != 3 || got.Winners()[0] != "B" {
		t.Fatalf("%+v", got)
	}
	a, _ := c.PlayerByName("A")
	b, _ := c.PlayerByName("B")
	if c.PlayerRating(a.ID, ScopeOverall).Display >= c.PlayerRating(b.ID, ScopeOverall).Display {
		t.Fatal("ratings should follow the corrected result")
	}
	if c.PlayerRating(a.ID, ScopeMode(Mode1v1)).Games != 0 {
		t.Fatal("old 1v1 scope should be gone after recompute")
	}
	if err := c.UpdateMatch(999, MatchInput{Entries: []EntryInput{e("A", "", 1, 1), e("B", "", 2, 2)}}); err == nil {
		t.Fatal("missing match should fail")
	}
}

func TestRenameAndMerge(t *testing.T) {
	c := openTest(t)
	if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("Hanak0", "", 1, 1), e("Taro", "", 2, 2)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("Hanako", "", 1, 1), e("Taro", "", 2, 2)}}); err != nil {
		t.Fatal(err)
	}
	_ = c.AddTemplate("name", "Hanak0", 1)
	if err := c.RenamePlayer("Hanak0", "Hanako"); err == nil {
		t.Fatal("rename onto an existing player should be refused")
	}
	if err := c.RenamePlayer("Hanak0", "Hanako2"); err != nil {
		t.Fatal(err)
	}
	ts, _ := c.Templates("name")
	if ts[0].Label != "Hanako2" {
		t.Fatalf("template label not renamed: %+v", ts)
	}
	if err := c.MergePlayers("Hanako2", "Hanako"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PlayerByName("Hanako2"); err == nil {
		t.Fatal("merged player should be gone")
	}
	h, _ := c.PlayerByName("Hanako")
	if r := c.PlayerRating(h.ID, ScopeOverall); r.Games != 2 || r.Wins != 2 {
		t.Fatalf("merged record: %+v", r)
	}
	ts, _ = c.Templates("name")
	if ts[0].Label != "Hanako" {
		t.Fatalf("template label not merged: %+v", ts)
	}
	// both in one match: refuse
	if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("Hanako", "", 1, 1), e("Taro", "", 2, 2)}}); err != nil {
		t.Fatal(err)
	}
	if err := c.MergePlayers("Taro", "Hanako"); err == nil {
		t.Fatal("merging opponents should be refused")
	}
}

// A merge (and a rename) carries the select screen's templates too: left
// under the old name, the next select screen named the merged-away player
// again and the match recreated them (2026-11-30: けん merged into
// やくしんじ, both kinds of select-box template still said けん).
func TestMergeAndRenameCarryTheSelectScreenTemplates(t *testing.T) {
	c := openTest(t)
	for _, n := range []string{"ken", "Yakushinji"} {
		if _, err := c.GetOrCreatePlayer(n); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"name", "roster-name", "roster-text", "hud-name", "roster-char"} {
		_ = c.AddTemplate(k, "ken", 42)
	}
	if err := c.MergePlayers("ken", "Yakushinji"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"name", "roster-name", "roster-text", "hud-name"} {
		if ts, _ := c.Templates(k); len(ts) != 1 || ts[0].Label != "Yakushinji" {
			t.Errorf("%s templates after the merge: %+v", k, ts)
		}
	}
	// a fighter's portrait is labelled with a fighter, never a player
	if ts, _ := c.Templates("roster-char"); len(ts) != 1 || ts[0].Label != "ken" {
		t.Errorf("roster-char templates after the merge: %+v", ts)
	}
	if err := c.RenamePlayer("Yakushinji", "やくしんじ"); err != nil {
		t.Fatal(err)
	}
	if ts, _ := c.Templates("roster-text"); len(ts) != 1 || ts[0].Label != "やくしんじ" {
		t.Errorf("roster-text templates after the rename: %+v", ts)
	}
}

func TestResetMatches(t *testing.T) {
	c := openTest(t)
	if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{e("A", "mario", 1, 1), e("B", "", 2, 2)}}); err != nil {
		t.Fatal(err)
	}
	_ = c.AddTemplate("name", "A", 42)
	if err := c.ResetMatches(); err != nil {
		t.Fatal(err)
	}
	if ms, _ := c.Matches(10, 0); len(ms) != 0 {
		t.Fatal("matches should be gone")
	}
	if lb, _ := c.Leaderboard(ScopeOverall); len(lb) != 0 {
		t.Fatal("ratings should be gone")
	}
	if ps, _ := c.Players(); len(ps) != 2 {
		t.Fatalf("players should be kept, got %d", len(ps))
	}
	if ts, _ := c.Templates("name"); len(ts) != 1 {
		t.Fatal("templates should be kept")
	}
}

func TestTemplates(t *testing.T) {
	c := openTest(t)
	if err := c.AddTemplate("char", "mario", 0xFFFFFFFFFFFFFFFF); err != nil {
		t.Fatal(err)
	}
	ts, _ := c.Templates("char")
	if len(ts) != 1 || ts[0].Hash != 0xFFFFFFFFFFFFFFFF {
		t.Fatalf("templates = %+v", ts)
	}
}
