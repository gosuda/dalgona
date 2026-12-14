package openai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/dal/model"
)

type Config struct {
	ProviderID           string
	BaseURL              string
	APIKey               func(context.Context) (string, error)
	Client               *http.Client
	Retry                model.RetryOptions
	ContextWindows       map[string]int
	DisableCustomTools   bool
	OmitReasoningSummary bool
	OmitToolChoice       bool
}

type Provider struct {
	cfg    Config
	client *http.Client
}

func New(cfg Config) *Provider {
	if cfg.BaseURL == "" {
		cfg.BaseURL = os.Getenv("OPENAI_BASE_URL")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	return &Provider{cfg: cfg, client: model.NewHTTPClient(cfg.Client)}
}

func APIKeyFromEnv(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		return "", errors.New("OPENAI_API_KEY is not set")
	}
	return key, nil
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	return model.LaunchStream(ctx, p.cfg.Retry, func(attemptCtx context.Context, stream *model.EventStream) model.AttemptResult {
		result := p.attempt(attemptCtx, stream, req)
		result.Err = model.ProviderFailure(p.cfg.ProviderID, "openai", result.Err)
		return result
	})
}

func (p *Provider) attempt(ctx context.Context, stream *model.EventStream, req model.Request) model.AttemptResult {
	key, err := p.key(ctx)
	if err != nil {
		return model.AttemptResult{Status: http.StatusUnauthorized, Err: err}
	}
	history := newReasoningHistory(p.cfg.BaseURL, req.Model, req.System)
	body, err := encodeRequestWith(req, p.cfg, history)
	if err != nil {
		return model.AttemptResult{Err: err}
	}
	endpoint := strings.TrimRight(p.cfg.BaseURL, "/") + "/responses"
	gateCtx, gate := model.NewStartGate(ctx, p.cfg.Retry.StartTimeout)
	defer gate.Close()
	httpReq, err := http.NewRequestWithContext(gateCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return model.AttemptResult{Err: fmt.Errorf("openai: create request: %w", err)}
	}
	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return model.AttemptResult{Err: gate.Error(gateCtx, fmt.Errorf("openai: request: %w", err))}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return model.HTTPFailure(cmp.Or(p.cfg.ProviderID, "openai"), resp)
	}
	var freeform map[string]bool
	if p.cfg.DisableCustomTools {
		freeform = model.FreeformToolNames(req.Tools)
	}
	state := responseState{stream: stream, freeform: freeform, history: history}
	return state.consume(gateCtx, gate, resp.Body, p.cfg.Retry)
}

func (p *Provider) key(ctx context.Context) (string, error) {
	if p.cfg.APIKey != nil {
		return p.cfg.APIKey(ctx)
	}
	return APIKeyFromEnv(ctx)
}

func encodeRequestWith(req model.Request, cfg Config, history reasoningHistory) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := model.NewJSONEncoder(&buffer)
	encoder.BeginObject()
	encoder.StringKey("model", req.Model)
	if req.System != "" {
		encoder.StringKey("instructions", req.System)
	}
	encoder.Key("input")
	encoder.BeginArray()
	var customIDs map[string]bool
	if !cfg.DisableCustomTools {
		customIDs = customToolCallIDs(req)
	}
	for i, message := range req.Messages {
		if effort := req.EffortPlan.Changes[i]; effort != "" {
			encodeConfigurationUpdate(encoder, effort)
		}
		encodeMessage(encoder, message, customIDs, cfg.DisableCustomTools, history.replay(message))
	}
	encoder.EndArray()
	encodeTools(encoder, req.Tools, cfg.DisableCustomTools)
	encoder.BoolKey("stream", true)
	encoder.BoolKey("store", false)
	encodeReasoning(encoder, req.InitialEffort(), cfg.OmitReasoningSummary)
	encoder.EndObject()
	if err := encoder.Err(); err != nil {
		return nil, fmt.Errorf("openai: encode request: %w", err)
	}
	return buffer.Bytes(), nil
}

func encodeConfigurationUpdate(encoder *model.JSONEncoder, effort string) {
	encoder.BeginObject()
	encoder.StringKey("type", "configuration_update")
	encoder.Key("reasoning")
	encoder.BeginObject()
	encoder.StringKey("effort", effort)
	encoder.EndObject()
	encoder.EndObject()
}

func customToolCallIDs(req model.Request) map[string]bool {
	names := model.FreeformToolNames(req.Tools)
	ids := make(map[string]bool)
	for _, message := range req.Messages {
		for _, call := range message.ToolCalls {
			if call.Freeform || names[call.Name] {
				ids[call.ID] = true
			}
		}
	}
	return ids
}

func encodeMessage(encoder *model.JSONEncoder, message model.Message, customIDs map[string]bool, disableCustom bool, reasoning []jsontext.Value) {
	if message.Role == "assistant" {
		encodeAssistant(encoder, message, disableCustom, reasoning)
	} else if message.Text != "" || len(message.Images) > 0 || len(message.ToolResults) == 0 && message.Role != "" {
		encodeTextMessage(encoder, message.Role, message.Text, "input_text", message.Images)
	}
	for _, result := range message.ToolResults {
		encoder.BeginObject()
		encoder.StringKey("type", toolOutputType(customIDs[result.ID]))
		encoder.StringKey("call_id", result.ID)
		encoder.StringKey("output", model.ToolResultText(result.Output))
		encoder.EndObject()
	}
}

