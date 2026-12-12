package anthropic

import (
	"container/list"
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
)

const (
	defaultAnthropicMaxTokens = 64000
	outputFallbackBuffer      = 4000
	signatureCacheLimit       = 256
)

type thinkingMode uint8

const (
	thinkingAdaptive thinkingMode = iota
	thinkingBudget
	thinkingBudgetEffort
	thinkingNone
)

type modelProfile struct {
	maxTokens int
	mode      thinkingMode
}

type thinkingSpec struct {
	maxTokens    int
	mode         thinkingMode
	budgetTokens int
	effort       string
}

func resolveThinkingSpec(modelID, reasoning string) thinkingSpec {
	profile := classifyModel(modelID)
	if !thinkingEnabled(reasoning) || profile.mode == thinkingNone {
		return thinkingSpec{maxTokens: profile.maxTokens, mode: thinkingNone}
	}
	switch profile.mode {
	case thinkingAdaptive:
		return thinkingSpec{
			maxTokens: profile.maxTokens,
			mode:      thinkingAdaptive,
			effort:    anthropicEffort(reasoning),
		}
	case thinkingBudget:
		return thinkingSpec{
			maxTokens:    profile.maxTokens,
			mode:         thinkingBudget,
			budgetTokens: boundedBudget(reasoning, profile.maxTokens),
		}
	case thinkingBudgetEffort:
		return thinkingSpec{
			maxTokens:    profile.maxTokens,
			mode:         thinkingBudgetEffort,
			budgetTokens: boundedBudget(reasoning, profile.maxTokens),
			effort:       anthropicEffort(reasoning),
		}
	case thinkingNone:
		return thinkingSpec{maxTokens: profile.maxTokens, mode: thinkingNone}
	}
	return thinkingSpec{maxTokens: profile.maxTokens, mode: thinkingNone}
}

func boundedBudget(reasoning string, maxTokens int) int {
	desired := budgetForReasoning(reasoning)
	if maxTokens <= outputFallbackBuffer {
		return max(maxTokens/2, 1)
	}
	return min(desired, maxTokens-outputFallbackBuffer)
}

func budgetForReasoning(reasoning string) int {
	switch reasoning {
	case "minimal":
		return 1024
	case "low":
		return 4096
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh", "max":
		return 32768
	default:
		return 16384
	}
}

func classifyModel(modelID string) modelProfile {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if _, after, ok := strings.Cut(id, "/"); ok {
		id = after
	}
	if strings.HasPrefix(id, "glm-") {
		return classifyGLM(id)
	}
	if strings.HasPrefix(id, "minimax-") {
		return classifyMiniMax(id)
	}
	if strings.HasPrefix(id, "claude-") {
		return classifyClaude(id)
	}
	return modelProfile{maxTokens: defaultAnthropicMaxTokens, mode: thinkingAdaptive}
}

func classifyGLM(id string) modelProfile {
	major, minor, ok := parseVersionFromID(strings.TrimPrefix(id, "glm-"))
	maxTokens := 131072
	if ok && major < 5 {
		maxTokens = 65536
	}
	if ok && (major > 5 || (major == 5 && minor >= 2)) {
		return modelProfile{maxTokens: maxTokens, mode: thinkingBudgetEffort}
	}
	return modelProfile{maxTokens: maxTokens, mode: thinkingBudget}
}

func classifyMiniMax(id string) modelProfile {
	switch {
	case strings.HasPrefix(id, "minimax-m4"):
		return modelProfile{maxTokens: 262144, mode: thinkingAdaptive}
	case strings.HasPrefix(id, "minimax-m3"):
		return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
	default:
		return modelProfile{maxTokens: 64000, mode: thinkingAdaptive}
	}
}

type claudeID struct {
	family     string
	major      int
	minor      int
	hasVersion bool
}

func classifyClaude(id string) modelProfile {
	parsed := parseClaudeFamilyAndVersion(id)
	switch parsed.family {
	case "fable", "mythos":
		return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
	case "opus":
		return classifyOpus(parsed.major, parsed.minor, parsed.hasVersion)
	case "sonnet":
		return classifySonnet(parsed.major, parsed.minor, parsed.hasVersion)
	case "haiku":
		return classifyHaiku(parsed.major, parsed.minor, parsed.hasVersion)
	default:
		return modelProfile{maxTokens: defaultAnthropicMaxTokens, mode: thinkingAdaptive}
	}
}

func classifyOpus(major, minor int, hasVersion bool) modelProfile {
	if !hasVersion {
		return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
	}
	if major < 4 {
		return modelProfile{maxTokens: 8192, mode: thinkingNone}
	}
	if major == 4 && minor <= 1 {
		return modelProfile{maxTokens: 32000, mode: thinkingBudget}
	}
	if major == 4 && minor <= 5 {
		return modelProfile{maxTokens: 64000, mode: thinkingBudgetEffort}
	}
	return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
}

func classifySonnet(major, minor int, hasVersion bool) modelProfile {
	if !hasVersion {
		return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
	}
	if major < 3 || (major == 3 && minor < 7) {
		return modelProfile{maxTokens: 8192, mode: thinkingNone}
	}
	if major < 4 || (major == 4 && minor <= 5) {
		return modelProfile{maxTokens: 64000, mode: thinkingBudget}
	}
	if major == 4 {
		return modelProfile{maxTokens: 64000, mode: thinkingAdaptive}
	}
	return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
}

