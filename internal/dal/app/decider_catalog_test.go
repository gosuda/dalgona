package app

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	model "github.com/gosuda/dalgona/llm"
)

type judgeCatalog struct {
	models    string
	answers   []string
	cancel    context.CancelCauseFunc
	configure func(*config.Config)
	mu        sync.Mutex
	asked     []string
	listed    bool
}

func (c *judgeCatalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/models" {
		c.mu.Lock()
		c.listed = true
		c.mu.Unlock()
		_, _ = io.WriteString(w, c.models)
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.asked = append(c.asked, req.Model)
	c.mu.Unlock()
	if c.cancel != nil {
		c.cancel(errJudgeInterrupted)
	}
	if !slices.Contains(c.answers, req.Model) {
		http.Error(w, "not available", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	name := "reversible"
	if req.Model == "probe" {
		name = "check"
	}
	_, _ = fmt.Fprintf(
		w,
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"%s\\\":0.25}\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		name,
	)
}

func (c *judgeCatalog) requireRequests(t *testing.T, listed bool, asked ...string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listed != listed || !slices.Equal(c.asked, asked) {
		t.Fatalf("catalog queried = %v, judges asked = %q, want %v and %q", c.listed, c.asked, listed, asked)
	}
}

func (c *judgeCatalog) judges(t *testing.T, primary, smol string) *judges {
	t.Helper()
	clearProviderKeys(t)
	server := httptest.NewServer(c)
	t.Cleanup(server.Close)
	t.Setenv("LOCAL_JUDGE_KEY", "local-test")
	cfg := config.Config{
		Home: t.TempDir(), Product: config.ProductDalgona, Model: "local/workhorse",
		Roles:           config.RolesConfig{Smol: smol},
		ApprovalDecider: config.ApprovalDeciderConfig{Decider: primary, Threshold: 0.9},
		Providers:       map[string]config.ProviderSpec{"local": {BaseURL: server.URL, APIKeyEnv: "LOCAL_JUDGE_KEY"}},
	}
	if c.configure != nil {
		c.configure(&cfg)
	}
	host, closeHost, err := NewHost(t.Context(), Options{Config: &cfg, Product: cfg.Product, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := closeHost(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	roles := &roleResolver{}
	roles.set(host)
	creds := newCredentials(host.Auth(), cfg.Product, nil)
	t.Cleanup(creds.close)
	j, err := newJudges(t.Context(), cfg, creds, roles)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

const openRouterJudge = "decisions:openrouter/typesafe/jev-1.14"

func TestJudgeUsesPresetSmolBeforeItsFallbacks(t *testing.T) {
	catalog := &judgeCatalog{answers: []string{"preset", "second"}, configure: reviewTier}
	j := catalog.judges(t, openRouterJudge, "")
	got, err := askJudge(t, t.Context(), j, "")
	if err != nil || got.Model != "local/preset" || !strings.HasPrefix(got.Fallback, openRouterJudge+":") {
		t.Fatalf("preset answer = %+v, %v", got, err)
	}
	catalog.requireRequests(t, false, "preset")
}

func TestDeciderDeclinesWithoutAnOfferedSmol(t *testing.T) {
	catalog := &judgeCatalog{
		models:  `{"data":[{"id":"workhorse"},{"id":"remember"},{"id":"lunar"},{"id":"not-haiku"}]}`,
		answers: []string{"workhorse", "remember", "lunar", "not-haiku"},
	}
	j := catalog.judges(t, openRouterJudge, "")
	got, err := j.decider().Decide(t.Context(), agent.Action{Tool: "exec"})
	if err != nil || got.Allow || got.Scores != nil || got.By != "decider:openrouter/typesafe/jev-1.14" {
		t.Fatalf("exhausted decision = %+v, %v", got, err)
	}
	catalog.requireRequests(t, false)
}

var errJudgeInterrupted = errors.New("judge interrupted")

func TestJudgeTierStopsOnCancellationAndExhaustion(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			catalog := &judgeCatalog{configure: reviewTier}
			if interrupt {
				catalog.cancel = cancel
			}
			j := catalog.judges(t, openRouterJudge, "")
			result, err := askJudge(t, ctx, j, "")
			if !errors.Is(err, auth.ErrNoCredential) || result.Model != "" || len(result.Answers) != 0 {
				t.Fatalf("missing Decisions credential or unexpected answer: %+v, %v", result, err)
			}
			if interrupt {
				requireInterruptedJudges(t, err, catalog)
				return
			}
			requireExhaustedJudges(t, err, catalog)
		})
	}
}

func requireInterruptedJudges(t *testing.T, err error, catalog *judgeCatalog) {
	t.Helper()
	if !errors.Is(err, errJudgeInterrupted) {
		t.Fatalf("lost parent cause: %v", err)
	}
	catalog.requireRequests(t, false, "preset")
}

func requireExhaustedJudges(t *testing.T, err error, catalog *judgeCatalog) {
	t.Helper()
	if httpErr, ok := errors.AsType[*model.HTTPError](err); !ok || httpErr.Status != http.StatusNotFound {
		t.Fatalf("lost provider error: %v", err)
	}
	catalog.requireRequests(t, false, "preset", "PRIMARY", "chosen", "second", "first", "unused")
}

func askJudge(t *testing.T, ctx context.Context, j *judges, override string) (decide.Result, error) {
	t.Helper()
	client, err := j.judge(ctx, override, "local/workhorse")
	if err != nil {
		t.Fatal(err)
	}
	return client.Ask(ctx, jsontext.Value(`{}`), map[string]decide.Question{"reversible": {Type: decide.TypeNoul}})
}

func TestLiveDecisionSettingsRespectJudgeOverridesAndAutoReset(t *testing.T) {
	catalog := &judgeCatalog{answers: []string{"chosen", "updated"}}
	j := catalog.judges(t, "llm:local/stale", "local/stale-smol")
	decider := j.decider()
	conn := decisionRPC(t, j.roles.current())
	if err := conn.Call(t.Context(), rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "llm:local/chosen"}, &rpc.DeciderListResponse{}); err != nil {
		t.Fatal(err)
	}
	requireChosenDecision(t, decider, "local/chosen")
	result, err := askJudge(t, t.Context(), j, "")
	if err != nil || result.Model != "local/chosen" || result.Fallback != "" {
		t.Fatalf("live judge = %+v, %v", result, err)
	}
	resetToSmol(t, conn, "local/updated")
	result, err = askJudge(t, t.Context(), j, "local/override")
	if err != nil || result.Model != "local/updated" || !strings.HasPrefix(result.Fallback, "llm:local/override:") {
		t.Fatalf("per-call judge = %+v, %v", result, err)
	}
	requireChosenDecision(t, decider, "local/updated")
	catalog.requireRequests(t, false, "chosen", "chosen", "override", "updated", "updated")
}

func decisionRPC(t *testing.T, host *agent.Host) *rpc.Conn {
	t.Helper()
	client, server := net.Pipe()
	var serving sync.WaitGroup
	serving.Go(func() { _ = rpcserver.ServeWith(t.Context(), server, host, rpcserver.ServeOptions{}) })
	t.Cleanup(serving.Wait)
	conn := rpc.Dial(t.Context(), client, nil)
	t.Cleanup(func() { _ = conn.Close() })
	init := rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: "dal", Version: "test"}}
	if err := conn.Initialize(t.Context(), init, &rpc.InitializeResult{}); err != nil {
		t.Fatal(err)
	}
	return conn
}

