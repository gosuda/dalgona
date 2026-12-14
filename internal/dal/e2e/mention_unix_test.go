//go:build unix

package e2e

import (
	"bytes"
	json "encoding/json/v2"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/llmstub"
)

func TestPTYRepeatedMissingModelShowsOneNoticeAndSendsTextWithResolvedRole(t *testing.T) {
	const text = "@default @local/missing @local/missing compare these"
	const answer = "Mention received."
	var record bytes.Buffer
	stub := httptest.NewServer(llmstub.NewHandler(llmstub.Script{
		Models: []llmstub.Model{{ID: "qwen-test", ContextLength: 32000}},
		Turns: []llmstub.Turn{{
			When:  llmstub.When{User: "compare these"},
			Steps: []llmstub.Step{{Text: answer}, {Finish: "stop"}},
		}},
	}, llmstub.Options{Key: ptyStubKey, Record: &record}))
	t.Cleanup(stub.Close)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: buildPTYBinaries(t), baseURL: stub.URL + "/v1", wsDir: ws,
		term: "xterm-256color", cols: 120, rows: 36, extraEnv: []string{"DALGONA_HOME=" + t.TempDir()},
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.sendInput(t, text+"\r")
	s.waitUntil(t, "mention answer", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, answer)
	})
	history, screen, _ := s.snapshot()
	if got := strings.Count(history+"\n"+screen, "@local/missing is not in the model catalog"); got != 1 {
		t.Errorf("got %d missing model notices, want one:\n%s\n%s", got, history, screen)
	}
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exited with %d", code)
	}
	stub.Close()
	var request struct {
		Body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		} `json:"body"`
	}
	if err := json.Unmarshal(record.Bytes(), &request); err != nil {
		t.Fatal(err)
	}
	messages := request.Body.Messages
	if len(messages) == 0 || !containsAll(messages[len(messages)-1].Content, text, `<model-mention ids="local/qwen-test" `) {
		t.Fatalf("provider did not receive original text and resolved default: %s", record.String())
	}
}
