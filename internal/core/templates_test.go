package core

import (
	"testing"
	"time"
)

// A teach under the wrong page is undone: the templates learned since then
// go, the older ones stay.
func TestForgetTemplates(t *testing.T) {
	c := openTest(t)
	if err := c.AddTemplate("name", "old", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE vision_templates SET created_at = ?`, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Minute)
	for _, l := range []string{"a", "b"} {
		if err := c.AddTemplate("name", l, 2); err != nil {
			t.Fatal(err)
		}
	}
	n, err := c.ForgetTemplates(since)
	if err != nil || n != 2 {
		t.Fatalf("forgot %d, %v; want 2", n, err)
	}
	ts, _ := c.Templates("name")
	if len(ts) != 1 || ts[0].Label != "old" {
		t.Fatalf("left %+v", ts)
	}
	if _, err := c.ForgetTemplates(time.Time{}); err == nil {
		t.Fatal("forgetting without a time should be refused")
	}
}
