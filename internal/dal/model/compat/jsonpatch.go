package compat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	json "encoding/json/v2"
)

type JSONObject map[string]jsontext.Value

func ParseJSONObject(raw []byte) (JSONObject, error) {
	var obj JSONObject
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("compat: parse JSON object: %w", err)
	}
	if obj == nil {
		obj = make(JSONObject)
	}
	return obj, nil
}

func MarshalJSONObject(obj JSONObject) ([]byte, error) {
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("compat: marshal JSON object: %w", err)
	}
	return out, nil
}

func (o JSONObject) Set(key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("compat: encode field %s: %w", key, err)
	}
	o[key] = jsontext.Value(encoded)
	return nil
}

func (o JSONObject) Delete(keys ...string) {
	for _, key := range keys {
		delete(o, key)
	}
}

func (o JSONObject) String(key string) (string, bool) {
	raw, ok := o[key]
	if !ok || len(raw) == 0 {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func (o JSONObject) Int(key string) (int, bool) {
	raw, ok := o[key]
	if !ok || len(raw) == 0 {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	return value, true
}

func (o JSONObject) SetThinkingType(enabled bool) error {
	kind := "disabled"
	if enabled {
		kind = "enabled"
	}
	return o.Set("thinking", struct {
		Type string `json:"type"`
	}{Type: kind})
}

func (o JSONObject) PatchMessages(fn func(msg JSONObject) error) error {
	raw, ok := o["messages"]
	if !ok || len(raw) == 0 {
		return nil
	}
	var messages []JSONObject
	if err := json.Unmarshal(raw, &messages); err != nil {
		return fmt.Errorf("compat: decode messages: %w", err)
	}
	for i := range messages {
		if err := fn(messages[i]); err != nil {
			return err
		}
	}
	return o.Set("messages", messages)
}

func ValidateInlineOnlyImages(obj JSONObject) error {
	return obj.PatchMessages(checkMessageInlineImages)
}

func checkMessageInlineImages(msg JSONObject) error {
	raw, ok := msg["content"]
	if !ok || len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var parts []JSONObject
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil
	}
	for _, part := range parts {
		if err := checkImagePartInline(part); err != nil {
			return err
		}
	}
	return nil
}

func checkImagePartInline(part JSONObject) error {
	kind, _ := part.String("type")
	if kind != "image_url" {
		return nil
	}
	rawURL, ok := part["image_url"]
	if !ok || len(rawURL) == 0 {
		return nil
	}
	urlStr := extractImageURL(rawURL)
	if urlStr != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(urlStr)), "data:") {
		return errors.New("compat: remote image URLs are not supported; inline data URLs are required")
	}
	return nil
}

func extractImageURL(raw jsontext.Value) string {
	var direct string
	if json.Unmarshal(raw, &direct) == nil {
		return direct
	}
	var nested struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &nested) == nil {
		return nested.URL
	}
	return ""
}
