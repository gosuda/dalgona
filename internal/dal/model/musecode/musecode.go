package musecode

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/config"
)

const (
	DefaultBaseURL         = "https://api.meta.ai/v1"
	apiKeyEnv              = "META_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	toolNamePrefix         = "_"
	maxAttestedToolNameLen = 63
	guidanceBillingURL     = "https://muse.meta.ai"
)

type Config struct {
	BaseURL        string
	Product        config.Product
	APIKey         func(context.Context) (string, error)
	Client         *http.Client
	Retry          model.RetryOptions
	ContextWindows map[string]int
}

type Provider struct {
	openai         *openai.Provider
	contextWindows map[string]int
	loginHint      string
}

func New(cfg Config) *Provider {
	baseURL := strings.TrimRight(cmp.Or(cfg.BaseURL, DefaultBaseURL), "/")
	loginHint := "run " + string(cmp.Or(cfg.Product, config.ProductDal)) + " login muse-code or set META_API_KEY"
	keyFn := cfg.APIKey
	if keyFn == nil {
		keyFn = func(ctx context.Context) (string, error) { return apiKeyFromEnv(ctx, loginHint) }
	}
	return &Provider{
		openai: openai.New(openai.Config{
			ProviderID:         "muse-code",
			BaseURL:            baseURL,
			APIKey:             keyFn,
			Client:             cfg.Client,
			Retry:              cfg.Retry,
			ContextWindows:     cfg.ContextWindows,
			DisableCustomTools: true,
			OmitToolChoice:     true,
		}),
		contextWindows: cfg.ContextWindows,
		loginHint:      loginHint,
	}
}

func apiKeyFromEnv(ctx context.Context, loginHint string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := os.Getenv(apiKeyEnv)
	if key == "" {
		return "", errors.New("META_API_KEY is not set; " + loginHint)
	}
	return key, nil
}

func (p *Provider) SendsImages() bool { return true }

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	return p.openai.SearchResponses(ctx, id, query, openai.SearchTool{Type: "web_search", Include: "web_search_call.results"})
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	outbound, unprefix := prefixRequest(req)
	inner, err := p.openai.Stream(ctx, outbound)
	if err != nil {
		return nil, err
	}
	return newAttestationStream(inner, unprefix, p.loginHint), nil
}

func (p *Provider) Models(ctx context.Context) ([]model.Model, error) {
	listed, err := p.openai.Models(ctx)
	if err != nil {
		return nil, enrichError(err, 0, nil, p.loginHint)
	}
	return mergeKnownModels(listed, p.contextWindows), nil
}

func prefixRequest(req model.Request) (model.Request, map[string]string) {
	if len(req.Tools) == 0 {
		return req, nil
	}
	tools := make([]model.Tool, len(req.Tools))
	unprefix := make(map[string]string, len(req.Tools))
	renamed := make(map[string]string, len(req.Tools))
	for i, tool := range req.Tools {
		if len(tool.Name) <= maxAttestedToolNameLen {
			wireName := toolNamePrefix + tool.Name
			unprefix[wireName] = tool.Name
			renamed[tool.Name] = wireName
			tool.Name = wireName
		}
		tools[i] = tool
	}
	req.Tools = tools
	if len(renamed) > 0 && len(req.Messages) > 0 {
		req.Messages = prefixMessageCalls(req.Messages, renamed)
	}
	return req, unprefix
}

func prefixMessageCalls(messages []model.Message, renamed map[string]string) []model.Message {
	cloned := slices.Clone(messages)
	for i := range cloned {
		if len(cloned[i].ToolCalls) == 0 {
			continue
		}
		calls := slices.Clone(cloned[i].ToolCalls)
		for j := range calls {
			if wireName, ok := renamed[calls[j].Name]; ok {
				calls[j].Name = wireName
			}
		}
		cloned[i].ToolCalls = calls
	}
	return cloned
}

