// Package core owns the SQLite database and every rule of the system:
// recording matches, applying ratings, recomputing history and answering
// statistics queries. The HTTP, Slack, CLI and vision layers are thin
// adapters over this package.
package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/aTeNa0001/smashrate/internal/characters"
	"github.com/aTeNa0001/smashrate/internal/rating"
	_ "modernc.org/sqlite"
)

// Modes.
const (
	Mode1v1  = "1v1"
	ModeFFA  = "ffa"
	ModeTeam = "team"
)

// Rating scopes.
const (
	ScopeOverall = "overall"
)

// ScopeMode returns the scope for a per-format sub-rating.
func ScopeMode(mode string) string { return "mode:" + mode }

// ScopeChar returns the scope for a per-character sub-rating.
func ScopeChar(key string) string { return "char:" + key }

// Core is the application handle. It is safe for concurrent use.
type Core struct {
	db   *sql.DB
	path string // the file it was opened from ("" or ":memory:" in tests)
}

// Open opens (and migrates) the SQLite database at path. Use ":memory:" for tests.
func Open(path string) (*Core, error) {
	dsn := path
	if path != ":memory:" {
		dsn = "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// modernc sqlite + :memory: must stay on one connection or each conn gets its own DB
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// columns added after the first release (CREATE TABLE IF NOT EXISTS
	// leaves an existing table alone)
	for _, m := range []struct{ table, column, ddl string }{
		{"matches", "rated", "ALTER TABLE matches ADD COLUMN rated INTEGER NOT NULL DEFAULT 1"},
		{"entries", "cpu", "ALTER TABLE entries ADD COLUMN cpu INTEGER NOT NULL DEFAULT 0"},
		{"matches", "evidence", "ALTER TABLE matches ADD COLUMN evidence TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumn(db, m.table, m.column, m.ddl); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate %s.%s: %w", m.table, m.column, err)
		}
	}
	return &Core{db: db, path: path}, nil
}

// addColumn runs ddl unless table already has column.
func addColumn(db *sql.DB, table, column, ddl string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(ddl)
	return err
}

// Close releases the database.
func (c *Core) Close() error { return c.db.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ---------- players ----------

// Player is a human.
type Player struct {
	ID        int64
	Name      string
	SlackID   string
	CreatedAt time.Time
}

// GetOrCreatePlayer returns the player with that name, creating it if needed.
func (c *Core) GetOrCreatePlayer(name string) (Player, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Player{}, errors.New("player name is empty")
	}
	if p, err := c.PlayerByName(name); err == nil {
		return p, nil
	}
	res, err := c.db.Exec(`INSERT INTO players(name, created_at) VALUES(?, ?)`, name, now())
	if err != nil {
		return Player{}, err
	}
	id, _ := res.LastInsertId()
	return Player{ID: id, Name: name, CreatedAt: time.Now()}, nil
}

// PlayerByName finds a player (case-insensitive).
func (c *Core) PlayerByName(name string) (Player, error) {
	var p Player
	var created string
	err := c.db.QueryRow(`SELECT id, name, slack_id, created_at FROM players WHERE name = ? COLLATE NOCASE`, strings.TrimSpace(name)).
		Scan(&p.ID, &p.Name, &p.SlackID, &created)
	if err != nil {
		return Player{}, fmt.Errorf("player %q: %w", name, err)
	}
	p.CreatedAt = parseTime(created)
	return p, nil
}

// PlayerBySlackID finds a player by Slack user id.
func (c *Core) PlayerBySlackID(slackID string) (Player, error) {
	var p Player
	var created string
	err := c.db.QueryRow(`SELECT id, name, slack_id, created_at FROM players WHERE slack_id = ?`, slackID).
		Scan(&p.ID, &p.Name, &p.SlackID, &created)
	if err != nil {
		return Player{}, err
	}
	p.CreatedAt = parseTime(created)
	return p, nil
}

// SetSlackID links a player to a Slack user.
func (c *Core) SetSlackID(name, slackID string) error {
	p, err := c.GetOrCreatePlayer(name)
	if err != nil {
		return err
	}
	_, err = c.db.Exec(`UPDATE players SET slack_id = ? WHERE id = ?`, slackID, p.ID)
	return err
}

// RenamePlayer changes a player's display name (for OCR misreads).
func (c *Core) RenamePlayer(oldName, newName string) error {
	p, err := c.PlayerByName(oldName)
	if err != nil {
		return err
	}
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return errors.New("new name is empty")
	}
	if other, err := c.PlayerByName(newName); err == nil && other.ID != p.ID {
		return fmt.Errorf("player %q already exists (use merge)", other.Name)
	}
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE players SET name = ? WHERE id = ?`, newName, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE vision_templates SET label = ? WHERE kind IN ('name', 'roster-name', 'roster-text', 'hud-name') AND label = ?`, newName, p.Name); err != nil {
		return err
	}
	return tx.Commit()
}

