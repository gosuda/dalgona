package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/gosuda/dalgona/dal/model"
)

func (t *Thread) ExportContext(ctx context.Context) ([]byte, uint64, error) {
	type snapshot struct {
		view   view
		prompt requestContext
	}
	s, err := ask(ctx, t, func(a *actor) snapshot {
		return snapshot{a.view(), a.currentContext()}
	})
	if err != nil {
		return nil, 0, err
	}
	if s.prompt.baseGeneration == 0 {
		return nil, 0, errors.New("export: thread has no context yet")
	}
	messages, err := t.messages(s.view)
	if err != nil {
		return nil, 0, err
	}
	head := s.view.head()
	var buf bytes.Buffer
	e := model.NewJSONEncoder(&buf)
	e.BeginObject()
	e.Key("head")
	e.RawToken(jsontext.Uint(head))
	e.StringKey("system", s.prompt.system())
	e.Key("messages")
	e.BeginArray()
	for _, message := range withoutImages(messages) {
		encodeContextMessage(e, message)
	}
	e.EndArray()
	e.EndObject()
	if err = e.Err(); err != nil {
		return nil, 0, err
	}
	content, err := t.MaskBytes(buf.Bytes())
	return content, head, err
}

func encodeContextMessage(e *model.JSONEncoder, message model.Message) {
	e.BeginObject()
	e.StringKey("role", message.Role)
	e.StringKey("text", message.Text)
	if message.PromptTurn != "" {
		e.StringKey("promptTurn", message.PromptTurn)
	}
	if message.Reasoning != "" {
		e.StringKey("reasoning", message.Reasoning)
	}
	if len(message.ToolCalls) != 0 {
		e.Key("toolCalls")
		e.BeginArray()
		for _, call := range message.ToolCalls {
			encodeContextCall(e, call)
		}
		e.EndArray()
	}
	if len(message.ToolResults) != 0 {
		e.Key("toolResults")
		e.BeginArray()
		for _, result := range message.ToolResults {
			e.BeginObject()
			e.StringKey("id", result.ID)
			e.StringKey("name", result.Name)
			e.ValueKey("output", result.Output)
			e.BoolKey("isError", result.IsError)
			e.EndObject()
		}
		e.EndArray()
	}
	e.EndObject()
}

func encodeContextCall(e *model.JSONEncoder, call model.ToolCall) {
	e.BeginObject()
	e.StringKey("id", call.ID)
	e.StringKey("name", call.Name)
	e.ValueKey("args", call.Args)
	e.BoolKey("freeform", call.Freeform)
	e.BoolKey("resolved", call.Resolved)
	if call.Signature != "" {
		e.StringKey("signature", call.Signature)
	}
	if len(call.RedactedThinking) != 0 {
		e.Key("redactedThinking")
		e.BeginArray()
		for _, block := range call.RedactedThinking {
			e.String(block)
		}
		e.EndArray()
	}
	e.EndObject()
}
