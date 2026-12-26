package ocr

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// recordEnd ends each answer of a helper (the ASCII record separator).
const recordEnd = "\x1e"

// errRead is an image the helper could not read: the helper itself is fine.
type errRead struct{ msg string }

func (e errRead) Error() string { return "ocr: " + e.msg }

// lineServer keeps one OCR helper process running: a request is one line on
// its stdin, the answer the lines it prints up to a line holding only
// recordEnd ("!ERR <message>" when it failed). Starting the helper is the
// slow part (PowerShell plus WinRT: seconds on the office mini PC), so it is
// started once and asked again and again. A helper that dies or does not
// answer in time is killed and started afresh on the next request.
type lineServer struct {
	name string
	args []string

	mu    sync.Mutex
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string
	done  chan struct{}
}

func (s *lineServer) start() error {
	cmd := exec.Command(s.name, s.args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ocr: start %s: %w", s.name, err)
	}
	lines, done := make(chan string, 16), make(chan struct{})
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			select {
			case lines <- strings.TrimRight(sc.Text(), "\r"):
			case <-done:
				return
			}
		}
		_ = cmd.Wait()
	}()
	s.cmd, s.in, s.lines, s.done = cmd, in, lines, done
	return nil
}

func (s *lineServer) stop() {
	if s.cmd == nil {
		return
	}
	close(s.done)
	_ = s.in.Close()
	_ = s.cmd.Process.Kill()
	s.cmd = nil
}

// Close stops the helper.
func (s *lineServer) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
}

// ask sends one request and waits up to timeout for its answer.
func (s *lineServer) ask(req string, timeout time.Duration) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		if err := s.start(); err != nil {
			return "", err
		}
	}
	if _, err := io.WriteString(s.in, req+"\n"); err != nil {
		s.stop()
		return "", fmt.Errorf("ocr: helper: %w", err)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var got []string
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				s.stop()
				return "", errors.New("ocr: helper exited")
			}
			if l != recordEnd {
				got = append(got, l)
				continue
			}
			text := strings.TrimSpace(strings.Join(got, "\n"))
			if msg, failed := strings.CutPrefix(text, "!ERR "); failed {
				return "", errRead{msg}
			}
			return text, nil
		case <-timer.C:
			s.stop()
			return "", fmt.Errorf("ocr: helper gave no answer in %s", timeout)
		}
	}
}
