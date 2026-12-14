//go:build unix

package e2e

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestSettingReachesAgentAndSurvivesRestart(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := startLLMStubProcess(t, bin)
	home := t.TempDir()
	config := fmt.Sprintf("model = \"local/qwen-test\"\n[providers.local]\nbase_url = %q\napi_key_env = \"LOCAL_LLM_KEY\"\n[models.\"local/qwen-test\"]\ncontext_window = 32000\n", stub.baseURL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := ptyLaunchOpts{
		bin: bin, baseURL: stub.baseURL, wsDir: newPTYWorkspace(t), term: "xterm-256color",
		cols: 120, rows: 40, extraEnv: []string{"HOME=" + home, "DAL_HOME=" + home},
	}
	s := startPTYSession(t, opts)
	waitForStartupDock(t, s, filepath.Base(opts.wsDir), int(opts.rows))
	checkModePrompt(t, s, stub.recordPath, 1)
	s.sendInput(t, "/settings\r")
	s.waitUntil(t, "default tool mode", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "Tool mode", "eval-first", "Enter save")
	})
	s.sendInput(t, strings.Repeat("\x1b[B", 5)+"\x1b[C")
	s.waitUntil(t, "preview eval-only", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "eval-only")
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "panel closed", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "settings saved") && !strings.Contains(screen, "Enter save")
	})
	settings, err := os.ReadFile(filepath.Join(home, "settings.toml"))
	if err != nil || !regexp.MustCompile(`(?m)^tool_mode\s*=\s*["']eval-only["']\s*$`).Match(settings) {
		t.Fatalf("want persisted tool_mode=eval-only, got %q (%v)", settings, err)
	}
	checkModePrompt(t, s, stub.recordPath, 2)
	exitModeSession(t, s)
	s = startPTYSession(t, opts)
	waitForStartupDock(t, s, filepath.Base(opts.wsDir), int(opts.rows))
	checkModePrompt(t, s, stub.recordPath, 3)
	exitModeSession(t, s)
}

func exitModeSession(t *testing.T, s *ptySession) {
	t.Helper()
	s.sendInput(t, "/exit\r")
	if code := s.waitExit(t); code != 0 {
		t.Fatalf("/exit returned %d, want 0", code)
	}
}

func checkModePrompt(t *testing.T, s *ptySession, path string, turn int) {
	t.Helper()
	prompt, reply := "hello", "Hello from pty e2e."
	if turn == 2 {
		prompt, reply = "also note steered", "Approved and steered cleanly."
	}
	s.sendInput(t, prompt+"\r")
	s.waitUntil(t, reply, ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, reply)
	})
	names := recordedModeTools(t, path, turn)
	if turn == 1 {
		if !slices.Contains(names, "exec") || !slices.Contains(names, "read") || !slices.Contains(names, "eval") {
			t.Fatalf("default tools missing exec, read or eval: %v", names)
		}
		return
	}
	if !slices.Equal(names, []string{"ask", "eval"}) {
		t.Fatalf("request %d: want eval-only tools, got %v", turn, names)
	}
}

func recordedModeTools(t *testing.T, path string, turn int) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) != turn {
		t.Fatalf("got %d model requests, want %d", len(lines), turn)
	}
	var record struct {
		Body struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		} `json:"body"`
	}
	if err := json.Unmarshal(lines[turn-1], &record); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range record.Body.Tools {
		names = append(names, tool.Function.Name)
	}
	slices.Sort(names)
	return names
}
