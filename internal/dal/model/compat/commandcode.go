package compat

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
	"github.com/gosuda/dalgona/dal/model/openai"
)

const (
	DefaultCommandCodeBaseURL   = "https://api.commandcode.ai/provider"
	commandCodeBaseURLEnv       = "COMMAND_CODE_BASE_URL"
	commandCodePrimaryKeyEnv    = "COMMAND_CODE_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	commandCodeAliasKeyEnv      = "COMMANDCODE_API_KEY"  //nolint:gosec // G101: environment variable name, not a credential value
	commandCodeDefaultMaxOutput = 65536
)

var (
	commandCodeLadder5      = []string{"low", "medium", "high", "xhigh", "max"}
	commandCodeLadderHigh2  = []string{"high", "max"}
	commandCodeLadder3LHM   = []string{"low", "high", "max"}
	commandCodeLadder3LMH   = []string{"low", "medium", "high"}
	commandCodeLadder4LMHX  = []string{"low", "medium", "high", "xhigh"}
	commandCodeLadder3LMX   = []string{"low", "medium", "xhigh"}
	commandCodeLadder2HX    = []string{"high", "xhigh"}
	commandCodeEffortOrder  = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	commandCodeResponsesSet = map[string]bool{
		"gpt-5.3-codex":                          true,
		"gpt-5.4":                                true,
		"gpt-5.4-mini":                           true,
		"gpt-5.5":                                true,
		"gpt-5.6-luna":                           true,
		"gpt-5.6-sol":                            true,
		"gpt-5.6-terra":                          true,
		"gpt-6-astra":                            true,
		"gpt-6-luna":                             true,
		"gpt-6-sol":                              true,
		"gpt-6.1-sol":                            true,
		"gpt-6.1-terra":                          true,
		"deepseek/deepseek-v4-flash":             true,
		"deepseek/deepseek-v4-flash-vision-exp":  true,
		"deepseek/deepseek-v4-pro":               true,
		"deepseek/deepseek-v4.1-flash":           true,
		"deepseek/deepseek-v4.1-flash-fast":      true,
		"deepseek/deepseek-v4.1-flash-ultrafast": true,
		"moonshotai/kimi-k3":                     true,
		"moonshotai/kimi-k3.1-pro":               true,
		"z-ai/glm-5.3-flashx":                    true,
		"zai-org/glm-5.2":                        true,
		"zai-org/glm-5.3":                        true,
		"google/gemini-3.1-flash-lite":           true,
		"google/gemini-3.5-flash":                true,
		"google/gemini-3.5-flash-lite":           true,
		"google/gemini-3.6-flash":                true,
		"google/gemini-3.8-flash":                true,
		"google/gemini-4-carbon":                 true,
		"minimaxai/minimax-m3":                   true,
		"stepfun/step-5-preview":                 true,
		"xai/grok-4.5":                           true,
		"xai/grok-4.6":                           true,
		"xai/grok-4.7":                           true,
		"meta/muse-spark-1.1":                    true,
		"meta/muse-spark-1.2":                    true,
		"meta/muse-spark-1.2-contributor":        true,
		"meta/muse-spark-1.3":                    true,
		"meta/muse-spark-1.3-contributor":        true,
		"meta/muse-ember":                        true,
		"meta/muse-spark-open":                   true,
		"meta/muse-wonder-1.0":                   true,
		"mistral/mistral-large-4":                true,
		"nvidia/nemotron-3.5-super-vl":           true,
		"stealth/pixel-canary":                   true,
		"stealth/glyph-cluster:free":             true,
		"sakana/fugu-ultra":                      true,
	}
	commandCodeEffortAllowlist = map[string][]string{
		"claude-fable-5":                        commandCodeLadder5,
		"claude-fable-5-1":                      commandCodeLadder5,
		"claude-opus-4-7":                       commandCodeLadder5,
		"claude-opus-4-8":                       commandCodeLadder5,
		"claude-opus-5":                         commandCodeLadder5,
		"claude-opus-5-5":                       commandCodeLadder5,
		"claude-sonnet-4-6":                     commandCodeLadder5,
		"claude-sonnet-5":                       commandCodeLadder5,
		"claude-sonnet-5-5":                     commandCodeLadder5,
		"gpt-5.6-luna":                          commandCodeLadder5,
		"gpt-5.6-sol":                           commandCodeLadder5,
		"gpt-5.6-terra":                         commandCodeLadder5,
		"gpt-6-astra":                           commandCodeLadder5,
		"gpt-6-luna":                            commandCodeLadder5,
		"gpt-6-sol":                             commandCodeLadder5,
		"meta/muse-spark-1.3":                   commandCodeLadder5,
		"deepseek/deepseek-v4-flash":            commandCodeLadderHigh2,
		"deepseek/deepseek-v4-flash-vision-exp": commandCodeLadderHigh2,
		"deepseek/deepseek-v4-pro":              commandCodeLadderHigh2,
		"zai-org/glm-5.2":                       commandCodeLadderHigh2,
		"deepseek/deepseek-v4-flash-fast":       commandCodeLadder3LHM,
		"deepseek/deepseek-v4.1-flash":          commandCodeLadder3LHM,
		"deepseek/deepseek-v4.1-flash-fast":     commandCodeLadder3LHM,
		"moonshotai/kimi-k3":                    commandCodeLadder3LHM,
		"z-ai/glm-5.3-flash":                    commandCodeLadder3LHM,
		"z-ai/glm-5.3-flashx":                   commandCodeLadder3LHM,
		"zai-org/glm-5.3":                       commandCodeLadder3LHM,
		"google/gemini-3.1-flash-lite":          commandCodeLadder3LMH,
		"google/gemini-3.5-flash":               commandCodeLadder3LMH,
		"google/gemini-3.5-flash-lite":          commandCodeLadder3LMH,
		"google/gemini-3.6-flash":               commandCodeLadder3LMH,
		"google/gemini-3.7-flash":               commandCodeLadder3LMH,
		"google/gemini-3.8-flash":               commandCodeLadder3LMH,
		"google/gemini-4-argon":                 commandCodeLadder3LMH,
		"google/gemini-4-carbon":                commandCodeLadder3LMH,
		"gpt-5.4-mini":                          commandCodeLadder3LMH,
		"minimaxai/minimax-m3":                  commandCodeLadder3LMH,
		"stealth/space-bunny-alpha":             commandCodeLadder3LMH,
		"stepfun/step-5-preview":                commandCodeLadder3LMH,
		"tencent/hy4-preview":                   commandCodeLadder3LMH,
		"xai/grok-4.5":                          commandCodeLadder3LMH,
		"gpt-5.3-codex":                         commandCodeLadder4LMHX,
		"gpt-5.4":                               commandCodeLadder4LMHX,
		"gpt-5.5":                               commandCodeLadder4LMHX,
		"meta/muse-spark-1.1":                   commandCodeLadder4LMHX,
		"meta/muse-spark-1.2":                   commandCodeLadder4LMHX,
		"meta/muse-spark-1.2-contributor":       commandCodeLadder4LMHX,
		"meta/muse-spark-1.3-contributor":       commandCodeLadder4LMHX,
		"xai/grok-4.6":                          commandCodeLadder4LMHX,
		"xai/grok-4.7":                          commandCodeLadder4LMHX,
		"qwen/qwen3.8-27b":                      commandCodeLadder3LMX,
		"qwen/qwen3.8-flash":                    commandCodeLadder3LMX,
		"qwen/qwen3.8-max":                      commandCodeLadder3LMX,
		"qwen/qwen3.8-max-0902":                 commandCodeLadder3LMX,
		"qwen/qwen3.8-omni-flash":               commandCodeLadder3LMX,
		"stealth/pixel-canary":                  commandCodeLadder3LMX,
		"sakana/fugu-ultra":                     commandCodeLadder2HX,
	}
)