// MergePlayers moves every match and learned name tag of `from` onto `to`,
// deletes `from` and recomputes ratings. Used when OCR created a duplicate.
func (c *Core) MergePlayers(from, to string) error {
	src, err := c.PlayerByName(from)
	if err != nil {
		return err
	}
	dst, err := c.PlayerByName(to)
	if err != nil {
		return err
	}
	if src.ID == dst.ID {
		return errors.New("cannot merge a player into itself")
	}
	// a match where both appear cannot be merged automatically
	var clash int
	if err := c.db.QueryRow(`SELECT COUNT(*) FROM entries a JOIN entries b ON a.match_id = b.match_id
		WHERE a.player_id = ? AND b.player_id = ?`, src.ID, dst.ID).Scan(&clash); err != nil {
		return err
	}
	if clash > 0 {
		return fmt.Errorf("%s and %s played in the same match %d time(s); fix those matches first", src.Name, dst.Name, clash)
	}
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`UPDATE entries SET player_id = ? WHERE player_id = ?`,
		`UPDATE rating_history SET player_id = ? WHERE player_id = ?`,
	} {
		if _, err := tx.Exec(q, dst.ID, src.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE vision_templates SET label = ? WHERE kind IN ('name', 'roster-name', 'roster-text', 'hud-name') AND label = ?`, dst.Name, src.Name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM rating_states WHERE player_id = ?`, src.ID); err != nil {
		return err
	}
	if dst.SlackID == "" && src.SlackID != "" {
		if _, err := tx.Exec(`UPDATE players SET slack_id = ? WHERE id = ?`, src.SlackID, dst.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM players WHERE id = ?`, src.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return c.Recompute()
}

// Players lists every player alphabetically.
func (c *Core) Players() ([]Player, error) {
	rows, err := c.db.Query(`SELECT id, name, slack_id, created_at FROM players WHERE name <> ? ORDER BY name COLLATE NOCASE`, CPUName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Player
	for rows.Next() {
		var p Player
		var created string
		if err := rows.Scan(&p.ID, &p.Name, &p.SlackID, &created); err != nil {
			return nil, err
		}
		p.CreatedAt = parseTime(created)
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---------- matches ----------

// EntryInput describes one participant of a match to be recorded.
type EntryInput struct {
	Player    string // player name (created on first sight)
	Character string // free text, resolved via characters.Resolve; may be empty
	Team      int    // team number (1-based). For 1v1 / FFA give every player a distinct team.
	Rank      int    // placement of this player's team: 1 = winner. Ties share a rank.
	Port      int    // controller port 1-4, 0 if unknown
	Stocks    *int   // stocks remaining, optional
	// CPU marks a computer fighter. Its name is ignored (the CPU
	// pseudo-player is used); a match with any CPU is kept for the record
	// but never rated.
	CPU bool
}

// CPUName is the pseudo-player every CPU fighter is recorded as. An entry
// whose player is this name (typed on the record form, or sent by the API)
// is a CPU fighter.
const CPUName = "CPU"

func markCPUs(entries []EntryInput) []EntryInput {
	out := make([]EntryInput, len(entries))
	for i, e := range entries {
		if strings.EqualFold(strings.TrimSpace(e.Player), CPUName) {
			e.CPU = true
		}
		out[i] = e
	}
	return out
}

// Rated reports whether a match with these entries counts for ratings.
func Rated(entries []EntryInput) bool {
	for _, e := range entries {
		if e.CPU {
			return false
		}
	}
	return true
}

// MatchInput is a match to record.
type MatchInput struct {
	PlayedAt time.Time // zero = now
	Source   string
	Note     string
	Entries  []EntryInput
}

// Entry is a stored participant row.
type Entry struct {
	ID         int64
	MatchID    int64
	PlayerID   int64
	PlayerName string
	Character  string // key, may be empty
	Team       int
	Rank       int
	Port       int
	Stocks     *int
	CPU        bool // a computer fighter
	// Rating movement in the overall scope, filled by MatchByID / Matches.
	DisplayBefore int
	DisplayAfter  int
}

// CharacterName returns the Japanese display name of the entry's character.
func (e Entry) CharacterName() string {
	if ch, ok := characters.ByKey(e.Character); ok {
		return ch.NameJA
	}
	return e.Character
}

// Match is a stored match.
type Match struct {
	ID       int64
	PlayedAt time.Time
	Mode     string
	Source   string
	Note     string
	Rated    bool // false: a CPU took part; the match is kept but does not move ratings
	// Evidence is the results screen the match was read from, as a path
	// under the data directory ("" for a match typed in by hand).
	Evidence string
	Entries  []Entry
}

// Winners returns the names of players on the rank-1 team.
func (m Match) Winners() []string {
	var out []string
	for _, e := range m.Entries {
		if e.Rank == 1 {
			out = append(out, e.PlayerName)
		}
	}
	return out
}

// DetectMode derives the format from team structure.
func DetectMode(entries []EntryInput) string {
	teams := map[int]int{}
	for _, e := range entries {
		teams[e.Team]++
	}
	solo := true
	for _, n := range teams {
		if n > 1 {
			solo = false
		}
	}
	switch {
	case solo && len(teams) == 2:
		return Mode1v1
	case solo:
		return ModeFFA
	default:
		return ModeTeam
	}
}

// Smash Bros. Ultimate limits.
const (
	MaxPlayers = 8
	MaxTeams   = 4 // in team battle; free-for-all allows up to 8 solo players
)

func validate(in MatchInput) error {
	if len(in.Entries) < 2 {
		return errors.New("a match needs at least two players")
	}
	if len(in.Entries) > MaxPlayers {
		return fmt.Errorf("a match has at most %d players", MaxPlayers)
	}
	seen := map[string]bool{}
	teamRank := map[int]int{}
	humans := 0
	for _, e := range in.Entries {
		name := strings.ToLower(strings.TrimSpace(e.Player))
		if e.CPU {
			name = strings.ToLower(CPUName)
		} else {
			humans++
			if name == "" {
				return errors.New("empty player name")
			}
			if name == strings.ToLower(CPUName) {
				return fmt.Errorf("%q is reserved for computer fighters", e.Player)
			}
			if seen[name] {
				return fmt.Errorf("player %q appears twice", e.Player)
			}
		}
		seen[name] = true
		if e.Team < 1 {
			return fmt.Errorf("player %q: team must be >= 1", e.Player)
		}
		if e.Rank < 1 {
			return fmt.Errorf("player %q: rank must be >= 1", e.Player)
		}
		if r, ok := teamRank[e.Team]; ok && r != e.Rank {
			return fmt.Errorf("team %d has inconsistent ranks", e.Team)
		}
		teamRank[e.Team] = e.Rank
	}
	if humans == 0 {
		return errors.New("a match needs at least one human player")
	}
	if len(teamRank) < 2 {
		return errors.New("a match needs at least two teams")
	}
	if DetectMode(in.Entries) == ModeTeam && len(teamRank) > MaxTeams {
		return fmt.Errorf("a team battle has at most %d teams", MaxTeams)
	}
	hasWinner := false
	for _, r := range teamRank {
		if r == 1 {
			hasWinner = true
		}
	}
	if !hasWinner {
		return errors.New("no team has rank 1")
	}
	return nil
}

// RecordMatch stores a match and applies every rating update.
func (c *Core) RecordMatch(in MatchInput) (*Match, error) {
	in.Entries = markCPUs(in.Entries)
	if err := validate(in); err != nil {
		return nil, err
	}
	if in.PlayedAt.IsZero() {
		in.PlayedAt = time.Now()
	}
	mode := DetectMode(in.Entries)

	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rated := Rated(in.Entries)
	res, err := tx.Exec(`INSERT INTO matches(played_at, mode, source, note, rated, created_at) VALUES(?,?,?,?,?,?)`,
		in.PlayedAt.UTC().Format(time.RFC3339), mode, in.Source, in.Note, rated, now())
	if err != nil {
		return nil, err
	}
	matchID, _ := res.LastInsertId()

	if err := insertEntries(tx, matchID, in.Entries); err != nil {
		return nil, err
	}
	if !rated {
		// kept for the record (who played what against which CPU), no rating
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return c.MatchByID(matchID)
	}
	// Ratings are applied in match order (played_at). A match that is not
	// the newest one (recorded with an earlier played_at, or the clock went
	// back) must not be applied on top of later matches: replay everything
	// instead, exactly as an edit or a deletion does, so that the ratings
	// never depend on the order matches were typed in.
	var later int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM matches WHERE deleted = 0 AND rated = 1 AND id <> ? AND played_at > ?`,
		matchID, in.PlayedAt.UTC().Format(time.RFC3339)).Scan(&later); err != nil {
		return nil, err
	}
	if later == 0 {
		err = applyRatings(tx, matchID)
	} else {
		err = recompute(tx)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return c.MatchByID(matchID)
}

func getOrCreatePlayerTx(tx *sql.Tx, name string) (Player, error) {
	name = strings.TrimSpace(name)
	var p Player
	err := tx.QueryRow(`SELECT id, name FROM players WHERE name = ? COLLATE NOCASE`, name).Scan(&p.ID, &p.Name)
	if err == nil {
		return p, nil
	}
	res, err := tx.Exec(`INSERT INTO players(name, created_at) VALUES(?, ?)`, name, now())
	if err != nil {
		return Player{}, err
	}
	p.ID, _ = res.LastInsertId()
	p.Name = name
	return p, nil
}

type storedEntry struct {
	playerID int64
	charKey  string
	team     int
	rank     int
}

// applyRatings updates every scope for the given match inside tx. It assumes
// the match is the latest one (used by both RecordMatch and Recompute).
func applyRatings(tx *sql.Tx, matchID int64) error {
	var mode string
	if err := tx.QueryRow(`SELECT mode FROM matches WHERE id = ?`, matchID).Scan(&mode); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT player_id, character, team, rank FROM entries WHERE match_id = ? ORDER BY id`, matchID)
	if err != nil {
		return err
	}
	var entries []storedEntry
	for rows.Next() {
		var e storedEntry
		if err := rows.Scan(&e.playerID, &e.charKey, &e.team, &e.rank); err != nil {
			rows.Close()
			return err
		}
		entries = append(entries, e)
	}
	rows.Close()

	// scopes: overall and mode use the same rating for everybody; char scope
	// uses each player's own character rating (opponents likewise).
	scopeFor := func(e storedEntry, kind string) string {
		switch kind {
		case "overall":
			return ScopeOverall
		case "mode":
			return ScopeMode(mode)
		default:
			if e.charKey == "" {
				return ""
			}
			return ScopeChar(e.charKey)
		}
	}
	for _, kind := range []string{"overall", "mode", "char"} {
		if err := applyScope(tx, matchID, entries, func(e storedEntry) string { return scopeFor(e, kind) }); err != nil {
			return err
		}
	}
	return nil
}

func applyScope(tx *sql.Tx, matchID int64, entries []storedEntry, scopeOf func(storedEntry) string) error {
	// group by team
	teamIdx := map[int]int{}
	var teams []rating.Team
	var ranks []int
	var members [][]int // entry indexes per team
	for i, e := range entries {
		if _, ok := teamIdx[e.team]; !ok {
			teamIdx[e.team] = len(teams)
			teams = append(teams, nil)
			ranks = append(ranks, e.rank)
			members = append(members, nil)
		}
		t := teamIdx[e.team]
		scope := scopeOf(e)
		r := rating.NewRating()
		if scope != "" {
			r = loadState(tx, scope, e.playerID)
		}
		teams[t] = append(teams[t], r)
		members[t] = append(members[t], i)
	}
	updated, err := rating.Rate(teams, ranks)
	if err != nil {
		return err
	}
	for t := range teams {
		for j, idx := range members[t] {
			e := entries[idx]
			scope := scopeOf(e)
			if scope == "" {
				continue
			}
			before, after := teams[t][j], updated[t][j]
			win := 0
			if e.rank == 1 {
				win = 1
			}
			if _, err := tx.Exec(`INSERT INTO rating_states(scope, player_id, mu, sigma, games, wins) VALUES(?,?,?,?,1,?)
				ON CONFLICT(scope, player_id) DO UPDATE SET mu = excluded.mu, sigma = excluded.sigma, games = games + 1, wins = wins + excluded.wins`,
				scope, e.playerID, after.Mu, after.Sigma, win); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO rating_history(match_id, player_id, scope, mu_before, sigma_before, mu_after, sigma_after) VALUES(?,?,?,?,?,?,?)`,
				matchID, e.playerID, scope, before.Mu, before.Sigma, after.Mu, after.Sigma); err != nil {
				return err
			}
		}
	}
	return nil
}

