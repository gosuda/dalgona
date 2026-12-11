package compat

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultDeepSeekBaseURL = "https://api.deepseek.com"
	deepSeekBaseURLEnv     = "DEEPSEEK_BASE_URL"
	deepSeekAPIKeyEnv      = "DEEPSEEK_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	deepSeekMinIdleTimeout = 300 * time.Second
	deepSeekDefaultMaxOut  = 65536
	deepSeekV4MaxOut       = 384000
	deepSeekMaxPartialLen  = 256
	deepSeekDSMLMarker     = "｜DSML｜"
	deepSeekDSMLNeutral    = "｜\u200bDSML｜"
)

var (
	deepSeekReservedStartRe = regexp.MustCompile(`<(｜[A-Za-z0-9_.｜▁]{1,64}｜>)`)
	deepSeekSpecialTokenRe  = regexp.MustCompile(`<(?:｜|\|)[A-Za-z0-9_.｜|▁]{1,64}(?:｜|\|)>`)
	deepSeekTokenAtStartRe  = regexp.MustCompile(`^\s*<(?:｜|\|)[A-Za-z0-9_.｜|▁]{1,64}(?:｜|\|)>`)
	deepSeekTokenAtEndRe    = regexp.MustCompile(`<(?:｜|\|)[A-Za-z0-9_.｜|▁]{1,64}(?:｜|\|)>\s*$`)
	deepSeekDSMLTagRe       = regexp.MustCompile(`<\s*/?\s*[｜|]{1,2}\s*DSML\s*[｜|]{1,2}\s*(?:tool_calls|invoke|parameter|calls)\b[^<>]*>?`)
	deepSeekDSMLStartRe     = regexp.MustCompile(`<\s*/?\s*[｜|]{1,2}\s*DSML\s*[｜|]`)
	deepSeekQuotedCodeRe    = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~|`[^`\\n]*`")
)

func NewDeepSeek(cfg ProviderConfig) *Router {
	baseURL := resolveBaseURL(cfg.BaseURL, deepSeekBaseURLEnv, DefaultDeepSeekBaseURL)
	rawKey := resolveKeyFunc(cfg.APIKey, deepSeekAPIKeyEnv)
	keyFn := func(ctx context.Context) (string, error) {
		key, err := rawKey(ctx)
		if err != nil {
			return "", err
		}
		return StripBearerPrefix(key), nil
	}
	retry := normalizeRetry(cfg.Retry, deepSeekMinIdleTimeout)
	client := WrapClient(cfg.Client, &Transport{
		TransformBody: transformDeepSeekBody,
	})
	backend := chatcompat.New(chatcompat.Config{
		BaseURL:        baseURL,
		APIKey:         keyFn,
		APIKeyEnv:      deepSeekAPIKeyEnv,
		Client:         client,
		Retry:          retry,
		ContextWindows: cfg.ContextWindows,
	})
	return NewRouter(RouterConfig{
		ProviderID:     "deepseek",
		DefaultWire:    WireChatCompat,
		ChatCompat:     backend,
		ListWire:       WireChatCompat,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		WrapStream: func(_ Wire, _ model.Request, stream model.Stream) model.Stream {
			return NewStreamFilter(stream, DeepSeekStreamFilter())
		},
		Catalog: Catalog{
			Seeded:         deepSeekSeededModels(),
			Enrich:         enrichDeepSeekModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func transformDeepSeekBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	obj.Delete("tool_choice")
	if err := applyDeepSeekThinking(obj, meta.Request.Reasoning); err != nil {
		return nil, err
	}
	if err := applyDeepSeekMaxTokens(obj, meta.Request.Model); err != nil {
		return nil, err
	}
	if err := obj.PatchMessages(patchDeepSeekMessage); err != nil {
		return nil, err
	}
	return MarshalJSONObject(obj)
}

func applyDeepSeekThinking(obj JSONObject, reasoning string) error {
	enabled := !isReasoningDisabled(reasoning)
	if err := obj.SetThinkingType(enabled); err != nil {
		return err
	}
	if !enabled {
		obj.Delete("reasoning_effort")
		return nil
	}
	return obj.Set("reasoning_effort", mapDeepSeekEffort(reasoning))
}

func mapDeepSeekEffort(reasoning string) string {
	switch strings.ToLower(strings.TrimSpace(reasoning)) {
	case "minimal", "low":
		return "low"
	case "max":
		return "max"
	default:
		return "high"
	}
}

func applyDeepSeekMaxTokens(obj JSONObject, modelID string) error {
	limit := deepSeekMaxOutput(modelID)
	current := limit
	if val, ok := obj.Int("max_tokens"); ok && val > 0 {
		current = min(val, limit)
	} else if val, ok := obj.Int("max_completion_tokens"); ok && val > 0 {
		current = min(val, limit)
	}
	obj.Delete("max_completion_tokens")
	return obj.Set("max_tokens", current)
}

func deepSeekMaxOutput(modelID string) int {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if containsAnyLower(lower, "deepseek-v4", "deepseek-flash") {
		return deepSeekV4MaxOut
	}
	return deepSeekDefaultMaxOut
}

func patchDeepSeekMessage(msg JSONObject) error {
	if err := neutralizeMessageContent(msg); err != nil {
		return err
	}
	role, _ := msg.String("role")
	if role != "assistant" {
		return nil
	}
	if err := ensureDeepSeekReasoningContent(msg); err != nil {
		return err
	}
	return neutralizeAssistantToolCalls(msg)
}

func ensureDeepSeekReasoningContent(msg JSONObject) error {
	raw, ok := msg["reasoning_content"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return msg.Set("reasoning_content", "")
	}
	if val, ok := msg.String("reasoning_content"); ok {
		return msg.Set("reasoning_content", NeutralizeDeepSeekTokens(val))
	}
	return nil
}

func neutralizeMessageContent(msg JSONObject) error {
	if text, ok := msg.String("content"); ok {
		return setIfNeutralized(msg, "content", text)
	}
	return neutralizeContentParts(msg)
}

func setIfNeutralized(obj JSONObject, key, text string) error {
	next := NeutralizeDeepSeekTokens(text)
	if next == text {
		return nil
	}
	return obj.Set(key, next)
}

func neutralizeContentParts(msg JSONObject) error {
	raw, ok := msg["content"]
	if !ok || len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var parts []JSONObject
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil
	}
	changed, err := neutralizePartTexts(parts)
	if err != nil || !changed {
		return err
	}
	return msg.Set("content", parts)
}

func neutralizePartTexts(parts []JSONObject) (bool, error) {
	changed := false
	for i := range parts {
		text, ok := parts[i].String("text")
		if !ok {
			continue
		}
		if next := NeutralizeDeepSeekTokens(text); next != text {
			if err := parts[i].Set("text", next); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

func neutralizeAssistantToolCalls(msg JSONObject) error {
	raw, ok := msg["tool_calls"]
	if !ok || len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var calls []JSONObject
	if err := json.Unmarshal(raw, &calls); err != nil {
		return nil
	}
	changed := false
	for i := range calls {
		updated, err := neutralizeToolCallArgs(calls[i])
		if err != nil {
			return err
		}
		if updated {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return msg.Set("tool_calls", calls)
}

func neutralizeToolCallArgs(call JSONObject) (bool, error) {
	rawFn, ok := call["function"]
	if !ok || len(rawFn) == 0 {
		return false, nil
	}
	fnObj, err := ParseJSONObject(rawFn)
	if err != nil {
		return false, nil
	}
	args, ok := fnObj.String("arguments")
	if !ok {
		return false, nil
	}
	next := NeutralizeDeepSeekTokens(args)
	if next == args {
		return false, nil
	}
	if err := fnObj.Set("arguments", next); err != nil {
		return false, err
	}
	return true, call.Set("function", fnObj)
}

func NeutralizeDeepSeekTokens(text string) string {
	if !strings.Contains(text, "｜") {
		return text
	}
	neutralized := deepSeekReservedStartRe.ReplaceAllString(text, "<\u200b$1")
	return strings.ReplaceAll(neutralized, deepSeekDSMLMarker, deepSeekDSMLNeutral)
}

func StripDeepSeekInboundMarkup(text string) string {
	if !strings.Contains(text, "｜") && !strings.Contains(text, "DSML") && !strings.Contains(text, "<|") {
		return text
	}
	spans := deepSeekQuotedCodeRe.FindAllStringIndex(text, -1)
	if len(spans) == 0 {
		return stripDeepSeekUnquoted(text)
	}
	var out strings.Builder
	cursor := 0
	for _, span := range spans {
		out.WriteString(stripDeepSeekUnquoted(text[cursor:span[0]]))
		out.WriteString(text[span[0]:span[1]])
		cursor = span[1]
	}
	out.WriteString(stripDeepSeekUnquoted(text[cursor:]))
	return out.String()
}

func stripDeepSeekUnquoted(text string) string {
	if text == "" {
		return ""
	}
	cleaned := deepSeekDSMLTagRe.ReplaceAllString(text, "")
	stripped := deepSeekSpecialTokenRe.ReplaceAllString(cleaned, "")
	if stripped == text {
		return text
	}
	if deepSeekTokenAtStartRe.MatchString(text) {
		stripped = strings.TrimLeft(stripped, " \t\r\n")
	}
	if deepSeekTokenAtEndRe.MatchString(text) {
		stripped = strings.TrimRight(stripped, " \t\r\n")
	}
	return stripped
}

type deepSeekStreamState struct {
	textBuf      string
	reasoningBuf string
}

func flushDeepSeekBuf(buf *string, final bool, wrap func(string) model.Event) []model.Event {
	if *buf == "" {
		return nil
	}
	flushable := takeDeepSeekFlushable(buf, final)
	if flushable == "" {
		return nil
	}
	stripped := StripDeepSeekInboundMarkup(flushable)
	if stripped == "" || (stripped != flushable && strings.TrimSpace(stripped) == "") {
		return nil
	}
	return []model.Event{wrap(stripped)}
}

func takeDeepSeekFlushable(buf *string, final bool) string {
	if final {
		out := *buf
		*buf = ""
		return out
	}
	tail := trailingPartialDeepSeekToken(*buf)
	out := (*buf)[:len(*buf)-len(tail)]
	*buf = tail
	return out
}

func (s *deepSeekStreamState) flushAll() []model.Event {
	out := flushDeepSeekBuf(&s.reasoningBuf, true, func(t string) model.Event { return model.ReasoningDelta{Text: t} })
	return append(out, flushDeepSeekBuf(&s.textBuf, true, func(t string) model.Event { return model.TextDelta{Text: t} })...)
}

func (s *deepSeekStreamState) transform(event model.Event) []model.Event {
	switch val := event.(type) {
	case model.TextDelta:
		out := flushDeepSeekBuf(&s.reasoningBuf, true, func(t string) model.Event { return model.ReasoningDelta{Text: t} })
		s.textBuf += val.Text
		return append(out, flushDeepSeekBuf(&s.textBuf, false, func(t string) model.Event { return model.TextDelta{Text: t} })...)
	case model.ReasoningDelta:
		out := flushDeepSeekBuf(&s.textBuf, true, func(t string) model.Event { return model.TextDelta{Text: t} })
		s.reasoningBuf += val.Text
		return append(out, flushDeepSeekBuf(&s.reasoningBuf, false, func(t string) model.Event { return model.ReasoningDelta{Text: t} })...)
	case model.ToolCall:
		out := s.flushAll()
		val.Args = stripDSMLFromToolArgs(val.Args)
		return append(out, val)
	default:
		out := s.flushAll()
		return append(out, event)
	}
}

func DeepSeekStreamFilter() EventTransform {
	state := &deepSeekStreamState{}
	return EventTransform{
		Transform: state.transform,
		Flush:     state.flushAll,
	}
}

func trailingPartialDeepSeekToken(text string) string {
	best := max(strings.LastIndex(text, "<｜"), strings.LastIndex(text, "<|"))
	if best == -1 {
		if strings.HasSuffix(text, "<") {
			return "<"
		}
		return ""
	}
	tail := text[best:]
	if strings.Contains(tail, ">") || len(tail) > deepSeekMaxPartialLen {
		return ""
	}
	return tail
}

func stripDSMLFromToolArgs(args jsontext.Value) jsontext.Value {
	if len(args) == 0 || !strings.Contains(string(args), "DSML") {
		return args
	}
	var parsed any
	if err := json.Unmarshal(args, &parsed); err != nil {
		return args
	}
	cleaned, changed := stripDSMLValue(parsed)
	if !changed {
		return args
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return args
	}
	return jsontext.Value(encoded)
}

func stripDSMLValue(value any) (any, bool) {
	switch typed := value.(type) {
	case string:
		loc := deepSeekDSMLStartRe.FindStringIndex(typed)
		if loc == nil || strings.ContainsAny(typed[loc[0]:], "\"'`") {
			return typed, false
		}
		return typed[:loc[0]], true
	case []any:
		return stripDSMLSlice(typed)
	case map[string]any:
		return stripDSMLMap(typed)
	default:
		return value, false
	}
}

