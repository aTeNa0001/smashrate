package core

import (
	"fmt"
	"testing"
	"time"
)

func TestPlayCountsRankByMatchesInThePeriod(t *testing.T) {
	c := openTest(t)
	now := time.Now()
	rec := func(ago time.Duration, es ...EntryInput) *Match {
		m, err := c.RecordMatch(MatchInput{Source: "test", PlayedAt: now.Add(-ago), Entries: es})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	rec(time.Hour, e("Taro", "mario", 1, 1), e("Hanako", "link", 2, 2))
	rec(2*time.Hour, e("Taro", "mario", 1, 1), e("Jiro", "link", 2, 2))
	rec(3*time.Hour, e("Hanako", "mario", 1, 1), e(CPUName, "link", 2, 2)) // a CPU match counts for Hanako
	rec(3*24*time.Hour, e("Jiro", "mario", 1, 1), e("Saburo", "link", 2, 2))
	gone := rec(4*time.Hour, e("Saburo", "mario", 1, 1), e("Jiro", "link", 2, 2))
	if err := c.DeleteMatch(gone.ID); err != nil {
		t.Fatal(err)
	}
	rec(10*24*time.Hour, e("Shiro", "mario", 1, 1), e("Taro", "link", 2, 2)) // too old for both

	got := func(since time.Duration, limit int) string {
		pcs, err := c.PlayCounts(now.Add(-since), limit)
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, p := range pcs {
			s += fmt.Sprintf("%s=%d ", p.Name, p.Games)
		}
		return s
	}
	if g, want := got(24*time.Hour, 10), "Hanako=2 Taro=2 Jiro=1 "; g != want {
		t.Errorf("24h: %q, want %q", g, want)
	}
	if g, want := got(7*24*time.Hour, 10), "Hanako=2 Jiro=2 Taro=2 Saburo=1 "; g != want {
		t.Errorf("week: %q, want %q", g, want)
	}
	if g, want := got(7*24*time.Hour, 2), "Hanako=2 Jiro=2 "; g != want {
		t.Errorf("top 2: %q, want %q", g, want)
	}
}