func loadState(tx *sql.Tx, scope string, playerID int64) rating.Rating {
	r := rating.NewRating()
	_ = tx.QueryRow(`SELECT mu, sigma FROM rating_states WHERE scope = ? AND player_id = ?`, scope, playerID).Scan(&r.Mu, &r.Sigma)
	return r
}

// Recompute replays every non-deleted match in chronological order and
// rebuilds all rating states and history from scratch.
func (c *Core) Recompute() error {
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recompute(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// recompute is Recompute inside a caller's transaction, so that a change
// and its re-rating are committed together or not at all.
func recompute(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM rating_states`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM rating_history`); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id FROM matches WHERE deleted = 0 AND rated = 1 ORDER BY played_at, id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := applyRatings(tx, id); err != nil {
			return fmt.Errorf("match %d: %w", id, err)
		}
	}
	return nil
}

// ResetMatches deletes every match and rating while keeping players and
// learned vision templates (used after a trial run before the real start).
func (c *Core) ResetMatches() error {
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM rating_history`, `DELETE FROM rating_states`, `DELETE FROM entries`, `DELETE FROM matches`} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteMatch soft-deletes a match and recomputes every rating.
func (c *Core) DeleteMatch(id int64) error {
	res, err := c.db.Exec(`UPDATE matches SET deleted = 1 WHERE id = ? AND deleted = 0`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("match %d not found", id)
	}
	return c.Recompute()
}

// UpdateMatch replaces a match's participants (players, characters, teams,
// ranks) and optionally its note, then recomputes every rating.
func (c *Core) UpdateMatch(id int64, in MatchInput) error {
	in.Entries = markCPUs(in.Entries)
	if err := validate(in); err != nil {
		return err
	}
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deleted int
	if err := tx.QueryRow(`SELECT deleted FROM matches WHERE id = ?`, id).Scan(&deleted); err != nil {
		return fmt.Errorf("match %d not found", id)
	}
	if deleted != 0 {
		return fmt.Errorf("match %d is deleted", id)
	}
	if _, err := tx.Exec(`UPDATE matches SET mode = ?, note = ?, rated = ? WHERE id = ?`, DetectMode(in.Entries), in.Note, Rated(in.Entries), id); err != nil {
		return err
	}
	if !in.PlayedAt.IsZero() {
		if _, err := tx.Exec(`UPDATE matches SET played_at = ? WHERE id = ?`, in.PlayedAt.UTC().Format(time.RFC3339), id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM entries WHERE match_id = ?`, id); err != nil {
		return err
	}
	if err := insertEntries(tx, id, in.Entries); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return c.Recompute()
}

