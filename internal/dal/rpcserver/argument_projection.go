package rpcserver

import (
	"encoding/json/jsontext"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
)

const argumentsUnavailable = `{"omitted":"Arguments unavailable"}`

func (t *tracker) maskStore() *auth.Store {
	if live, ok := t.sink.(liveSink); ok {
		return live.s.host.Auth()
	}
	return t.pathMasker
}

func maskedArguments(raw jsontext.Value, store *auth.Store) jsontext.Value {
	if len(raw) > contentMaxLimit {
		return jsontext.Value(argumentsUnavailable)
	}
	var failed bool
	mask := func(text string) string {
		if failed || text == "" {
			return ""
		}
		value, err := maskEditText(store, text)
		failed = err != nil
		return value
	}
	decoded, ok := agent.MaskJSONStrings(raw, mask)
	if !ok || !consistentArgumentMasks(raw, decoded, mask) || failed {
		return jsontext.Value(argumentsUnavailable)
	}
	if decoded == string(raw) {
		return raw
	}
	projected := jsontext.Value(decoded)
	if !projected.IsValid() {
		return jsontext.Value(argumentsUnavailable)
	}
	return projected
}

func consistentArgumentMasks(raw jsontext.Value, decoded string, mask func(string) string) bool {
	whole := mask(string(raw))
	if whole == string(raw) || whole == decoded {
		return true
	}
	combined, ok := agent.MaskJSONStrings(jsontext.Value(whole), mask)
	return ok && combined == decoded
}

func (t *tracker) commandLine(call event.ToolCall, line commandLine) commandLine {
	if t.deferred && call.ArgsBlob != nil {
		t.keepBlob(call.ID, fieldArguments, call.ArgsBlob)
	}
	safe := line.withoutCuts()
	if t.deferred && safe == line {
		return line
	}
	args := t.args(call, contentMaxLimit)
	if args.Kind() != jsontext.KindBeginObject || !args.IsValid() {
		return safe
	}
	command := argString(args, "command")
	if command == "" {
		return safe
	}
	return commandLine{command: command, cwd: argString(args, "cwd")}
}

func (line commandLine) withoutCuts() commandLine {
	if strings.HasSuffix(line.cwd, "[truncated]") || line.command == "" && line.cwd == "" {
		line.cwd = "[directory unavailable]"
	}
	if line.command == "" || strings.HasSuffix(line.command, "[truncated]") {
		line.command = "[command unavailable]"
	}
	return line
}
