package devin

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

const (
	defaultClientName      = "devin-cli"
	defaultClientType      = "chisel"
	defaultClientVersion   = "3000.12.57"
	discoveryClientName    = "chisel"
	discoveryClientVersion = "0.0.0-dev"
	sessionPrefix          = "devin-session-token$"
	legacyKeyPrefix        = "sk-ws-"
	connectUserAgent       = "connect-go/1.18.1 (go1.26.3)"
	requestCascade         = 5
	plannerDefault         = 1
	cacheEphemeral         = 1
	sourceUser             = 1
	sourceAssistant        = 2
	sourceTool             = 4
	toolCallIDMax          = 40
)

var discoveryDisplays = []int32{3, 4, 6, 7, 8}

type clientInfo struct {
	name    string
	kind    string
	version string
}

type credentials struct {
	wireKey string
	jwt     string
	baseURL string
}

type chatInput struct {
	credentials
	client           clientInfo
	cascade          string
	execution        string
	chatModelUID     string
	assignmentJWT    string
	supportsParallel bool
	maxTokens        int
	sigCache         *signatureCache
}

func devinOS(goos string) string {
	switch goos {
	case "darwin", "windows":
		return goos
	default:
		return "linux"
	}
}

func encodeCredential(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.HasPrefix(trimmed, sessionPrefix) || strings.HasPrefix(trimmed, legacyKeyPrefix) {
		return trimmed
	}
	if isBareJWT(trimmed) {
		return sessionPrefix + trimmed
	}
	return trimmed
}

func isBareJWT(token string) bool {
	first := strings.IndexByte(token, '.')
	if first <= 0 {
		return false
	}
	rest := token[first+1:]
	second := strings.IndexByte(rest, '.')
	if second <= 0 || second == len(rest)-1 {
		return false
	}
	return strings.IndexByte(rest[second+1:], '.') < 0
}

func metadata(info clientInfo, wireKey, jwt string) *wire.Metadata {
	return &wire.Metadata{
		IdeNameView:          []byte(info.name),
		IdeVersionView:       []byte(info.version),
		IdeTypeView:          []byte(info.kind),
		ExtensionNameView:    []byte(info.kind),
		ExtensionVersionView: []byte(info.version),
		APIKeyView:           []byte(wireKey),
		LocaleView:           []byte("en"),
		OSView:               []byte(devinOS(runtime.GOOS)),
		UserJWTView:          []byte(jwt),
	}
}

func discoveryMetadata(key string) *wire.Metadata {
	return &wire.Metadata{
		IdeNameView:            []byte(discoveryClientName),
		IdeVersionView:         []byte(discoveryClientVersion),
		ExtensionNameView:      []byte(discoveryClientName),
		ExtensionVersionView:   []byte(discoveryClientVersion),
		APIKeyView:             []byte(encodeCredential(key)),
		LocaleView:             []byte("en"),
		OSView:                 []byte(devinOS(runtime.GOOS)),
		SupportedModelDisplays: discoveryDisplays,
	}
}

func encodeChat(req model.Request, input chatInput) ([]byte, int, error) {
	prompts, err := buildPrompts(req, input.cascade, input.sigCache)
	if err != nil {
		return nil, 0, err
	}
	googleSchema := isGeminiModel(req.Model, input.chatModelUID)
	tools, err := toolDefinitions(req.Tools, googleSchema)
	if err != nil {
		return nil, 0, err
	}
	message := wire.GetChatMessageRequest{
		Metadata:                 metadata(input.client, input.wireKey, input.jwt),
		PromptView:               []byte(req.System),
		Prompts:                  prompts,
		RequestType:              requestCascade,
		Configuration:            completionConfiguration(input.maxTokens),
		Tools:                    tools,
		DisableParallelToolCalls: !input.supportsParallel,
		ToolChoice:               &wire.ChatToolChoice{ChoiceNumber: 1, ChoiceView: []byte("auto")},
		SystemPromptCache:        &wire.PromptCacheOptions{Type: cacheEphemeral},
		ConversationIDView:       []byte(input.cascade),
		PlannerMode:              plannerDefault,
		ChatModelUIDView:         []byte(input.chatModelUID),
		ExecutionIDView:          []byte(input.execution),
		ModelAssignmentJWTView:   []byte(input.assignmentJWT),
	}
	historyBytes := shrinkableHistorySize(req.Messages, prompts)
	return wire.AppendGetChatMessageRequest(nil, &message), historyBytes, nil
}