// UpdateEntryCharacter corrects the character of one participant and recomputes.
func (c *Core) UpdateEntryCharacter(matchID int64, player string, character string) error {
	p, err := c.PlayerByName(player)
	if err != nil {
		return err
	}
	key := ""
	if strings.TrimSpace(character) != "" {
		ch, ok := characters.Resolve(character)
		if !ok {
			return fmt.Errorf("unknown character %q", character)
		}
		key = ch.Key
	}
	res, err := c.db.Exec(`UPDATE entries SET character = ? WHERE match_id = ? AND player_id = ?`, key, matchID, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("player %s not in match %d", player, matchID)
	}
	return c.Recompute()
}

// ReassignEntry gives the entry on one port of a match to another (existing)
// player, keeping everything else, and recomputes: the fix for a name tag
// read as the wrong person.
func (c *Core) ReassignEntry(matchID int64, port int, player string) error {
	if _, err := c.PlayerByName(player); err != nil {
		return fmt.Errorf("no player %q (rename or merge for a new name)", player)
	}
	m, err := c.MatchByID(matchID)
	if err != nil {
		return err
	}
	in := MatchInput{PlayedAt: m.PlayedAt, Source: m.Source, Note: m.Note}
	found := 0
	for _, e := range m.Entries {
		ei := EntryInput{Player: e.PlayerName, Character: e.Character, Team: e.Team, Rank: e.Rank, Port: e.Port, Stocks: e.Stocks, CPU: e.CPU}
		if e.Port == port {
			ei.Player, ei.CPU = player, false
			found++
		}
		in.Entries = append(in.Entries, ei)
	}
	if found != 1 {
		return fmt.Errorf("match %d has %d entries on port %d", matchID, found, port)
	}
	return c.UpdateMatch(matchID, in)
}