func NewCommandCode(cfg ProviderConfig) *Router {
	const id = "commandcode"
	basePath := TrimV1Suffix(resolveBaseURL(cfg.BaseURL, commandCodeBaseURLEnv, DefaultCommandCodeBaseURL))
	v1Base := EnsureV1Suffix(basePath)
	keyFn := resolveKeyFunc(cfg.APIKey, commandCodePrimaryKeyEnv, commandCodeAliasKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)

	chatClient := WrapClient(cfg.Client, &Transport{
		TransformBody: transformCommandCodeChatBody,
	})
	responsesClient := WrapClient(cfg.Client, &Transport{
		TransformBody: transformCommandCodeResponsesBody,
	})

	return NewRouter(RouterConfig{
		ProviderID:     id,
		DefaultWire:    WireChatCompat,
		Route:          routeCommandCode,
		ListWire:       WireChatCompat,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		PrepareRequest: prepareCommandCodeRequest,
		ChatCompat: chatcompat.New(chatcompat.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			APIKeyEnv:      commandCodePrimaryKeyEnv,
			Client:         chatClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		OpenAI: openai.New(openai.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			Client:         responsesClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		Anthropic: anthropic.New(anthropic.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			Client:         cfg.Client,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		Catalog: Catalog{
			Seeded:         commandCodeSeededModels(),
			Enrich:         enrichCommandCodeModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func routeCommandCode(modelID string) Wire {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if strings.HasPrefix(lower, "claude-") {
		return WireAnthropic
	}
	if commandCodeResponsesSet[lower] {
		return WireOpenAI
	}
	return WireChatCompat
}

func prepareCommandCodeRequest(ctx context.Context, _ Wire, req model.Request) (context.Context, model.Request, error) {
	req.Reasoning = resolveCommandCodeEffort(req.Model, req.Reasoning)
	return ctx, req, nil
}

func resolveCommandCodeEffort(modelID, requested string) string {
	allowed := commandCodeEffortAllowlist[strings.ToLower(strings.TrimSpace(modelID))]
	if len(allowed) == 0 || isReasoningDisabled(requested) {
		return ""
	}
	return clampEffortToLadder(requested, allowed)
}

func clampEffortToLadder(requested string, ladder []string) string {
	norm := strings.ToLower(strings.TrimSpace(requested))
	if slices.Contains(ladder, norm) {
		return norm
	}
	wantIdx := slices.Index(commandCodeEffortOrder, norm)
	if wantIdx < 0 {
		return ladder[len(ladder)-1]
	}
	best := ladder[0]
	for _, rung := range ladder {
		rungIdx := slices.Index(commandCodeEffortOrder, rung)
		if rungIdx <= wantIdx {
			best = rung
		}
	}
	return best
}

func transformCommandCodeChatBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	obj.Delete("store", "max_completion_tokens")
	effort := resolveCommandCodeEffort(meta.Request.Model, meta.Request.Reasoning)
	if effort == "" {
		obj.Delete("reasoning_effort")
	} else if err := obj.Set("reasoning_effort", effort); err != nil {
		return nil, err
	}
	if _, has := obj.Int("max_tokens"); !has {
		if err := obj.Set("max_tokens", commandCodeMaxOutput(meta.Request.Model)); err != nil {
			return nil, err
		}
	}
	return MarshalJSONObject(obj)
}

func transformCommandCodeResponsesBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if resolveCommandCodeEffort(meta.Request.Model, meta.Request.Reasoning) == "" {
		obj.Delete("reasoning", "include")
	}
	return MarshalJSONObject(obj)
}

func commandCodeMaxOutput(modelID string) int {
	switch strings.ToLower(strings.TrimSpace(modelID)) {
	case "inclusionai/ling-3.0-flash-sante:free", "poolside/laguna-s-2.1-free", "qwen/qwen3.8-27b":
		return 32768
	case "qwen/qwen3.8-omni-flash", "stealth/pixel-canary", "z-ai/glm-5.3-flash", "z-ai/glm-5.3-flashx":
		return 131072
	case "stealth/space-bunny-alpha":
		return 524288
	default:
		return commandCodeDefaultMaxOutput
	}
}

func enrichCommandCodeModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if item.MaxOutput == 0 {
		item.MaxOutput = commandCodeMaxOutput(lower)
	}
	if ladder, ok := commandCodeEffortAllowlist[lower]; ok {
		item.Efforts = slices.Clone(ladder)
	} else {
		item.Efforts = nil
	}
	return item
}

func commandCodeSeededModels() []model.Model {
	return []model.Model{
		{
			ID:         "claude-sonnet-5",
			Context:    1000000,
			MaxOutput:  commandCodeDefaultMaxOutput,
			Efforts:    slices.Clone(commandCodeLadder5),
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "gpt-5.6-sol",
			Context:    1000000,
			MaxOutput:  commandCodeDefaultMaxOutput,
			Efforts:    slices.Clone(commandCodeLadder5),
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "deepseek/deepseek-v4-pro",
			Context:    1000000,
			MaxOutput:  commandCodeDefaultMaxOutput,
			Efforts:    slices.Clone(commandCodeLadderHigh2),
			ToolChoice: true,
		},
		{
			ID:         "moonshotai/Kimi-K3",
			Context:    1048576,
			MaxOutput:  commandCodeDefaultMaxOutput,
			Efforts:    slices.Clone(commandCodeLadder3LHM),
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "Qwen/Qwen3.8-Max",
			Context:    1000000,
			MaxOutput:  commandCodeDefaultMaxOutput,
			Efforts:    slices.Clone(commandCodeLadder3LMX),
			ToolChoice: true,
			Images:     true,
		},
	}
}
