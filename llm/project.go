package model

import (
	"slices"
	"strconv"
	"unicode/utf8"
)

const maxToolCallIDBytes = 64

var effortLadder = [...]string{"minimal", "low", "medium", "high", "xhigh", "max"}

func AutoEffortLevel(level string) bool {
	return level == "low" || level == "medium" || level == "high" || level == "xhigh"
}

func DefaultEffort(levels []string) string {
	if slices.Contains(levels, "medium") {
		return "medium"
	}
	if len(levels) > 0 {
		return levels[0]
	}
	return "none"
}

func ClampEffort(requested string, supported []string) string {
	if requested == "" || requested == "default" || requested == "auto" || len(supported) == 0 {
		return ""
	}
	if slices.Contains(supported, requested) {
		return requested
	}
	rank := effortRank(requested)
	if rank < 0 {
		return ""
	}
	for candidate := rank - 1; candidate >= 0; candidate-- {
		if slices.Contains(supported, effortLadder[candidate]) {
			return effortLadder[candidate]
		}
	}
	return ""
}

func effortRank(level string) int {
	for index, candidate := range effortLadder {
		if candidate == level {
			return index
		}
	}
	return -1
}

func ProjectMessages(messages []Message, sourceWire, targetWire string) []Message {
	if len(messages) == 0 {
		return nil
	}
	ids := newIDBijection()
	for _, msg := range messages {
		for _, call := range msg.ToolCalls {
			ids.assign(call.ID)
		}
		for _, result := range msg.ToolResults {
			ids.assign(result.ID)
		}
	}
	stripSignatures := sourceWire != "" && targetWire != "" && sourceWire != targetWire
	projected := make([]Message, len(messages))
	for index, msg := range messages {
		projected[index] = projectMessage(msg, ids, stripSignatures)
	}
	return projected
}

func projectMessage(msg Message, ids idBijection, stripSignatures bool) Message {
	out := msg
	out.ToolCalls = projectToolCalls(msg.ToolCalls, ids, stripSignatures)
	out.ToolResults = projectToolResults(msg.ToolResults, ids)
	if len(msg.Images) > 0 {
		out.Images = slices.Clone(msg.Images)
	}
	return out
}

func projectToolCalls(calls []ToolCall, ids idBijection, stripSignatures bool) []ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]ToolCall, len(calls))
	for index, call := range calls {
		out[index] = projectToolCall(call, ids, stripSignatures)
	}
	return out
}

func projectToolCall(call ToolCall, ids idBijection, stripSignatures bool) ToolCall {
	if call.ID != "" {
		call.ID = ids.resolve(call.ID)
	}
	if stripSignatures {
		call.Signature = ""
		call.RedactedThinking = nil
		return call
	}
	if len(call.RedactedThinking) > 0 {
		call.RedactedThinking = slices.Clone(call.RedactedThinking)
	}
	return call
}

func projectToolResults(results []ToolResult, ids idBijection) []ToolResult {
	if len(results) == 0 {
		return nil
	}
	out := make([]ToolResult, len(results))
	for index, result := range results {
		if result.ID != "" {
			result.ID = ids.resolve(result.ID)
		}
		out[index] = result
	}
	return out
}

type idBijection struct {
	forward map[string]string
	used    map[string]bool
}

func newIDBijection() idBijection {
	return idBijection{
		forward: make(map[string]string),
		used:    make(map[string]bool),
	}
}

func (b idBijection) assign(original string) {
	if original == "" {
		return
	}
	if _, exists := b.forward[original]; exists {
		return
	}
	base := sanitizeCallID(original)
	candidate := base
	for counter := 2; b.used[candidate]; counter++ {
		suffix := "_" + strconv.Itoa(counter)
		prefixLen := min(len(base), maxToolCallIDBytes-len(suffix))
		candidate = base[:prefixLen] + suffix
	}
	b.used[candidate] = true
	b.forward[original] = candidate
}

func (b idBijection) resolve(original string) string {
	b.assign(original)
	return b.forward[original]
}

func sanitizeCallID(raw string) string {
	out := make([]byte, 0, min(len(raw), maxToolCallIDBytes))
	for _, r := range raw {
		if len(out) == maxToolCallIDBytes {
			break
		}
		if isSafeCallIDRune(r) {
			out = utf8.AppendRune(out, r)
		} else {
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "call"
	}
	return string(out)
}

func isSafeCallIDRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}