func shrinkableHistorySize(messages []model.Message, prompts []wire.ChatMessagePrompt) int {
	tail := activeTailPromptCount(messages, prompts)
	shrinkable := prompts
	if tail > 0 && tail <= len(prompts) {
		shrinkable = prompts[:len(prompts)-tail]
	}
	if len(shrinkable) == 0 {
		return 0
	}
	return len(wire.AppendGetChatMessageRequest(nil, &wire.GetChatMessageRequest{Prompts: shrinkable}))
}

func activeTailPromptCount(messages []model.Message, prompts []wire.ChatMessagePrompt) int {
	if len(messages) == 0 || len(prompts) == 0 {
		return 0
	}
	last := messages[len(messages)-1]
	if !isUserLikePromptMessage(last) {
		return 0
	}
	count := 1
	if last.Role == "developer" {
		for i := len(messages) - 2; i >= 0; i-- {
			if !isUserLikePromptMessage(messages[i]) {
				break
			}
			count++
		}
	}
	return count
}

func isUserLikePromptMessage(msg model.Message) bool {
	if msg.Role != "user" && msg.Role != "developer" {
		return false
	}
	return msg.Text != "" || len(msg.ToolResults) == 0
}

func buildRouterPrompt(messages []model.Message) *wire.ChatMessagePrompt {
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if !isUserLikePromptMessage(msg) {
			continue
		}
		return &wire.ChatMessagePrompt{
			Source:     sourceUser,
			PromptView: []byte(msg.Text),
			Images:     devinImages(msg.Images),
		}
	}
	return nil
}

func completionConfiguration(maxTokens int) *wire.CompletionConfiguration {
	return &wire.CompletionConfiguration{
		NumCompletions: 1,
		MaxTokens:      uint64(max(maxTokens, 1)),
		MaxNewlines:    400,
		Temperature:    1,
		TopK:           40,
		TopP:           float64(float32(0.95)),
	}
}

func toolDefinitions(tools []model.Tool, normalizeGoogle bool) ([]wire.ChatToolDefinition, error) {
	definitions := make([]wire.ChatToolDefinition, len(tools))
	for index, tool := range tools {
		schema, err := toolSchemaBytes(tool, normalizeGoogle)
		if err != nil {
			return nil, err
		}
		definitions[index] = wire.ChatToolDefinition{
			NameView:        []byte(tool.Name),
			DescriptionView: []byte(tool.Description),
			JSONSchemaView:  schema,
		}
	}
	return definitions, nil
}

func toolSchemaBytes(tool model.Tool, normalizeGoogle bool) ([]byte, error) {
	schema := []byte(tool.JSONSchema())
	if tool.Freeform {
		var buffer bytes.Buffer
		encoder := model.NewJSONEncoder(&buffer)
		encoder.FreeformSchema()
		if err := encoder.Err(); err != nil {
			return nil, fmt.Errorf("devin: encode freeform schema: %w", err)
		}
		schema = buffer.Bytes()
	}
	if !normalizeGoogle {
		return schema, nil
	}
	return normalizeSchemaForGoogle(schema)
}

type promptBuilder struct {
	modelID  string
	cascade  string
	sigCache *signatureCache
	ids      callIDs
	prompts  []wire.ChatMessagePrompt
}

func buildPrompts(req model.Request, cascade string, sigCache *signatureCache) ([]wire.ChatMessagePrompt, error) {
	builder := promptBuilder{
		modelID:  req.Model,
		cascade:  cascade,
		sigCache: sigCache,
		ids:      newCallIDs(),
		prompts:  make([]wire.ChatMessagePrompt, 0, len(req.Messages)+2),
	}
	for _, message := range req.Messages {
		for _, call := range message.ToolCalls {
			builder.ids.assign(call.ID)
		}
	}
	for index, message := range req.Messages {
		if err := builder.add(index, message); err != nil {
			return nil, err
		}
	}
	return builder.prompts, nil
}

func (b *promptBuilder) add(index int, message model.Message) error {
	if message.Role == "assistant" {
		return b.addAssistant(index, message)
	}
	for _, result := range message.ToolResults {
		if result.ID == "" {
			return fmt.Errorf("devin: tool result %q has no call id", result.Name)
		}
		wireID := b.ids.resolve(result.ID)
		b.prompts = append(b.prompts, wire.ChatMessagePrompt{
			MessageIDView:     []byte(messageID(b.cascade, index, "tool\x00"+wireID)),
			Source:            sourceTool,
			PromptView:        []byte(model.ToolResultText(result.Output)),
			ToolCallIDView:    []byte(wireID),
			ToolResultIsError: result.IsError,
		})
	}
	if message.Text != "" || len(message.ToolResults) == 0 {
		b.prompts = append(b.prompts, wire.ChatMessagePrompt{
			MessageIDView: []byte(messageID(b.cascade, index, "user")),
			Source:        sourceUser,
			PromptView:    []byte(message.Text),
			Images:        devinImages(message.Images),
		})
	}
	return nil
}

