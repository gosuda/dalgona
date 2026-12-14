package anthropic

import (
	"net/http"
	"strings"

	model "github.com/gosuda/dalgona/llm"
)

func supportsPerMessageEffort(id string) bool {
	if !strings.HasPrefix(id, "claude-") {
		return false
	}
	version := parseClaudeFamilyAndVersion(id)
	switch version.family {
	case "opus":
		return version.major >= 5
	case "fable", "mythos":
		return atLeastClaude5(version, 1)
	case "sonnet":
		return atLeastClaude5(version, 5)
	case "haiku":
		return version.major == 5 && version.minor == 5
	}
	return false
}

func atLeastClaude5(version claudeID, minor int) bool {
	return version.major > 5 || version.major == 5 && version.minor >= minor
}

func addEffortBeta(header http.Header) {
	value := "mid-conversation-output-config-2026-07-01"
	if current := header.Get("anthropic-beta"); current != "" {
		value = current + "," + value
	}
	header.Set("anthropic-beta", value)
}

func encodeEffortChange(encoder *model.JSONEncoder, effort string) {
	encoder.BeginObject()
	encoder.StringKey("role", "system")
	encoder.Key("content")
	encoder.BeginArray()
	encoder.EndArray()
	encoder.Key("output_config")
	encoder.BeginObject()
	encoder.StringKey("effort", anthropicEffort(effort))
	encoder.EndObject()
	encoder.EndObject()
}
