package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
)

type magicCompleter struct {
	cfg   config.Config
	creds *credentials
	roles *roleResolver
}

func newMagicCompleter(cfg config.Config, creds *credentials, roles *roleResolver) *magicCompleter {
	return &magicCompleter{cfg: cfg, creds: creds, roles: roles}
}

func (m *magicCompleter) Complete(ctx context.Context, threadModel, _ string, req model.Request) (patch.MagicResponse, error) {
	resolved, err := m.resolveModel(ctx, threadModel)
	if err != nil {
		return patch.MagicResponse{}, err
	}
	providerID, modelName, err := model.ParseModelID(resolved)
	if err != nil {
		return patch.MagicResponse{}, fmt.Errorf("magic model %s: %w", resolved, err)
	}
	if m.creds == nil {
		return patch.MagicResponse{}, fmt.Errorf("magic model %s: credentials are not configured", resolved)
	}
	registry, err := m.creds.registry(m.cfg, nil)
	if err != nil {
		return patch.MagicResponse{}, err
	}
	provider, ok := registry.Provider(providerID)
	if !ok {
		return patch.MagicResponse{}, fmt.Errorf("magic model %s: unknown provider %s", resolved, providerID)
	}
	streamReq := req
	streamReq.Model = modelName
	stream, err := provider.Stream(ctx, streamReq)
	if err != nil {
		return patch.MagicResponse{}, fmt.Errorf("magic model %s: %w", resolved, err)
	}
	return collectMagicResponse(ctx, resolved, stream)
}

func (m *magicCompleter) ContextWindow(ctx context.Context, threadModel string) int {
	resolved, err := m.resolveModel(ctx, threadModel)
	if err != nil {
		return 0
	}
	providerID, modelName, err := model.ParseModelID(resolved)
	if err != nil {
		return 0
	}
	if spec, ok := m.cfg.Models[resolved]; ok && spec.ContextWindow > 0 {
		return spec.ContextWindow
	}
	preset, _ := model.Capabilities(providerID, modelName)
	return model.ContextWindow(resolved, preset.Context, nil)
}

func (m *magicCompleter) resolveModel(ctx context.Context, threadModel string) (string, error) {
	fallback := cmp.Or(threadModel, m.cfg.Model)
	configured := m.cfg.Roles.Configured("smol")
	if strings.Contains(configured, "/") {
		return configured, nil
	}
	target := cmp.Or(configured, "smol")
	if m.roles == nil {
		if fallback == "" {
			return "", errors.New("magic edit: no apply model is configured; set a model or [roles].smol")
		}
		return fallback, nil
	}
	resolved, err := m.roles.resolve(ctx, target, fallback)
	if err != nil {
		return "", fmt.Errorf("magic model %s: %w", target, err)
	}
	if resolved != "" {
		return resolved, nil
	}
	if fallback == "" {
		return "", errors.New("magic edit: no apply model is configured; set a model or [roles].smol")
	}
	return fallback, nil
}

type magicCollector struct {
	modelID    string
	text       strings.Builder
	reasoning  strings.Builder
	calls      []model.ToolCall
	stopReason string
}

func (c *magicCollector) consume(ev model.Event) error {
	switch value := ev.(type) {
	case model.TextDelta:
		c.text.WriteString(value.Text)
	case model.ReasoningDelta:
		c.reasoning.WriteString(value.Text)
	case model.ToolCall:
		c.calls = append(c.calls, value)
	case model.Done:
		c.stopReason = value.StopReason
	case model.Error:
		if value.Err != nil {
			return fmt.Errorf("magic model %s: %w", c.modelID, value.Err)
		}
		return fmt.Errorf("magic model %s: %s", c.modelID, value.Message)
	}
	return nil
}

func collectMagicResponse(ctx context.Context, modelID string, stream model.Stream) (patch.MagicResponse, error) {
	defer func() { _ = stream.Close() }()
	c := &magicCollector{modelID: modelID}
	for {
		ev, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return patch.MagicResponse{}, fmt.Errorf("magic model %s: %w", modelID, err)
		}
		if err := c.consume(ev); err != nil {
			return patch.MagicResponse{}, err
		}
	}
	if err := stream.Err(); err != nil {
		return patch.MagicResponse{}, fmt.Errorf("magic model %s: %w", modelID, err)
	}
	return patch.MagicResponse{
		Message: model.Message{
			Role:      "assistant",
			Text:      c.text.String(),
			Reasoning: c.reasoning.String(),
			ToolCalls: c.calls,
		},
		StopReason: c.stopReason,
	}, nil
}