func (b *promptBuilder) addAssistant(index int, message model.Message) error {
	signed, hasSig := b.messageSignature(message)
	calls, err := b.assistantToolCalls(message.ToolCalls)
	if err != nil {
		return err
	}
	promptText, thinkingText := assistantContentText(message, hasSig)
	if promptText == "" && thinkingText == "" && !hasSig && len(calls) == 0 {
		return nil
	}
	b.prompts = append(b.prompts, wire.ChatMessagePrompt{
		MessageIDView:         []byte(messageID(b.cascade, index, "assistant")),
		Source:                sourceAssistant,
		PromptView:            []byte(promptText),
		ThinkingView:          []byte(thinkingText),
		SignatureView:         []byte(signed.Signature),
		SignatureTypeView:     []byte(signed.Type),
		SignatureModelUIDView: []byte(signed.ModelUID),
		ToolCalls:             calls,
	})
	return nil
}

func (b *promptBuilder) messageSignature(message model.Message) (thoughtSignature, bool) {
	for _, call := range message.ToolCalls {
		if sig, ok := decodeThoughtSignature(call.Signature); ok {
			return sig, true
		}
	}
	if b.sigCache != nil {
		if raw := b.sigCache.get(b.modelID, message.Reasoning, message.Text); raw != "" {
			return decodeThoughtSignature(raw)
		}
	}
	return thoughtSignature{}, false
}

func (b *promptBuilder) assistantToolCalls(toolCalls []model.ToolCall) ([]wire.ChatToolCall, error) {
	calls := make([]wire.ChatToolCall, 0, len(toolCalls))
	for _, call := range toolCalls {
		if call.ID == "" || call.Name == "" {
			continue
		}
		args, err := callArguments(call)
		if err != nil {
			return nil, err
		}
		calls = append(calls, wire.ChatToolCall{
			IDView:        []byte(b.ids.resolve(call.ID)),
			NameView:      []byte(call.Name),
			ArgumentsView: args,
		})
	}
	return calls, nil
}

func assistantContentText(message model.Message, hasSig bool) (string, string) {
	if hasSig {
		return message.Text, message.Reasoning
	}
	text := message.Text
	if message.Reasoning != "" {
		text = message.Reasoning + "\n" + text
	}
	return text, ""
}

func callArguments(call model.ToolCall) ([]byte, error) {
	if !call.Freeform {
		return call.Args, nil
	}
	args := append(make([]byte, 0, len(call.Args)+16), `{"input":`...)
	args, err := jsontext.AppendQuote(args, call.Args)
	if err != nil {
		return nil, fmt.Errorf("devin: encode freeform call %s: %w", call.Name, err)
	}
	return append(args, '}'), nil
}

func devinImages(images []model.Image) []wire.ImageData {
	out := make([]wire.ImageData, len(images))
	for index, image := range images {
		out[index] = wire.ImageData{Base64DataView: []byte(base64.StdEncoding.EncodeToString(image.Data)), MimeTypeView: []byte(image.Mime)}
	}
	return out
}

func messageID(cascade string, index int, role string) string {
	digest := sha256.Sum256([]byte(cascade + "\x00" + strconv.Itoa(index) + "\x00" + role))
	hexed := hex.EncodeToString(digest[:16])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32]
}

type callIDs struct {
	wire map[string]string
	used map[string]bool
}

func newCallIDs() callIDs {
	return callIDs{wire: make(map[string]string), used: make(map[string]bool)}
}

func (c callIDs) assign(original string) {
	if _, ok := c.wire[original]; ok || original == "" {
		return
	}
	base := restrictCallID(original)
	candidate := base
	for counter := 2; c.used[candidate]; counter++ {
		suffix := "_dup" + strconv.Itoa(counter)
		candidate = base[:min(len(base), toolCallIDMax-len(suffix))] + suffix
	}
	c.used[candidate] = true
	c.wire[original] = candidate
}

func (c callIDs) resolve(original string) string {
	c.assign(original)
	return c.wire[original]
}

func restrictCallID(raw string) string {
	out := make([]byte, 0, min(len(raw), toolCallIDMax))
	for _, char := range raw {
		if len(out) == toolCallIDMax {
			break
		}
		if isCallIDChar(char) {
			out = utf8.AppendRune(out, char)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}

func isCallIDChar(char rune) bool {
	return char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_'
}
