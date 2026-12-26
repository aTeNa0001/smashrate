package vision

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Bursts go when they are older than the age limit or the total is over
// the size limit, oldest first, but the newest `keep` always stay.
func TestPruneBurstDirs(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	mk := func(age time.Duration, size int) string {
		d := filepath.Join(root, now.Add(-age).Format("20060102-150405.000"))
		_ = os.MkdirAll(filepath.Join(d, "tail"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "001.jpg"), make([]byte, size), 0o644)
		_ = os.WriteFile(filepath.Join(d, "tail", "001.jpg"), make([]byte, size), 0o644)
		return d
	}
	old := mk(40*24*time.Hour, 10)
	a := mk(20*24*time.Hour, 100)
	b := mk(10*24*time.Hour, 100)
	c := mk(time.Hour, 100)
	exists := func(d string) bool { _, err := os.Stat(d); return err == nil }

	pruneBurstDirs(root, now, 1, 30*24*time.Hour, 1<<20)
	if exists(old) || !exists(a) || !exists(b) || !exists(c) {
		t.Fatal("only the burst past the age limit goes while under the size limit")
	}
	pruneBurstDirs(root, now, 1, 30*24*time.Hour, 450) // a+b+c = 600 bytes
	if exists(a) || !exists(b) || !exists(c) {
		t.Fatal("over the size limit the oldest goes first, until under it")
	}
	pruneBurstDirs(root, now, 2, 30*24*time.Hour, 1)
	if !exists(b) || !exists(c) {
		t.Fatal("the newest `keep` stay whatever the limits")
	}
}