// UpdateEntryCharacterByPort sets the character of the entry on one port
// of a match: the way to fix one of several CPU entries, which share the
// CPU pseudo-player's name.
func (c *Core) UpdateEntryCharacterByPort(matchID int64, port int, character string) error {
	key := ""
	if strings.TrimSpace(character) != "" {
		ch, ok := characters.Resolve(character)
		if !ok {
			return fmt.Errorf("unknown character %q", character)
		}
		key = ch.Key
	}
	res, err := c.db.Exec(`UPDATE entries SET character = ? WHERE match_id = ? AND port = ?`, key, matchID, port)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("match %d has %d entries on port %d", matchID, n, port)
	}
	return c.Recompute()
}

// MatchByID loads one match with entries.
func (c *Core) MatchByID(id int64) (*Match, error) {
	ms, err := c.loadMatches(`WHERE m.id = ? AND m.deleted = 0`, id)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, fmt.Errorf("match %d not found", id)
	}
	return &ms[0], nil
}

// Matches lists recent matches, newest first.
func (c *Core) Matches(limit, offset int) ([]Match, error) {
	if limit <= 0 {
		limit = 50
	}
	return c.loadMatches(`WHERE m.deleted = 0 ORDER BY m.played_at DESC, m.id DESC LIMIT ? OFFSET ?`, limit, offset)
}

// MatchesForPlayer lists a player's matches, newest first.
func (c *Core) MatchesForPlayer(playerID int64, limit int) ([]Match, error) {
	if limit <= 0 {
		limit = 20
	}
	return c.loadMatches(`WHERE m.deleted = 0 AND m.id IN (SELECT match_id FROM entries WHERE player_id = ?) ORDER BY m.played_at DESC, m.id DESC LIMIT ?`, playerID, limit)
}

