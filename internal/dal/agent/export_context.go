package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"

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
	e := &contextEncoder{JSONEncoder: model.NewJSONEncoder(&buf), host: t.host}
	e.BeginObject()
	e.Key("head")
	e.RawToken(jsontext.Uint(head))
	e.maskedStringKey("system", s.prompt.system())
	e.Key("messages")
	e.BeginArray()
	for _, message := range withoutImages(messages) {
		encodeContextMessage(e, message)
	}
	e.EndArray()
	e.EndObject()
	if e.maskErr != nil {
		return nil, 0, e.maskErr
	}
	if err = e.Err(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), head, nil
}

func encodeContextMessage(e *contextEncoder, message model.Message) {
	e.BeginObject()
	e.maskedStringKey("role", message.Role)
	e.maskedStringKey("text", message.Text)
	if message.PromptTurn != "" {
		e.maskedStringKey("promptTurn", message.PromptTurn)
	}
	if message.Reasoning != "" {
		e.maskedStringKey("reasoning", message.Reasoning)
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
			e.maskedStringKey("id", result.ID)
			e.maskedStringKey("name", result.Name)
			e.maskedValueKey("output", result.Output)
			e.BoolKey("isError", result.IsError)
			e.EndObject()
		}
		e.EndArray()
	}
	e.EndObject()
}

func encodeContextCall(e *contextEncoder, call model.ToolCall) {
	e.BeginObject()
	e.maskedStringKey("id", call.ID)
	e.maskedStringKey("name", call.Name)
	e.maskedValueKey("args", call.Args)
	e.BoolKey("freeform", call.Freeform)
	e.BoolKey("resolved", call.Resolved)
	if call.Signature != "" {
		e.maskedStringKey("signature", call.Signature)
	}
	if len(call.RedactedThinking) != 0 {
		e.Key("redactedThinking")
		e.BeginArray()
		for _, block := range call.RedactedThinking {
			e.maskedString(block)
		}
		e.EndArray()
	}
	e.EndObject()
}

type contextEncoder struct {
	*model.JSONEncoder
	host    *Host
	maskErr error
}

func (e *contextEncoder) maskedString(value string) {
	if e.maskErr != nil {
		return
	}
	var masked string
	masked, e.maskErr = e.host.mask(value)
	e.String(masked)
}

func (e *contextEncoder) maskedStringKey(key, value string) {
	e.Key(key)
	e.maskedString(value)
}

func (e *contextEncoder) maskedValueKey(key string, value jsontext.Value) {
	e.Key(key)
	d := jsontext.NewDecoder(bytes.NewReader(value))
	for e.maskErr == nil && e.Err() == nil {
		token, err := d.ReadToken()
		if err != nil {
			e.maskErr = err
			return
		}
		if token.Kind() == '"' {
			e.maskedString(token.String())
		} else {
			e.RawToken(token)
		}
		if d.StackDepth() == 0 {
			if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
				e.maskErr = errors.New("export: invalid tool JSON")
			}
			return
		}
	}
}
