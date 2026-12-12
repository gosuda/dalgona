package zai

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	json "encoding/json/v2"
)

type jsonTransformTransport struct {
	base      http.RoundTripper
	suffix    string
	transform func([]byte) ([]byte, error)
}

func (t *jsonTransformTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, t.suffix) || req.Body == nil {
		return t.base.RoundTrip(req)
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	updated, err := t.transform(raw)
	if err != nil {
		updated = raw
	}
	cloned := req.Clone(req.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(updated))
	cloned.ContentLength = int64(len(updated))
	cloned.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(updated)), nil
	}
	return t.base.RoundTrip(cloned)
}

func transformAnthropicBody(raw []byte) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return raw, err
	}
	messages, ok := payload["messages"].([]any)
	if !ok {
		return raw, nil
	}
	for _, item := range messages {
		if msg, ok := item.(map[string]any); ok {
			normalizeAnthropicMessage(msg)
		}
	}
	return json.Marshal(payload)
}

func normalizeAnthropicMessage(msg map[string]any) {
	switch content := msg["content"].(type) {
	case string:
		if content == "" {
			msg["content"] = emptyContentFallback
		}
	case []any:
		if len(content) == 0 {
			msg["content"] = []any{map[string]any{"type": "text", "text": emptyContentFallback}}
			return
		}
		for _, item := range content {
			if block, ok := item.(map[string]any); ok {
				normalizeAnthropicBlock(block)
			}
		}
	}
}

func normalizeAnthropicBlock(block map[string]any) {
	blockType, _ := block["type"].(string)
	switch blockType {
	case "tool_result":
		mirrorToolResultID(block)
		normalizeToolResultContent(block)
	case "text":
		if text, ok := block["text"].(string); ok && text == "" {
			block["text"] = emptyContentFallback
		}
	}
}

func mirrorToolResultID(block map[string]any) {
	toolUseID, _ := block["tool_use_id"].(string)
	existingID, _ := block["id"].(string)
	if toolUseID != "" && existingID == "" {
		block["id"] = toolUseID
	}
}

func normalizeToolResultContent(block map[string]any) {
	switch content := block["content"].(type) {
	case nil:
		block["content"] = emptyContentFallback
	case string:
		if content == "" {
			block["content"] = emptyContentFallback
		}
	case []any:
		if len(content) == 0 {
			block["content"] = emptyContentFallback
		}
	}
}

func transformCodingBody(raw []byte) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return raw, err
	}
	if _, ok := payload["thinking"]; !ok {
		payload["thinking"] = map[string]any{
			"type":           "enabled",
			"clear_thinking": false,
		}
	}
	if _, ok := payload["tool_stream"]; !ok {
		payload["tool_stream"] = true
	}
	return json.Marshal(payload)
}
