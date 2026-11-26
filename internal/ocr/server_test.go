package ocr

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// a helper speaking winocr.ps1 -Serve's protocol: "slow" never answers,
// "bad" fails, "die" exits, anything else is echoed back on two lines
const fakeHelper = `
while IFS= read -r req; do
  case "$req" in
    slow) sleep 30 ;;
    die) exit 3 ;;
    bad) printf '!ERR cannot read it\n\036\n' ;;
    *) printf 'line one %s\r\nline two\n\036\n' "$req" ;;
  esac
done`

func TestAHelperAnswersManyRequests(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	s := &lineServer{name: "sh", args: []string{"-c", fakeHelper}}
	defer s.Close()
	for _, req := range []string{"a", "b", "c"} {
		got, err := s.ask(req, 5*time.Second)
		if err != nil || got != "line one "+req+"\nline two" {
			t.Fatalf("%s: %q %v", req, got, err)
		}
	}
	first := s.cmd
	if _, err := s.ask("bad", 5*time.Second); !errors.As(err, new(errRead)) || !strings.Contains(err.Error(), "cannot read it") {
		t.Fatalf("a failed read: %v", err)
	}
	if s.cmd != first {
		t.Error("a failed read restarted the helper")
	}
	if _, err := s.ask("slow", 300*time.Millisecond); err == nil || errors.As(err, new(errRead)) {
		t.Fatalf("no answer: %v", err)
	}
	if got, err := s.ask("d", 5*time.Second); err != nil || !strings.HasPrefix(got, "line one d") {
		t.Fatalf("after a timeout the helper is started again: %q %v", got, err)
	}
	if _, err := s.ask("die", 5*time.Second); err == nil {
		t.Fatal("a helper that exits gives an error")
	}
	if got, err := s.ask("e", 5*time.Second); err != nil || !strings.HasPrefix(got, "line one e") {
		t.Fatalf("after an exit the helper is started again: %q %v", got, err)
	}
}
