package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	model "github.com/gosuda/dalgona/llm"
)

type SideAnswer struct {
	Answer string
	Model  string
}

type sidePrepared struct {
	provider  string
	sessionID string
	fullModel string
	req       model.Request
}

func (t *Thread) AskSideQuestion(ctx context.Context, question string) (SideAnswer, error) {
	trimmed := strings.TrimSpace(question)
	if trimmed == "" {
		return SideAnswer{}, errors.New("btw: question must not be empty")
	}
	prep, err := t.prepareSideRequest(ctx, trimmed)
	if err != nil {
		return SideAnswer{}, err
	}
	answer, err := t.runSideRequest(ctx, prep)
	if err != nil {
		return SideAnswer{}, err
	}
	return SideAnswer{Answer: answer, Model: prep.fullModel}, nil
}

func (t *Thread) prepareSideRequest(ctx context.Context, question string) (sidePrepared, error) {
	v, err := t.view(ctx)
	if err != nil {
		return sidePrepared{}, err
	}
	settings := t.host.effectiveSettings(t.created, v.records, t.host.Config())
	provider, modelID, err := model.ParseModelID(settings.Model)
	if err != nil {
		return sidePrepared{}, err
	}
	system, err := t.sideQuestionSystem(v)
	if err != nil {
		return sidePrepared{}, err
	}
	messages, err := t.sideQuestionMessages(v, question)
	if err != nil {
		return sidePrepared{}, err
	}
	return sidePrepared{
		provider:  provider,
		sessionID: t.providerSession(v.state.ClearedAt),
		fullModel: settings.Model,
		req:       model.Request{Model: modelID, System: system, Messages: messages},
	}, nil
}

func (t *Thread) sideQuestionMessages(v view, question string) ([]model.Message, error) {
	messages, err := t.messages(v)
	if err != nil {
		return nil, err
	}
	maskedQ, err := t.host.mask(question)
	if err != nil {
		return nil, err
	}
	copied := slices.Clone(messages)
	copied = append(copied, model.Message{Role: "user", Text: sideQuestionPrompt(maskedQ)})
	return copied, nil
}

func (t *Thread) runSideRequest(ctx context.Context, prep sidePrepared) (string, error) {
	registry, err := t.host.cfg.Providers(nil)
	if err != nil {
		return "", err
	}
	btwCtx := WithFallbackContext(ctx, FallbackContext{
		SessionID: prep.sessionID,
		Role:      "lead",
		Preset:    t.effectivePreset(ctx),
		OnNotice: func(msg string) {
			t.emitFallbackNotice("lead", msg)
		},
	})
	stream, err := registry.Stream(btwCtx, prep.provider, prep.req)
	if err != nil {
		return "", err
	}
	text, err := collectText(ctx, stream)
	if closeErr := stream.Close(); closeErr != nil {
		t.host.log.Debug("agent: close btw stream", "thread", t.id, "error", closeErr)
	}
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(text)
	if answer == "" {
		return "", errEmptyResponse
	}
	return answer, nil
}

func (t *Thread) sideQuestionSystem(v view) (string, error) {
	if v.state.CurrentBaseGeneration == 0 {
		return t.host.mask(t.system)
	}
	return t.host.recordedSystem(v), nil
}

func (h *Host) recordedSystem(v view) string {
	base := v.state.PromptBases[v.state.CurrentBaseGeneration]
	if h.memoryReadLimit() == 0 {
		return base
	}
	mem := v.state.MemoryVersions[v.state.CurrentMemoryGeneration]
	return prompt.AppendMemory(base, mem)
}

func sideQuestionPrompt(question string) string {
	return "<side-question>\nAnswer directly from the conversation context above. Do not call tools or assume file edits.\n\n" + question + "\n</side-question>"
}
