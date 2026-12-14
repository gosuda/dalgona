package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/antigravity"
	"github.com/gosuda/dalgona/internal/dal/model/copilot"
	"github.com/gosuda/dalgona/internal/dal/model/zai"
)

func TestProviderFailureIdentity(t *testing.T) {
	for id, models := range map[string][]string{
		"minimax":     {"MiniMax-M4", "MiniMax-M2-lightning"},
		"commandcode": {"claude-sonnet", "gpt-5.4", "other"},
		"opencode-go": {"claude-sonnet", "gemini-pro", "gpt-5.6-luna", "other"},
		"deepseek":    {"deepseek-chat"},
		"kimi":        {"kimi-k2"},
		"moonshot":    {"moonshot-v1"},
		"qwen":        {"qwen-max"},
		"openrouter":  {"other"},
		"xai":         {"grok-4"},
		"chatgpt":     {"gpt-5.4"},
		"muse-code":   {"muse-spark"},
		"copilot":     {"gpt-4o"},
		"zai":         {"glm-5", "glm-5.3-flash"},
		"antigravity": {"gemini-pro"},
		"custom":      {config.WireAnthropicMessages, config.WireOpenAIResponses, config.WireChatCompletions},
	} {
		for _, name := range models {
			for _, status := range []int{429, 401, 200} {
				t.Run(fmt.Sprintf("%s/%s/%d", id, name, status), func(t *testing.T) {
					checkProviderFailure(t, id, name, status)
				})
			}
		}
	}
}

func checkProviderFailure(t *testing.T, id, name string, status int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"token":"stub","expires_at":4102444800}`)
			return
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"message\":\"denied\"}}\n\n")
			return
		}
		fmt.Fprint(w, `{"error":{"type":"rate_limit_error","message":"Token Plan usage limit reached"}}`)
	}))
	defer server.Close()
	provider := failureProvider(t, id, name, server.URL)
	stream, err := provider.Stream(t.Context(), model.Request{Model: name, Messages: []model.Message{{Role: "user", Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for event := range stream.Events() {
		failure, ok := event.(model.Error)
		if ok {
			checkFailureEvent(t, failure, id, status)
			return
		}
	}
	t.Fatalf("missing provider failure: %v", stream.Err())
}

func checkFailureEvent(t *testing.T, failure model.Error, id string, status int) {
	t.Helper()
	if failure.Status != status || !strings.HasPrefix(failure.Message, id+": ") || failure.Message != failure.Err.Error() {
		t.Fatalf("got %d %q (%v)", failure.Status, failure.Message, failure.Err)
	}
	for _, codec := range []string{"anthropic", "openai", "chatcompat", "google"} {
		if strings.Contains(failure.Message, codec+": ") {
			t.Errorf("exposed adapter: %s", failure.Message)
		}
	}
	checkFailureDetail(t, failure, id, status)
}

func checkFailureDetail(t *testing.T, failure model.Error, id string, status int) {
	t.Helper()
	if status != http.StatusOK {
		httpErr, ok := errors.AsType[*model.HTTPError](failure.Err)
		if !ok || httpErr.Status != status || !strings.Contains(failure.Message, "Token Plan") || !strings.HasPrefix(httpErr.Error(), id+": ") {
			t.Errorf("lost HTTP failure: %v", failure.Err)
		}
	}
	if status == http.StatusOK && !strings.Contains(failure.Message, "denied") {
		t.Errorf("lost SSE failure: %v", failure.Err)
	}
}

func failureProvider(t *testing.T, id, name, url string) model.Provider {
	t.Helper()
	key := func(context.Context) (string, error) { return "stub", nil }
	retry := model.DefaultRetryOptions()
	retry.Sleep = func(context.Context, time.Duration) error { return nil }
	switch id {
	case "copilot":
		return copilot.New(copilot.Config{Token: key, BaseURL: url, TokenURL: url + "/token", Retry: retry})
	case "zai":
		return zai.New(zai.Config{APIKey: key, AnthropicBaseURL: url, CodingBaseURL: url, Retry: retry})
	case "antigravity":
		return antigravity.New(antigravity.Config{Token: key, Project: "stub", BaseURL: url, Retry: retry})
	}
	spec := providerBuildSpec{id: id, creds: &credentials{baseURLs: map[string]string{id: url}}, retry: retry, lease: &pool.Lease{Bearer: "stub"}}
	spec.lease.Credential.Account = "stub"
	if id == "custom" {
		spec.cfg.Providers = map[string]config.ProviderSpec{id: {Wire: name, BaseURL: url}}
	}
	provider, err := buildProvider(spec)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}