func stripDSMLSlice(items []any) (any, bool) {
	changed := false
	for i, elem := range items {
		if next, ok := stripDSMLValue(elem); ok {
			items[i] = next
			changed = true
		}
	}
	return items, changed
}

func stripDSMLMap(fields map[string]any) (any, bool) {
	changed := false
	for k, elem := range fields {
		if next, ok := stripDSMLValue(elem); ok {
			fields[k] = next
			changed = true
		}
	}
	return fields, changed
}

func deepSeekSeededModels() []model.Model {
	efforts := []string{"low", "high", "max"}
	return []model.Model{
		{
			ID:         "deepseek-v4-pro",
			Context:    1000000,
			MaxOutput:  deepSeekV4MaxOut,
			Efforts:    efforts,
			ToolChoice: false,
			Images:     false,
		},
		{
			ID:         "deepseek-flash",
			Context:    1000000,
			MaxOutput:  deepSeekV4MaxOut,
			Efforts:    efforts,
			ToolChoice: false,
			Images:     true,
		},
		{
			ID:         "deepseek-v4-flash",
			Context:    1000000,
			MaxOutput:  deepSeekV4MaxOut,
			Efforts:    efforts,
			ToolChoice: false,
			Images:     true,
		},
	}
}

func enrichDeepSeekModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if containsAnyLower(lower, "deepseek-v4", "deepseek-flash") {
		item.ToolChoice = false
		if item.MaxOutput == 0 {
			item.MaxOutput = deepSeekV4MaxOut
		}
		if len(item.Efforts) == 0 {
			item.Efforts = []string{"low", "high", "max"}
		}
	}
	if containsAnyLower(lower, "flash", "vision", "ocr") {
		item.Images = true
	}
	return item
}