func toolOutputType(custom bool) string {
	if custom {
		return "custom_tool_call_output"
	}
	return "function_call_output"
}

func encodeAssistant(encoder *model.JSONEncoder, message model.Message, disableCustom bool, reasoning []jsontext.Value) {
	for _, item := range reasoning {
		encoder.Value(item)
	}
	if message.Text != "" {
		encoder.BeginObject()
		encoder.StringKey("type", "message")
		encoder.StringKey("role", "assistant")
		encoder.StringKey("status", "completed")
		encoder.Key("content")
		encoder.BeginArray()
		encoder.BeginObject()
		encoder.StringKey("type", "output_text")
		encoder.StringKey("text", message.Text)
		encoder.EndObject()
		encoder.EndArray()
		encoder.EndObject()
	}
	for _, call := range message.ToolCalls {
		encodeAssistantCall(encoder, call, disableCustom)
	}
}

func encodeTextMessage(encoder *model.JSONEncoder, role, text, kind string, images []model.Image) {
	encoder.BeginObject()
	encoder.StringKey("role", role)
	encoder.Key("content")
	encoder.BeginArray()
	for _, image := range images {
		encodeInputImage(encoder, image)
	}
	if text != "" || len(images) == 0 {
		encoder.BeginObject()
		encoder.StringKey("type", kind)
		encoder.StringKey("text", text)
		encoder.EndObject()
	}
	encoder.EndArray()
	encoder.EndObject()
}

func encodeInputImage(encoder *model.JSONEncoder, image model.Image) {
	encoder.BeginObject()
	encoder.StringKey("type", "input_image")
	encoder.StringKey("image_url", "data:"+image.Mime+";base64,"+base64.StdEncoding.EncodeToString(image.Data))
	encoder.StringKey("detail", "auto")
	encoder.EndObject()
}

func encodeAssistantCall(encoder *model.JSONEncoder, call model.ToolCall, disableCustom bool) {
	encoder.BeginObject()
	if call.Freeform && !disableCustom {
		encoder.StringKey("type", "custom_tool_call")
		encoder.StringKey("input", string(call.Args))
	} else {
		encoder.StringKey("type", "function_call")
		encoder.StringKey("arguments", functionCallArguments(call))
	}
	encoder.StringKey("call_id", call.ID)
	encoder.StringKey("name", call.Name)
	encoder.EndObject()
}

func functionCallArguments(call model.ToolCall) string {
	if !call.Freeform {
		return string(call.Args)
	}
	var buffer bytes.Buffer
	encoder := model.NewJSONEncoder(&buffer)
	encoder.BeginObject()
	encoder.StringKey("input", string(call.Args))
	encoder.EndObject()
	return strings.TrimSuffix(buffer.String(), "\n")
}

func encodeTools(encoder *model.JSONEncoder, tools []model.Tool, disableCustom bool) {
	if len(tools) == 0 {
		return
	}
	encoder.Key("tools")
	encoder.BeginArray()
	for _, tool := range tools {
		encoder.BeginObject()
		if tool.Freeform && !disableCustom {
			encoder.StringKey("type", "custom")
		} else {
			encoder.StringKey("type", "function")
			encoder.BoolKey("strict", false)
			if tool.Freeform {
				encoder.Key("parameters")
				encoder.FreeformSchema()
			} else {
				encoder.ValueKey("parameters", tool.JSONSchema())
			}
		}
		encoder.StringKey("name", tool.Name)
		if tool.Description != "" {
			encoder.StringKey("description", tool.Description)
		}
		encoder.EndObject()
	}
	encoder.EndArray()
}

func encodeReasoning(encoder *model.JSONEncoder, effort string, omitSummary bool) {
	if effort == "" || effort == "default" {
		return
	}
	encoder.Key("reasoning")
	encoder.BeginObject()
	encoder.StringKey("effort", effort)
	if !omitSummary {
		encoder.StringKey("summary", "auto")
	}
	encoder.EndObject()
	encoder.Key("include")
	encoder.BeginArray()
	encoder.String("reasoning.encrypted_content")
	encoder.EndArray()
}

func (p *Provider) SendsImages() bool { return true }

func (p *Provider) Models(ctx context.Context) ([]model.Model, error) {
	items, err := p.models(ctx)
	return items, model.ProviderFailure(p.cfg.ProviderID, "openai", err)
}

func (p *Provider) models(ctx context.Context) ([]model.Model, error) {
	key, err := p.key(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.cfg.BaseURL, "/")+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("openai: create models request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai: models request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("openai: models http %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.UnmarshalRead(resp.Body, &payload); err != nil {
		return nil, fmt.Errorf("openai: decode models: %w", err)
	}
	models := make([]model.Model, 0, len(payload.Data))
	for _, item := range payload.Data {
		models = append(models, model.Model{ID: item.ID, Context: model.ContextWindow(item.ID, 0, p.cfg.ContextWindows), ToolChoice: !p.cfg.OmitToolChoice, Images: true, CacheSafeEffort: model.SupportsConfigurationUpdate(item.ID)})
	}
	return models, nil
}
