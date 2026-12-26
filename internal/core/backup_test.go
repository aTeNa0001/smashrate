package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The daily backup must hold every match, including ones still only in the
// WAL, be a valid database on its own, and replace the day's earlier copy.
func TestBackupIsCompleteAndReplacesTheDaysCopy(t *testing.T) {
	dir := t.TempDir()
	c, err := Open(filepath.Join(dir, "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 3; i++ {
		if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{{Player: "A", Team: 1, Rank: 1}, {Player: "B", Team: 2, Rank: 2}}}); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(dir, "backup.db")
	if n, err := c.Backup(dst); err != nil || n != 3 {
		t.Fatalf("backup: %d matches, %v", n, err)
	}
	if _, err := c.RecordMatch(MatchInput{Entries: []EntryInput{{Player: "A", Team: 1, Rank: 2}, {Player: "B", Team: 2, Rank: 1}}}); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Backup(dst); err != nil || n != 4 {
		t.Fatalf("second backup the same day: %d matches, %v", n, err)
	}
	if _, err := os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary file left behind")
	}
	b, err := Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	lb, err := b.Leaderboard(ScopeOverall)
	if err != nil || len(lb) != 2 {
		t.Fatalf("restored leaderboard: %+v %v", lb, err)
	}
	if _, err := c.Backup(filepath.Join(dir, "no-such-dir", "x.db")); err == nil {
		t.Fatal("a backup into a missing directory must fail, not pass silently")
	}
	m, _ := Open(":memory:")
	defer m.Close()
	if _, err := m.Backup(filepath.Join(dir, "m.db")); err == nil {
		t.Fatal("in-memory backup must be refused")
	}
}
