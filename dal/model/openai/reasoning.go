package openai

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json/jsontext"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
)

const (
	reasoningSignaturePrefix = "openai_rs:"
	reasoningCacheLimit      = 256
)

func encodeReasoningSignature(items []jsontext.Value) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return reasoningSignaturePrefix + string(items[0])
	}
	var buffer bytes.Buffer
	buffer.WriteString(reasoningSignaturePrefix)
	buffer.WriteByte('[')
	for index, item := range items {
		if index > 0 {
			buffer.WriteByte(',')
		}
		buffer.Write(item)
	}
	buffer.WriteByte(']')
	return buffer.String()
}

func decodeReasoningItems(signature string) []jsontext.Value {
	if !strings.HasPrefix(signature, reasoningSignaturePrefix) {
		return nil
	}
	payload := bytes.TrimSpace([]byte(strings.TrimPrefix(signature, reasoningSignaturePrefix)))
	if len(payload) == 0 {
		return nil
	}
	if payload[0] == '{' {
		val := jsontext.Value(payload)
		if !val.IsValid() {
			return nil
		}
		return []jsontext.Value{val}
	}
	if payload[0] != '[' {
		return nil
	}
	return decodeReasoningArray(payload)
}

func decodeReasoningArray(payload []byte) []jsontext.Value {
	decoder := jsontext.NewDecoder(bytes.NewReader(payload))
	var items []jsontext.Value
	err := model.ReadArrayItems(decoder, func(int) error {
		val, readErr := model.ReadValue(decoder)
		if readErr != nil {
			return readErr
		}
		if len(val) > 0 && val[0] == '{' {
			items = append(items, val)
		}
		return nil
	})
	if err != nil || model.RequireJSONEOF(decoder) != nil {
		return nil
	}
	return items
}

func collectReplayReasoning(message model.Message) []jsontext.Value {
	if len(message.ToolCalls) == 0 {
		sig, ok := defaultReasoningCache.get(message.Text, message.Reasoning)
		if !ok {
			return nil
		}
		return decodeReasoningItems(sig)
	}
	var out []jsontext.Value
	seen := make(map[string]bool)
	for _, call := range message.ToolCalls {
		for _, item := range decodeReasoningItems(call.Signature) {
			key := string(item)
			if !seen[key] {
				seen[key] = true
				out = append(out, item)
			}
		}
	}
	return out
}

type reasoningCacheEntry struct {
	key   [32]byte
	value string
}

type reasoningCache struct {
	mu      sync.Mutex
	limit   int
	order   *list.List
	entries map[[32]byte]*list.Element
}

var defaultReasoningCache = newReasoningCache(reasoningCacheLimit)

func newReasoningCache(limit int) *reasoningCache {
	return &reasoningCache{
		limit:   limit,
		order:   list.New(),
		entries: make(map[[32]byte]*list.Element, limit),
	}
}

func reasoningCacheKey(text, reasoning string) [32]byte {
	return sha256.Sum256([]byte(text + "\x00" + reasoning))
}

func (c *reasoningCache) get(text, reasoning string) (string, bool) {
	key := reasoningCacheKey(text, reasoning)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(reasoningCacheEntry).value, true
}

func (c *reasoningCache) put(text, reasoning, signature string) {
	if c.limit <= 0 || signature == "" {
		return
	}
	key := reasoningCacheKey(text, reasoning)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		elem.Value = reasoningCacheEntry{key: key, value: signature}
		c.order.MoveToFront(elem)
		return
	}
	if c.order.Len() >= c.limit {
		back := c.order.Back()
		if back != nil {
			delete(c.entries, back.Value.(reasoningCacheEntry).key)
			c.order.Remove(back)
		}
	}
	elem := c.order.PushFront(reasoningCacheEntry{key: key, value: signature})
	c.entries[key] = elem
}