func (c *Core) loadMatches(where string, args ...any) ([]Match, error) {
	rows, err := c.db.Query(`SELECT m.id, m.played_at, m.mode, m.source, m.note, m.rated, m.evidence FROM matches m `+where, args...)
	if err != nil {
		return nil, err
	}
	var out []Match
	for rows.Next() {
		var m Match
		var played string
		if err := rows.Scan(&m.ID, &played, &m.Mode, &m.Source, &m.Note, &m.Rated, &m.Evidence); err != nil {
			rows.Close()
			return nil, err
		}
		m.PlayedAt = parseTime(played)
		out = append(out, m)
	}
	rows.Close()
	for i := range out {
		es, err := c.entriesFor(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Entries = es
	}
	return out, nil
}

func (c *Core) entriesFor(matchID int64) ([]Entry, error) {
	rows, err := c.db.Query(`
		SELECT e.id, e.match_id, e.player_id, p.name, e.character, e.team, e.rank, e.port, e.stocks, e.cpu,
		       COALESCE(h.mu_before, 0), COALESCE(h.sigma_before, 0), COALESCE(h.mu_after, 0), COALESCE(h.sigma_after, 0)
		FROM entries e
		JOIN players p ON p.id = e.player_id
		LEFT JOIN rating_history h ON h.match_id = e.match_id AND h.player_id = e.player_id AND h.scope = ?
		WHERE e.match_id = ? ORDER BY e.team, e.id`, ScopeOverall, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var stocks sql.NullInt64
		var mb, sb, ma, sa float64
		if err := rows.Scan(&e.ID, &e.MatchID, &e.PlayerID, &e.PlayerName, &e.Character, &e.Team, &e.Rank, &e.Port, &stocks, &e.CPU, &mb, &sb, &ma, &sa); err != nil {
			return nil, err
		}
		if stocks.Valid {
			v := int(stocks.Int64)
			e.Stocks = &v
		}
		if ma != 0 || sa != 0 {
			e.DisplayBefore = rating.Rating{Mu: mb, Sigma: sb}.Display()
			e.DisplayAfter = rating.Rating{Mu: ma, Sigma: sa}.Display()
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- ratings & stats ----------

// RatingRow is a player's standing in one scope.
type RatingRow struct {
	Player  Player
	Rating  rating.Rating
	Display int
	Games   int
	Wins    int
	// Char is the character of a per-character row (ScopeEveryChar), its
	// key and display name; "" otherwise
	Char, CharName string
}

// ScopeEveryChar ranks every player's per-character ratings together: one
// row per player and character they have played.
const ScopeEveryChar = "chars"

// WinRate in [0,1].
func (r RatingRow) WinRate() float64 {
	if r.Games == 0 {
		return 0
	}
	return float64(r.Wins) / float64(r.Games)
}

// Leaderboard returns players ranked by display rating in a scope.
func (c *Core) Leaderboard(scope string) ([]RatingRow, error) {
	where, arg := `s.scope = ?`, scope
	if scope == ScopeEveryChar {
		where, arg = `s.scope LIKE ?`, ScopeChar("%")
	}
	rows, err := c.db.Query(`SELECT p.id, p.name, p.slack_id, s.scope, s.mu, s.sigma, s.games, s.wins
		FROM rating_states s JOIN players p ON p.id = s.player_id WHERE `+where, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RatingRow
	for rows.Next() {
		var r RatingRow
		var sc string
		if err := rows.Scan(&r.Player.ID, &r.Player.Name, &r.Player.SlackID, &sc, &r.Rating.Mu, &r.Rating.Sigma, &r.Games, &r.Wins); err != nil {
			return nil, err
		}
		if key, ok := strings.CutPrefix(sc, ScopeChar("")); ok && scope == ScopeEveryChar {
			r.Char, r.CharName = key, key
			if ch, ok := characters.Resolve(key); ok {
				r.CharName = ch.NameJA
			}
		}
		r.Display = r.Rating.Display()
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Display != out[j].Display {
			return out[i].Display > out[j].Display
		}
		if out[i].Player.Name != out[j].Player.Name {
			return out[i].Player.Name < out[j].Player.Name
		}
		return out[i].Char < out[j].Char
	})
	return out, rows.Err()
}

// PlayerRating returns the rating of one player in one scope (prior if none).
func (c *Core) PlayerRating(playerID int64, scope string) RatingRow {
	r := RatingRow{Rating: rating.NewRating()}
	_ = c.db.QueryRow(`SELECT mu, sigma, games, wins FROM rating_states WHERE scope = ? AND player_id = ?`, scope, playerID).
		Scan(&r.Rating.Mu, &r.Rating.Sigma, &r.Games, &r.Wins)
	r.Display = r.Rating.Display()
	return r
}

// CharacterStat is a player's record with one character.
type CharacterStat struct {
	Key     string
	Name    string
	Games   int
	Wins    int
	Display int // per-character sub-rating
}

// WinRate in [0,1].
func (s CharacterStat) WinRate() float64 {
	if s.Games == 0 {
		return 0
	}
	return float64(s.Wins) / float64(s.Games)
}

// HeadToHead is a 1v1 record against one opponent.
type HeadToHead struct {
	Opponent Player
	Games    int
	Wins     int
}

// WinRate in [0,1].
func (h HeadToHead) WinRate() float64 {
	if h.Games == 0 {
		return 0
	}
	return float64(h.Wins) / float64(h.Games)
}

// HistoryPoint is one rating observation for charts.
type HistoryPoint struct {
	MatchID  int64
	PlayedAt time.Time
	Display  int
}

// ModeStat is a player's record in one format.
type ModeStat struct {
	Mode  string
	Games int
	Wins  int
	// Display is the format-specific sub-rating.
	Display int
}

// WinRate in [0,1].
func (m ModeStat) WinRate() float64 {
	if m.Games == 0 {
		return 0
	}
	return float64(m.Wins) / float64(m.Games)
}

// PlayerStats is everything the player page shows.
type PlayerStats struct {
	Player        Player
	Overall       RatingRow
	Rank          int // position on the overall leaderboard, 1-based (0 if unrated)
	Modes         []ModeStat
	Characters    []CharacterStat
	HeadToHead    []HeadToHead
	Recent        []Match
	History       []HistoryPoint
	CurrentStreak int // positive = wins in a row, negative = losses in a row
	BestStreak    int
	AvgPlacement  float64 // mean rank across all matches
}

// Stats assembles a player's statistics.
func (c *Core) Stats(name string) (*PlayerStats, error) {
	p, err := c.PlayerByName(name)
	if err != nil {
		return nil, err
	}
	st := &PlayerStats{Player: p}
	st.Overall = c.PlayerRating(p.ID, ScopeOverall)
	st.Overall.Player = p

	lb, err := c.Leaderboard(ScopeOverall)
	if err != nil {
		return nil, err
	}
	for i, r := range lb {
		if r.Player.ID == p.ID {
			st.Rank = i + 1
		}
	}

	for _, mode := range []string{Mode1v1, ModeFFA, ModeTeam} {
		r := c.PlayerRating(p.ID, ScopeMode(mode))
		if r.Games > 0 {
			st.Modes = append(st.Modes, ModeStat{Mode: mode, Games: r.Games, Wins: r.Wins, Display: r.Display})
		}
	}

	// characters
	rows, err := c.db.Query(`SELECT e.character, COUNT(*), SUM(e.rank = 1)
		FROM entries e JOIN matches m ON m.id = e.match_id
		WHERE e.player_id = ? AND m.deleted = 0 AND e.character != '' GROUP BY e.character ORDER BY COUNT(*) DESC`, p.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cs CharacterStat
		if err := rows.Scan(&cs.Key, &cs.Games, &cs.Wins); err != nil {
			rows.Close()
			return nil, err
		}
		if ch, ok := characters.ByKey(cs.Key); ok {
			cs.Name = ch.NameJA
		} else {
			cs.Name = cs.Key
		}
		st.Characters = append(st.Characters, cs)
	}
	rows.Close()
	for i := range st.Characters {
		st.Characters[i].Display = c.PlayerRating(p.ID, ScopeChar(st.Characters[i].Key)).Display
	}

	// head to head (1v1 only)
	rows, err = c.db.Query(`SELECT o.player_id, op.name, COUNT(*), SUM(e.rank = 1)
		FROM entries e
		JOIN matches m ON m.id = e.match_id
		JOIN entries o ON o.match_id = e.match_id AND o.player_id != e.player_id
		JOIN players op ON op.id = o.player_id
		WHERE e.player_id = ? AND m.deleted = 0 AND m.mode = '1v1'
		GROUP BY o.player_id ORDER BY COUNT(*) DESC`, p.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h HeadToHead
		if err := rows.Scan(&h.Opponent.ID, &h.Opponent.Name, &h.Games, &h.Wins); err != nil {
			rows.Close()
			return nil, err
		}
		st.HeadToHead = append(st.HeadToHead, h)
	}
	rows.Close()

	// history (overall), oldest first
	rows, err = c.db.Query(`SELECT h.match_id, m.played_at, h.mu_after, h.sigma_after
		FROM rating_history h JOIN matches m ON m.id = h.match_id
		WHERE h.player_id = ? AND h.scope = ? ORDER BY m.played_at, m.id`, p.ID, ScopeOverall)
	if err != nil {
		return nil, err
	}
	st.History = append(st.History, HistoryPoint{Display: rating.NewRating().Display()})
	for rows.Next() {
		var hp HistoryPoint
		var played string
		var mu, sigma float64
		if err := rows.Scan(&hp.MatchID, &played, &mu, &sigma); err != nil {
			rows.Close()
			return nil, err
		}
		hp.PlayedAt = parseTime(played)
		hp.Display = rating.Rating{Mu: mu, Sigma: sigma}.Display()
		st.History = append(st.History, hp)
	}
	rows.Close()

	// streaks and average placement, chronological
	rows, err = c.db.Query(`SELECT e.rank FROM entries e JOIN matches m ON m.id = e.match_id
		WHERE e.player_id = ? AND m.deleted = 0 ORDER BY m.played_at, m.id`, p.ID)
	if err != nil {
		return nil, err
	}
	var ranksSeq []int
	for rows.Next() {
		var r int
		if err := rows.Scan(&r); err != nil {
			rows.Close()
			return nil, err
		}
		ranksSeq = append(ranksSeq, r)
	}
	rows.Close()
	cur, best, sum := 0, 0, 0
	for _, r := range ranksSeq {
		sum += r
		if r == 1 {
			if cur < 0 {
				cur = 0
			}
			cur++
			if cur > best {
				best = cur
			}
		} else {
			if cur > 0 {
				cur = 0
			}
			cur--
		}
	}
	st.CurrentStreak, st.BestStreak = cur, best
	if len(ranksSeq) > 0 {
		st.AvgPlacement = float64(sum) / float64(len(ranksSeq))
	}

	st.Recent, err = c.MatchesForPlayer(p.ID, 10)
	if err != nil {
		return nil, err
	}
	return st, nil
}

// CharacterUsage is roster-wide usage, for the overview page.
type CharacterUsage struct {
	Key   string
	Name  string
	Games int
	Wins  int
}

// CharacterUsage aggregates character picks across all players, over rated
// matches only: a CPU fighter's pick is not a player's, and a win against a
// CPU is not counted anywhere else either (the ranking's character list is
// built from this, so a character only CPUs played must not appear).
func (c *Core) CharacterUsage() ([]CharacterUsage, error) {
	rows, err := c.db.Query(`SELECT e.character, COUNT(*), SUM(e.rank = 1) FROM entries e JOIN matches m ON m.id = e.match_id
		WHERE m.deleted = 0 AND m.rated = 1 AND e.cpu = 0 AND e.character != '' GROUP BY e.character ORDER BY COUNT(*) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CharacterUsage
	for rows.Next() {
		var u CharacterUsage
		if err := rows.Scan(&u.Key, &u.Games, &u.Wins); err != nil {
			return nil, err
		}
		if ch, ok := characters.ByKey(u.Key); ok {
			u.Name = ch.NameJA
		} else {
			u.Name = u.Key
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// PlayCount is how many matches one player took part in over a period.
type PlayCount struct {
	Name  string
	Games int
}

// PlayCounts ranks the players by the matches they played since the given
// time, most first, at most limit of them. Matches against CPUs count (they
// were played), the CPU itself does not.
func (c *Core) PlayCounts(since time.Time, limit int) ([]PlayCount, error) {
	rows, err := c.db.Query(`SELECT p.name, COUNT(DISTINCT m.id) AS n FROM entries e
		JOIN matches m ON m.id = e.match_id JOIN players p ON p.id = e.player_id
		WHERE m.deleted = 0 AND e.cpu = 0 AND m.played_at >= ?
		GROUP BY p.id ORDER BY n DESC, p.name LIMIT ?`, since.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlayCount
	for rows.Next() {
		var pc PlayCount
		if err := rows.Scan(&pc.Name, &pc.Games); err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

// ---------- vision templates ----------

// Template is a learned perceptual hash.
type Template struct {
	ID    int64
	Kind  string
	Label string
	Hash  uint64
}

// AddTemplate stores a learned hash.
func (c *Core) AddTemplate(kind, label string, hash uint64) error {
	// the same hash under the same label once: a second row tells nothing
	// more (2026-12-17: one select-box text sat in 36 rows)
	_, err := c.db.Exec(`INSERT INTO vision_templates(kind, label, hash, created_at)
		SELECT ?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM vision_templates WHERE kind = ? AND label = ? AND hash = ?)`,
		kind, label, int64(hash), now(), kind, label, int64(hash))
	return err
}

// DedupeTemplates deletes the rows that repeat an earlier one (same kind,
// label and hash) and says how many there were.
func (c *Core) DedupeTemplates() (int, error) {
	res, err := c.db.Exec(`DELETE FROM vision_templates WHERE id NOT IN (SELECT MIN(id) FROM vision_templates GROUP BY kind, label, hash)`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteTemplate forgets one learned hash (one shown to be wrong).
func (c *Core) DeleteTemplate(id int64) error {
	_, err := c.db.Exec(`DELETE FROM vision_templates WHERE id = ?`, id)
	return err
}

// Templates lists learned hashes of one kind.
func (c *Core) Templates(kind string) ([]Template, error) {
	rows, err := c.db.Query(`SELECT id, kind, label, hash FROM vision_templates WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Template
	for rows.Next() {
		var t Template
		var h int64
		if err := rows.Scan(&t.ID, &t.Kind, &t.Label, &h); err != nil {
			return nil, err
		}
		t.Hash = uint64(h)
		out = append(out, t)
	}
	return out, rows.Err()
}

// insertEntries stores a match's participants. A CPU fighter is recorded
// under the CPU pseudo-player with its character and placement, so a
// match against the computer is kept (who played what, who won) without
// anyone being rated for it.
func insertEntries(tx *sql.Tx, matchID int64, entries []EntryInput) error {
	for _, e := range entries {
		name := e.Player
		if e.CPU {
			name = CPUName
		}
		p, err := getOrCreatePlayerTx(tx, name)
		if err != nil {
			return err
		}
		charKey := ""
		if strings.TrimSpace(e.Character) != "" {
			ch, ok := characters.Resolve(e.Character)
			if !ok {
				return fmt.Errorf("unknown character %q", e.Character)
			}
			charKey = ch.Key
		}
		if _, err := tx.Exec(`INSERT INTO entries(match_id, player_id, character, team, rank, port, stocks, cpu) VALUES(?,?,?,?,?,?,?,?)`,
			matchID, p.ID, charKey, e.Team, e.Rank, e.Port, e.Stocks, e.CPU); err != nil {
			return err
		}
	}
	return nil
}

// SetEvidence records where the results screen a match was read from is
// kept (a path under the data directory).
func (c *Core) SetEvidence(matchID int64, path string) error {
	res, err := c.db.Exec(`UPDATE matches SET evidence = ? WHERE id = ?`, path, matchID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("match %d not found", matchID)
	}
	return nil
}

// RelabelTemplates renames the learned templates of the given kinds from
// one label to another, optionally only those learned at or after since
// (the zero time means all). It returns how many were changed.
func (c *Core) RelabelTemplates(kinds []string, from, to string, since time.Time) (int, error) {
	var total int64
	for _, k := range kinds {
		q := `UPDATE vision_templates SET label = ? WHERE kind = ? AND label = ?`
		args := []any{to, k, from}
		if !since.IsZero() {
			q += ` AND created_at >= ?`
			args = append(args, since.UTC().Format(time.RFC3339))
		}
		res, err := c.db.Exec(q, args...)
		if err != nil {
			return int(total), err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return int(total), nil
}

// ForgetTemplates deletes the templates learned at or after since (a
// teach under the wrong page). It returns how many were deleted.
func (c *Core) ForgetTemplates(since time.Time) (int, error) {
	if since.IsZero() {
		return 0, errors.New("forget needs a time")
	}
	res, err := c.db.Exec(`DELETE FROM vision_templates WHERE created_at >= ?`, since.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// RemovePlayer deletes a player who has no matches (a name created from a
// misread tag) together with the name-tag templates learned for them.
func (c *Core) RemovePlayer(name string) error {
	p, err := c.PlayerByName(name)
	if err != nil {
		return err
	}
	var n int
	if err := c.db.QueryRow(`SELECT COUNT(*) FROM entries WHERE player_id = ?`, p.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%s has %d matches; use merge or rename instead", p.Name, n)
	}
	tx, err := c.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM vision_templates WHERE kind IN ('name', 'roster-name', 'roster-text', 'hud-name') AND label = ?`, p.Name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM rating_states WHERE player_id = ?`, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM players WHERE id = ?`, p.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Backup writes a consistent copy of the whole database to dst (one file,
// with everything still in the WAL folded in), safe while the server is
// running: SQLite's VACUUM INTO reads under a single read transaction. The
// copy is written next to dst first and checked with integrity_check, so a
// failed backup never replaces a good one. It returns how many matches the
// copy holds, as a sanity figure for the log.
func (c *Core) Backup(dst string) (int, error) {
	if c.path == "" || c.path == ":memory:" {
		return 0, errors.New("backup: an in-memory database has nothing to back up")
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)
	if _, err := c.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		return 0, fmt.Errorf("backup: %w", err)
	}
	n, err := checkBackup(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("backup: %w", err)
	}
	return n, nil
}

func checkBackup(path string) (int, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var res string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil {
		return 0, fmt.Errorf("backup check: %w", err)
	}
	if res != "ok" {
		return 0, fmt.Errorf("backup check: integrity_check says %q", res)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM matches WHERE deleted = 0`).Scan(&n); err != nil {
		return 0, fmt.Errorf("backup check: %w", err)
	}
	return n, nil
}
