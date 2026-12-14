package model

import (
	"fmt"
	"slices"
	"strings"
)

type Preset struct {
	Default string
	Smol    string
	Slow    string
}

var Presets = map[string]Preset{
	"openai":      {Default: "gpt-6.2-sol", Smol: "gpt-6-luna", Slow: "gpt-6.3-astra"},
	"chatgpt":     {Default: "gpt-6.2-sol", Smol: "gpt-6-luna", Slow: "gpt-6.3-astra"},
	"anthropic":   {Default: "claude-opus-5-5", Smol: "claude-haiku-5-5", Slow: "claude-fable-5-2"},
	"google":      {Default: "gemini-3.8-flash", Smol: "gemini-3.5-flash-lite", Slow: "gemini-4-carbon"},
	"xai":         {Default: "grok-4.6", Smol: "grok-4.20-0309-non-reasoning", Slow: "grok-4.7"},
	"muse-code":   {Default: "muse-spark-1.3", Smol: "muse-ember-1.0", Slow: "muse-wonder-1.0"},
	"devin":       {Default: "swe-1-6", Smol: "swe-1-6", Slow: "swe-1-6"},
	"cursor":      {Default: "claude-opus-5-5", Smol: "claude-haiku-5-5", Slow: "claude-fable-5-1"},
	"antigravity": {Default: "gemini-3.8-flash", Smol: "gemini-3.5-flash-lite", Slow: "gemini-4-carbon"},
	"copilot":     {Default: "gpt-6.1-sol", Smol: "gpt-6-luna-1m", Slow: "gpt-6-astra-1m"},
	"zai":         {Default: "glm-5.3", Smol: "glm-5.3-flash", Slow: "glm-5.4"},
	"openrouter":  {Default: "anthropic/claude-opus-5.5", Smol: "anthropic/claude-haiku-5.5", Slow: "anthropic/claude-fable-5.2"},
	"deepseek":    {Default: "deepseek-v4-pro", Smol: "deepseek-flash", Slow: "deepseek-v4-pro"},
	"opencode-go": {Default: "kimi-k3.1-pro", Smol: "deepseek-v4.1-flash", Slow: "kimi-k3.1-pro"},
	"commandcode": {Default: "claude-sonnet-5", Smol: "claude-haiku-5-5", Slow: "claude-fable-5-1"},
	"minimax":     {Default: "MiniMax-M4", Smol: "MiniMax-M3.1-Flash", Slow: "MiniMax-M4"},
	"qwen":        {Default: "qwen3.7-plus", Smol: "qwen3.8-flash", Slow: "qwen3.8-max"},
	"kimi":        {Default: "k3.1-pro", Smol: "k3.1-pro", Slow: "k3.1-pro"},
	"moonshot":    {Default: "kimi-k3.1-pro", Smol: "kimi-k3.1-pro", Slow: "kimi-k3.1-pro"},
}

func PresetFor(provider string) (Preset, bool) {
	preset, ok := Presets[provider]
	return preset, ok
}

var reasoningLowToMax = []string{"low", "medium", "high", "xhigh", "max"}

var presetCapabilities = map[string]Model{
	"openai/gpt-6.1-sol":           {ID: "gpt-6.1-sol", Efforts: reasoningLowToMax},
	"openai/gpt-6.2-sol":           {ID: "gpt-6.2-sol", Efforts: reasoningLowToMax},
	"openai/gpt-6.3-astra":         {ID: "gpt-6.3-astra", Efforts: reasoningLowToMax},
	"openai/gpt-6-luna":            {ID: "gpt-6-luna"},
	"openai/gpt-6-astra":           {ID: "gpt-6-astra", Efforts: reasoningLowToMax},
	"chatgpt/gpt-6.1-sol":          {ID: "gpt-6.1-sol", Efforts: reasoningLowToMax},
	"chatgpt/gpt-6.2-sol":          {ID: "gpt-6.2-sol", Efforts: reasoningLowToMax},
	"chatgpt/gpt-6.3-astra":        {ID: "gpt-6.3-astra", Efforts: reasoningLowToMax},
	"chatgpt/gpt-6-luna":           {ID: "gpt-6-luna"},
	"chatgpt/gpt-6-astra":          {ID: "gpt-6-astra", Efforts: reasoningLowToMax},
	"anthropic/claude-opus-5-5":    {ID: "claude-opus-5-5", Context: 1_000_000, CacheSafeEffort: true},
	"anthropic/claude-haiku-5-5":   {ID: "claude-haiku-5-5", CacheSafeEffort: true},
	"anthropic/claude-fable-5-1":   {ID: "claude-fable-5-1", CacheSafeEffort: true},
	"anthropic/claude-fable-5-2":   {ID: "claude-fable-5-2", Context: 1_000_000, CacheSafeEffort: true},
	"google/gemini-3.8-flash":      {ID: "gemini-3.8-flash"},
	"google/gemini-3.5-flash-lite": {ID: "gemini-3.5-flash-lite"},
	"google/gemini-4-carbon":       {ID: "gemini-4-carbon"},
	"google/gemini-4-argon":        {ID: "gemini-4-argon", Context: 1_048_576},
}

func SupportsConfigurationUpdate(id string) bool {
	version, suffix, _ := strings.Cut(strings.TrimPrefix(id, "gpt-"), "-")
	major, minor, dot := strings.Cut(version, ".")
	if !strings.HasPrefix(id, "gpt-") || major != "6" || dot && minor == "" {
		return false
	}
	if strings.Trim(minor, "0123456789") != "" {
		return false
	}
	return !strings.Contains("-"+suffix+"-", "-pro-")
}

func Capabilities(provider, modelID string) (Model, bool) {
	capability, ok := presetCapabilities[provider+"/"+modelID]
	capability.Efforts = slices.Clone(capability.Efforts)
	if provider == "openai" {
		capability.CacheSafeEffort = SupportsConfigurationUpdate(modelID)
	}
	return capability, ok
}

func ResolveRole(role, threadModel string, offered []string) (string, string) {
	if strings.Contains(role, "/") {
		return role, ""
	}
	if !slices.Contains([]string{"smol", "slow", "advisor"}, role) {
		return threadModel, ""
	}
	provider, _, err := ParseModelID(threadModel)
	if err != nil {
		return threadModel, ""
	}
	candidate, ok := rolePreset(provider, role, offered)
	if !ok {
		return threadModel, ""
	}
	presetID := provider + "/" + candidate
	for _, id := range offered {
		if id == candidate || id == presetID {
			return presetID, ""
		}
	}
	return threadModel, fmt.Sprintf("roles.%s preset %s is not offered; using %s", role, presetID, threadModel)
}

func rolePreset(provider, role string, offered []string) (string, bool) {
	preset, ok := Presets[provider]
	if !ok {
		if len(offered) == 0 {
			return "", false
		}
		return strings.TrimPrefix(offered[0], provider+"/"), true
	}
	if role == "slow" || role == "advisor" {
		return preset.Slow, true
	}
	return preset.Smol, true
}
