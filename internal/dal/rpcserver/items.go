package rpcserver

import (
	"encoding/json/jsontext"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func toolKind(tool, class string) string {
	switch class {
	case "exec":
		return rpc.KindCommand
	case "edit":
		return rpc.KindFileChange
	case "remote":
		return rpc.KindMCP
	case "":
		return toolKindByName(tool)
	}
	return rpc.KindDynamic
}

func toolKindByName(tool string) string {
	switch tool {
	case "exec":
		return rpc.KindCommand
	case "patch", "apply_patch":
		return rpc.KindFileChange
	}
	if strings.Contains(tool, "__") {
		return rpc.KindMCP
	}
	return rpc.KindDynamic
}

func projectToolResult(it *rpc.Item, e event.ToolCompleted) {
	if it.Type == rpc.KindDynamic && it.Tool == ask.Name {
		switch {
		case e.Output == "Private question closed.", e.Output == ask.TextRestarted, e.Output == ask.TextInterrupted:
			it.Output = e.Output
		case e.Recovered == "interrupted", e.Recovered == "skipped":
			it.Output = e.Recovered
		}
		return
	}
	it.Output, it.ExitCode = e.Output, e.ExitCode
	it.Spill = outputSpill(e.Spill)
}

func splitCommandDelta(text string) (string, string) {
	for i := len(text) - 1; i >= max(0, len(text)-utf8.UTFMax+1); i-- {
		if !utf8.RuneStart(text[i]) {
			continue
		}
		if !utf8.FullRuneInString(text[i:]) {
			return text[:i], strings.Clone(text[i:])
		}
		break
	}
	return text, ""
}

func argString(args jsontext.Value, key string) string {
	var value string
	_ = decodeParams(args, func(name string, d *jsontext.Decoder) error {
		if name != key {
			return d.SkipValue()
		}
		v, err := rpc.ReadString(d)
		value = v
		return err
	})
	return value
}
