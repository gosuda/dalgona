//go:build unix

package e2e

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/llmstub"
)

func TestDeclinedCommandNeverRuns(t *testing.T) {
	const fixture = "testdata/declined_command.json"
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	script, err := llmstub.Parse(fixture, raw)
	if err != nil {
		t.Fatal(err)
	}
	stub := httptest.NewServer(llmstub.NewHandler(script, llmstub.Options{Key: ptyStubKey}))
	t.Cleanup(stub.Close)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: buildPTYBinaries(t), baseURL: stub.URL + "/v1", wsDir: ws,
		term: "xterm-256color", cols: 120, rows: 36,
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	marker := filepath.Join(ws, "marker")
	answerMarkerRequest(t, s, "write marker", "n", "First request finished.")
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected absent marker after decline, lstat error = %v", err)
	}
	answerMarkerRequest(t, s, "retry marker", "y", "Second request finished.")
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exit code = %d", code)
	}
	assertMarkerDeclined(t, exportMarkerThread(t, s))
	if got, err := os.ReadFile(marker); err != nil || string(got) != "ran\n" {
		t.Fatalf("approved command must run exactly once: marker = %q, err = %v", got, err)
	}
}

func answerMarkerRequest(t *testing.T, s *ptySession, prompt, key, reply string) {
	t.Helper()
	s.sendInput(t, prompt+"\r")
	s.waitUntil(t, "armed marker command", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "Approval · Run command", "echo ran >> marker", "y accept · a accept for thread", "n decline")
	})
	s.sendInput(t, key)
	s.waitUntil(t, reply, ptyWaitTimeout, func(history, screen, _ string) bool {
		return (strings.Contains(history, reply) || strings.Contains(screen, reply)) && !strings.Contains(screen, "Working")
	})
}

func exportMarkerThread(t *testing.T, s *ptySession) []byte {
	t.Helper()
	var home string
	for _, pair := range s.cmd.Env {
		if value, ok := strings.CutPrefix(pair, "DAL_HOME="); ok {
			home = value
		}
	}
	journals, err := filepath.Glob(filepath.Join(home, "sessions", "*", "journal.jsonl"))
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected one session journal, got %v, err = %v", journals, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), ptyWaitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cmd.Path, "export", "--format", "json", filepath.Base(filepath.Dir(journals[0])))
	cmd.Dir, cmd.Env = s.cmd.Dir, s.cmd.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dal export: %v: %s", err, out)
	}
	return out
}

type exportedItem struct {
	Type             string `json:"type"`
	Command          string `json:"command"`
	Status           string `json:"status"`
	AggregatedOutput string `json:"aggregatedOutput"`
}

func assertMarkerDeclined(t *testing.T, out []byte) {
	t.Helper()
	var thread struct {
		Turns []struct {
			Status string         `json:"status"`
			Items  []exportedItem `json:"items"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(out, &thread); err != nil {
		t.Fatalf("decode export: %v: %s", err, out)
	}
	if len(thread.Turns) != 2 || thread.Turns[0].Status != "completed" {
		t.Fatalf("expected two turns with the first completed: %s", out)
	}
	want := exportedItem{Type: "commandExecution", Command: "echo ran >> marker", Status: "declined", AggregatedOutput: "declined by user"}
	commands := 0
	for _, item := range thread.Turns[0].Items {
		if item.Type != "commandExecution" {
			continue
		}
		commands++
		if item != want {
			t.Fatalf("expected decline reason only, got %+v", item)
		}
	}
	if commands != 1 {
		t.Fatalf("expected one command in export: %s", out)
	}
}
