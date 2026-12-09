package app

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type applyRecorder struct {
	mu     sync.Mutex
	models []string
	bodies []string
	reply  func(turn int) string
}

func (a *applyRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	a.models = append(a.models, req.Model)
	a.bodies = append(a.bodies, string(body))
	turn := len(a.models)
	a.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, a.reply(turn))
}

func (a *applyRecorder) seen() ([]string, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.models...), append([]string(nil), a.bodies...)
}

const applyToolCallSSE = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"function\":{\"name\":\"replace\",\"arguments\":\"{\\\"old_string\\\":\\\"mode = a\\\",\\\"new_string\\\":\\\"mode = b\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"

const applyDoneSSE = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"DONE\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"

func scriptedApply(turn int) string {
	if turn == 1 {
		return applyToolCallSSE
	}
	return applyDoneSSE
}

type magicHost struct {
	cfg      config.Config
	host     *agent.Host
	recorder *applyRecorder
	creds    *credentials
	roles    *roleResolver
}

func newMagicHost(t *testing.T, smol string) magicHost {
	t.Helper()
	clearProviderKeys(t)
	recorder := &applyRecorder{reply: scriptedApply}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("LOCAL_KEY", "local-secret")
	cfg := config.Config{
		Home:      home,
		Product:   config.ProductDalgona,
		Roles:     config.RolesConfig{Smol: smol},
		EditStyle: config.EditStyleSpec{Default: "magic"},
		ApprovalDecider: config.ApprovalDeciderConfig{
			Threshold: 0.9,
			Decider:   "llm:local/judge",
		},
		Providers: map[string]config.ProviderSpec{"local": {BaseURL: server.URL, APIKeyEnv: "LOCAL_KEY"}},
	}
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDalgona, Cwd: t.TempDir(), Config: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	store, err := auth.NewWithPatterns(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	roles := &roleResolver{}
	roles.set(host)
	return magicHost{cfg: cfg, host: host, recorder: recorder, creds: newCredentials(store, cfg.Product, nil), roles: roles}
}

func (h magicHost) runMagic(t *testing.T, completer patch.MagicCompleter, threadModel string) (string, error) {
	t.Helper()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "conf.txt"), []byte("token = x\nmode = a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local, err := runner.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	env := tool.Env{Runner: local, Cwd: cwd, Snapshots: snapshot.New()}
	editor := patch.New("magic", patch.WithMagicCompleter(completer), patch.WithThreadModel(threadModel))
	input, _ := jsontext.AppendQuote(nil, "# conf.txt\n- set mode to b")
	_, err = editor.Run(t.Context(), tool.Call{ID: "call", Args: jsontext.Value(`{"input":` + string(input) + `}`)}, env)
	data, readErr := os.ReadFile(filepath.Join(cwd, "conf.txt"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), err
}

func TestMagicCompleterUsesConfiguredSmolRole(t *testing.T) {
	h := newMagicHost(t, "local/apply-small")
	completer := newMagicCompleter(h.cfg, h.creds, h.roles)
	got, err := h.runMagic(t, completer, "local/working-model")
	if err != nil {
		t.Fatal(err)
	}
	if got != "token = x\nmode = b\n" {
		t.Fatalf("file = %q", got)
	}
	models, bodies := h.recorder.seen()
	if len(models) != 2 || models[0] != "apply-small" || models[1] != "apply-small" {
		t.Fatalf("apply models = %v, want apply-small twice", models)
	}
	if !strings.Contains(bodies[0], `"name":"replace"`) || !strings.Contains(bodies[0], "set mode to b") {
		t.Fatalf("first request lacks the apply tools or the change: %s", bodies[0])
	}
	if !strings.Contains(bodies[1], `"tool_call_id":"call-1"`) {
		t.Fatalf("second request lacks the tool result: %s", bodies[1])
	}
}

func TestMagicCompleterFallsBackToThreadModel(t *testing.T) {
	h := newMagicHost(t, "")
	completer := newMagicCompleter(h.cfg, h.creds, h.roles)
	got, err := h.runMagic(t, completer, "local/working-model")
	if err != nil {
		t.Fatal(err)
	}
	if got != "token = x\nmode = b\n" {
		t.Fatalf("file = %q", got)
	}
	if models, _ := h.recorder.seen(); len(models) == 0 || models[0] != "working-model" {
		t.Fatalf("apply models = %v, want the thread model working-model", models)
	}
}

func TestMagicCompleterReportsUnknownProvider(t *testing.T) {
	h := newMagicHost(t, "missing/apply-small")
	completer := newMagicCompleter(h.cfg, h.creds, h.roles)
	got, err := h.runMagic(t, completer, "local/working-model")
	if err == nil || !strings.Contains(err.Error(), "magic model missing/apply-small: unknown provider missing") {
		t.Fatalf("error = %v, want unknown provider", err)
	}
	if got != "token = x\nmode = a\n" {
		t.Fatalf("failed edit wrote %q", got)
	}
	if models, _ := h.recorder.seen(); len(models) != 0 {
		t.Fatalf("unknown provider still reached the server: %v", models)
	}
}

func TestMagicCompleterWithoutHostOrModelFailsClearly(t *testing.T) {
	completer := newMagicCompleter(config.Config{}, nil, &roleResolver{})
	_, err := completer.Complete(t.Context(), "local/working-model", "", model.Request{})
	if err == nil || !strings.Contains(err.Error(), "host is not ready") {
		t.Fatalf("no host = %v", err)
	}
	completer = newMagicCompleter(config.Config{}, nil, nil)
	_, err = completer.Complete(t.Context(), "", "", model.Request{})
	if err == nil || !strings.Contains(err.Error(), "no apply model is configured") {
		t.Fatalf("no model = %v", err)
	}
}

func TestToolSetWiresMagicCompleterAndRefusesWithoutIt(t *testing.T) {
	cfg := config.Config{EditStyle: config.EditStyleSpec{Default: "magic"}}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := localEnv(t, cwd)
	input, _ := jsontext.AppendQuote(nil, "# a.txt\n- make it two")
	call := tool.Call{ID: "c", Args: jsontext.Value(`{"input":` + string(input) + `}`)}
	none := func(context.Context, string) []tool.Tool { return nil }

	_, err := patchTool(t, buildTools(t, toolSet(cfg, none), cwd)).Run(t.Context(), call, env)
	if err == nil || !strings.Contains(err.Error(), "MagicCompleter") {
		t.Fatalf("magic without completer = %v, want refusal", err)
	}

	fake := &modelRecordingCompleter{}
	if _, err := patchTool(t, buildTools(t, toolSet(cfg, none, patch.WithMagicCompleter(fake)), cwd)).Run(t.Context(), call, env); err != nil {
		t.Fatal(err)
	}
	if fake.threadModel != "local/m" {
		t.Fatalf("completer thread model = %q, want local/m", fake.threadModel)
	}
	if data, _ := os.ReadFile(filepath.Join(cwd, "a.txt")); string(data) != "two\n" {
		t.Fatalf("file = %q", data)
	}
}

func TestMagicCompleterContextWindowUsesModelSpec(t *testing.T) {
	cfg := config.Config{
		Roles:  config.RolesConfig{Smol: "local/apply-small"},
		Models: map[string]config.ModelSpec{"local/apply-small": {ContextWindow: 65536}},
	}
	completer := newMagicCompleter(cfg, nil, nil)
	if got := completer.ContextWindow(t.Context(), "local/working-model"); got != 65536 {
		t.Fatalf("ContextWindow = %d, want 65536", got)
	}
}

func localEnv(t *testing.T, cwd string) tool.Env {
	t.Helper()
	local, err := runner.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	return tool.Env{Runner: local, Cwd: cwd, Snapshots: snapshot.New()}
}

func buildTools(t *testing.T, set agent.ToolSet, cwd string) []tool.Tool {
	t.Helper()
	tools, err := set(t.Context(), "local/m", cwd)
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func patchTool(t *testing.T, tools []tool.Tool) tool.Tool {
	t.Helper()
	for _, item := range tools {
		if item.Spec().Name == "patch" {
			return item
		}
	}
	t.Fatal("tool set has no patch tool")
	return nil
}

type modelRecordingCompleter struct {
	threadModel string
	turn        int
}

func (m *modelRecordingCompleter) Complete(_ context.Context, threadModel, _ string, _ model.Request) (patch.MagicResponse, error) {
	m.threadModel = threadModel
	m.turn++
	if m.turn == 1 {
		return patch.MagicResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{
			ID: "r1", Name: "replace", Args: jsontext.Value(`{"old_string":"one","new_string":"two"}`),
		}}}}, nil
	}
	if m.turn == 2 {
		return patch.MagicResponse{Message: model.Message{Role: "assistant", Text: "DONE"}}, nil
	}
	return patch.MagicResponse{}, errors.New("unexpected extra turn")
}