func classifyHaiku(major, minor int, hasVersion bool) modelProfile {
	if !hasVersion {
		return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
	}
	if major < 4 || (major == 4 && minor < 5) {
		return modelProfile{maxTokens: 8192, mode: thinkingNone}
	}
	if major == 4 || (major == 5 && minor < 5) {
		return modelProfile{maxTokens: 64000, mode: thinkingBudget}
	}
	return modelProfile{maxTokens: 128000, mode: thinkingAdaptive}
}

func parseClaudeFamilyAndVersion(id string) claudeID {
	parts := strings.Split(strings.TrimPrefix(id, "claude-"), "-")
	var family string
	var numbers []int
	for _, part := range parts {
		if isClaudeFamily(part) {
			family = part
			continue
		}
		numbers = appendVersionPart(numbers, part)
	}
	if len(numbers) == 0 {
		return claudeID{family: family}
	}
	minor := 0
	if len(numbers) > 1 {
		minor = numbers[1]
	}
	return claudeID{family: family, major: numbers[0], minor: minor, hasVersion: true}
}

func appendVersionPart(numbers []int, part string) []int {
	major, minor, ok := parseVersionFromID(part)
	if !ok {
		return numbers
	}
	numbers = append(numbers, major)
	if strings.Contains(part, ".") || (len(part) == 2 && major >= 1 && major <= 9) {
		numbers = append(numbers, minor)
	}
	return numbers
}

func isClaudeFamily(part string) bool {
	switch part {
	case "opus", "sonnet", "haiku", "fable", "mythos":
		return true
	default:
		return false
	}
}

func parseVersionFromID(token string) (int, int, bool) {
	if len(token) == 8 && isAllDigits(token) {
		return 0, 0, false
	}
	if majorStr, minorStr, ok := strings.Cut(token, "."); ok {
		major, err1 := strconv.Atoi(majorStr)
		minor, err2 := strconv.Atoi(minorStr)
		if err1 == nil && err2 == nil {
			return major, minor, true
		}
	}
	if len(token) == 2 && isAllDigits(token) {
		return int(token[0] - '0'), int(token[1] - '0'), true
	}
	if isAllDigits(token) {
		major, err := strconv.Atoi(token)
		return major, 0, err == nil
	}
	return 0, 0, false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func encodeThinkingSpec(encoder *model.JSONEncoder, spec thinkingSpec) {
	if spec.mode == thinkingNone {
		return
	}
	encoder.Key("thinking")
	encoder.BeginObject()
	if spec.mode == thinkingAdaptive {
		encoder.StringKey("type", "adaptive")
		encoder.StringKey("display", "summarized")
	} else {
		encoder.StringKey("type", "enabled")
		encoder.IntKey("budget_tokens", spec.budgetTokens)
		encoder.StringKey("display", "summarized")
	}
	encoder.EndObject()
	if spec.effort != "" {
		encoder.Key("output_config")
		encoder.BeginObject()
		encoder.StringKey("effort", spec.effort)
		encoder.EndObject()
	}
}

type cachedThinking struct {
	signature string
	redacted  []string
}

type signatureCacheEntry struct {
	key   [32]byte
	value cachedThinking
}

type thinkingSignatureCache struct {
	mu      sync.Mutex
	limit   int
	order   *list.List
	entries map[[32]byte]*list.Element
}

var defaultSignatureCache = newThinkingSignatureCache(signatureCacheLimit)

func newThinkingSignatureCache(limit int) *thinkingSignatureCache {
	return &thinkingSignatureCache{
		limit:   limit,
		order:   list.New(),
		entries: make(map[[32]byte]*list.Element, limit),
	}
}

func signatureCacheKey(text, reasoning string) [32]byte {
	return sha256.Sum256([]byte(text + "\x00" + reasoning))
}

func (c *thinkingSignatureCache) get(text, reasoning string) (cachedThinking, bool) {
	key := signatureCacheKey(text, reasoning)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return cachedThinking{}, false
	}
	c.order.MoveToFront(elem)
	entry := elem.Value.(signatureCacheEntry)
	return cachedThinking{
		signature: entry.value.signature,
		redacted:  slices.Clone(entry.value.redacted),
	}, true
}

func (c *thinkingSignatureCache) put(text, reasoning, signature string, redacted []string) {
	if c.limit <= 0 || (signature == "" && len(redacted) == 0) {
		return
	}
	key := signatureCacheKey(text, reasoning)
	val := cachedThinking{signature: signature, redacted: slices.Clone(redacted)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		elem.Value = signatureCacheEntry{key: key, value: val}
		c.order.MoveToFront(elem)
		return
	}
	if c.order.Len() >= c.limit {
		back := c.order.Back()
		if back != nil {
			delete(c.entries, back.Value.(signatureCacheEntry).key)
			c.order.Remove(back)
		}
	}
	elem := c.order.PushFront(signatureCacheEntry{key: key, value: val})
	c.entries[key] = elem
}
