//go:build unix

package e2e

import (
	"bytes"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClearKeepsThreadNewStartsAnother(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: bin, baseURL: stub.baseURL, wsDir: ws, term: "xterm-256color", cols: 120, rows: 36,
		extraEnv: []string{"DALGONA_HOME=" + t.TempDir()},
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	const seed = "also note steered"
	threadStep(t, s, seed, "Approved and steered cleanly.")
	home, first := notesSession(t, s)
	threadStep(t, s, "/clear", "Clear the model context?")
	threadStep(t, s, "", "context cleared; thread history kept")
	threadStep(t, s, "hello", "Hello from pty e2e.")
	if _, id := notesSession(t, s); id != first {
		t.Fatalf("/clear moved from %s to %s", first, id)
	}
	assertClearedRequest(t, stub.recordPath)
	before := threadJournal(t, home, first, seed, "hello")
	threadStep(t, s, "/new", "Start a new thread?")
	threadStep(t, s, "", "started ")
	threadStep(t, s, "show diagrams", "Diagrams ready.")
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exited with code %d", code)
	}
	entries, err := os.ReadDir(filepath.Join(home, "sessions"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("/new: want two threads, got %v: %v", entries, err)
	}
	for _, entry := range entries {
		if entry.Name() != first {
			threadJournal(t, home, entry.Name(), "show diagrams")
		}
	}
	if after := threadJournal(t, home, first, seed, "hello"); !bytes.Equal(after, before) {
		t.Fatalf("/new changed the journal for %s", first)
	}
}

func threadStep(t *testing.T, s *ptySession, input, want string) {
	t.Helper()
	if input == "" {
		s.waitSettled(t, 500*time.Millisecond, ptyWaitTimeout)
	}
	history, screen, _ := s.snapshot()
	count := strings.Count(history+screen, want)
	s.sendInput(t, input+"\r")
	s.waitUntil(t, want, ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Count(history+screen, want) > count
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
}

func threadJournal(t *testing.T, home, id string, want ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "sessions", id, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	var completed int
	for line := range bytes.Lines(data) {
		var record struct {
			Event struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"ev"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		switch record.Event.Type {
		case "user.message":
			prompts = append(prompts, record.Event.Text)
		case "turn.completed":
			completed++
		}
	}
	if !slices.Equal(prompts, want) || completed != len(want) {
		t.Fatalf("thread %s: got prompts %q and %d completions, want completed turns %q", id, prompts, completed, want)
	}
	return data
}

func assertClearedRequest(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) != 2 || !containsAll(string(lines[0]), `"turn":"t-exec-steered"`, "also note steered") {
		t.Fatalf("expected seed and hello requests:\n%s", raw)
	}
	assertHelloOnly(t, lines[1])
}

func assertHelloOnly(t *testing.T, line []byte) {
	t.Helper()
	var request struct {
		Body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		} `json:"body"`
	}
	if err := json.Unmarshal(line, &request); err != nil {
		t.Fatal(err)
	}
	messages := request.Body.Messages
	for len(messages) > 0 && messages[0].Role == "system" {
		messages = messages[1:]
	}
	if len(messages) != 1 || messages[0].Role != "user" || messages[0].Content != "hello" || bytes.Contains(line, []byte("steered")) {
		t.Fatalf("expected only hello after /clear, got %v", messages)
	}
}