type attestationStream struct {
	inner     model.Stream
	events    chan model.Event
	unprefix  map[string]string
	loginHint string
	closing   chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newAttestationStream(inner model.Stream, unprefix map[string]string, loginHint string) *attestationStream {
	s := &attestationStream{
		inner:     inner,
		events:    make(chan model.Event, 64),
		unprefix:  unprefix,
		loginHint: loginHint,
		closing:   make(chan struct{}),
		done:      make(chan struct{}),
	}
	go s.pump()
	return s
}

func (s *attestationStream) pump() {
	defer close(s.done)
	defer close(s.events)
	for event := range s.inner.Events() {
		transformed := s.transform(event)
		select {
		case s.events <- transformed:
		case <-s.closing:
			return
		}
	}
}

func (s *attestationStream) transform(event model.Event) model.Event {
	switch value := event.(type) {
	case model.ToolCall:
		if orig, ok := s.unprefix[value.Name]; ok {
			value.Name = orig
		}
		return value
	case model.Error:
		value.Err = enrichError(value.Err, value.Status, value.Body, s.loginHint)
		if value.Err != nil {
			value.Message = value.Err.Error()
		}
		return value
	default:
		return event
	}
}

func (s *attestationStream) Next(ctx context.Context) (model.Event, error) {
	select {
	case event, ok := <-s.events:
		if !ok {
			if err := s.inner.Err(); err != nil {
				return nil, err
			}
			return nil, io.EOF
		}
		return event, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *attestationStream) Events() <-chan model.Event { return s.events }
func (s *attestationStream) Err() error                 { return s.inner.Err() }

func (s *attestationStream) Close() error {
	s.closeOnce.Do(func() { close(s.closing) })
	err := s.inner.Close()
	<-s.done
	return err
}

func enrichError(err error, status int, body []byte, guidanceLoginHint string) error {
	if err == nil {
		return nil
	}
	detail := strings.ToLower(err.Error() + " " + string(body))
	if isSubscriptionError(status, detail) {
		actionURL := extractActionURL(body)
		if actionURL == "" {
			actionURL = guidanceBillingURL
		}
		return fmt.Errorf("muse-code: active Muse Code subscription is required (complete or renew subscription at %s, then %s): %w", actionURL, guidanceLoginHint, err)
	}
	if status == http.StatusForbidden && strings.Contains(detail, "client_attestation_denied") {
		return fmt.Errorf("muse-code: Meta rejected unattested tool request (client_attestation_denied; %s): %w", guidanceLoginHint, err)
	}
	if status == http.StatusUnauthorized || strings.Contains(detail, "status 401") || strings.Contains(detail, "http 401") {
		return fmt.Errorf("muse-code: authentication failed (%s): %w", guidanceLoginHint, err)
	}
	return err
}

func isSubscriptionError(status int, lowerDetail string) bool {
	if status == http.StatusPaymentRequired || strings.Contains(lowerDetail, "status 402") || strings.Contains(lowerDetail, "http 402") {
		return true
	}
	markers := [...]string{
		"subscription",
		"is_subs_active",
		"require_payment",
		"plan_expired",
		"billing",
		"not_subscribed",
		"no active",
		"inactive",
		"action_url",
		"entitlement",
	}
	for _, marker := range markers {
		if strings.Contains(lowerDetail, marker) {
			return true
		}
	}
	return false
}

func extractActionURL(body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(body))
	var found string
	_ = model.ReadObjectFields(decoder, func(key string) error {
		switch key {
		case "action_url", "require_payment_action_url":
			value, err := model.ReadString(decoder)
			if err == nil && strings.TrimSpace(value) != "" && found == "" {
				found = strings.TrimSpace(value)
			}
			return err
		case "error":
			return readNestedActionURL(decoder, &found)
		default:
			return decoder.SkipValue()
		}
	})
	return found
}

func readNestedActionURL(decoder *jsontext.Decoder, found *string) error {
	if decoder.PeekKind() != '{' {
		return decoder.SkipValue()
	}
	return model.ReadObjectFields(decoder, func(key string) error {
		if key != "action_url" && key != "require_payment_action_url" {
			return decoder.SkipValue()
		}
		value, err := model.ReadString(decoder)
		if err == nil && strings.TrimSpace(value) != "" && *found == "" {
			*found = strings.TrimSpace(value)
		}
		return err
	})
}