func resetToSmol(t *testing.T, conn *rpc.Conn, model string) {
	t.Helper()
	role := rpc.RoleSetParams{Scope: rpc.PresetScopeGlobal, Role: rpc.PresetRoleSmol, Model: model}
	if err := conn.Call(t.Context(), rpc.MethodRoleSet, role, &rpc.RoleSetResult{}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Call(t.Context(), rpc.MethodDeciderSet, rpc.DeciderSetParams{}, &rpc.DeciderListResponse{}); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionCheckProbesOnlyTheNamedModel(t *testing.T) {
	catalog := &judgeCatalog{answers: []string{"probe", "smol"}}
	j := catalog.judges(t, "llm:local/probe", "local/smol")
	conn := decisionRPC(t, j.roles.current())
	var result rpc.DeciderCheckResponse
	if err := conn.Call(t.Context(), rpc.MethodDeciderCheck, rpc.DeciderCheckParams{}, &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Model != "local/probe" || result.Error != nil {
		t.Fatalf("probe failed: %+v", result)
	}
	if err := conn.Call(t.Context(), rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: "llm:local/missing"}, &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Error == nil {
		t.Fatalf("missing model reported ready: %+v", result)
	}
	catalog.requireRequests(t, false, "probe", "missing")
}

func requireChosenDecision(t *testing.T, decider agent.Decider, want string) {
	t.Helper()
	got, err := decider.Decide(t.Context(), agent.Action{})
	if err != nil || got.Allow || got.By != "decider:"+want || strings.Contains(got.Reason, "fallback") {
		t.Fatalf("live decision = %+v, %v", got, err)
	}
}
