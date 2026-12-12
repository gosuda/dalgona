package openai

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json/jsontext"
	"hash"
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

type reasoningHistory struct {
	digest hash.Hash
}

func newReasoningHistory(endpoint, modelID, system string) reasoningHistory {
	h := reasoningHistory{digest: sha256.New()}
	h.add(endpoint)
	h.add(modelID)
	h.add(system)
	return h
}

func (h reasoningHistory) add(value string) {
	h.addBytes([]byte(value))
}

func (h reasoningHistory) addBytes(value []byte) {
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = h.digest.Write(size[:])
	_, _ = h.digest.Write(value)
}

func (h reasoningHistory) appendMessage(message model.Message) {
	h.add(message.Role)
	h.add(message.Text)
	h.add(message.Reasoning)
	for _, call := range message.ToolCalls {
		h.add("call")
		h.add(call.ID)
		h.add(call.Name)
		h.addBytes(call.Args)
		h.add(call.Signature)
		if call.Freeform {
			h.add("freeform")
		}
	}
	for _, result := range message.ToolResults {
		h.add("result")
		h.add(result.ID)
		h.addBytes(result.Output)
	}
	for _, image := range message.Images {
		h.add("image")
		h.add(image.Mime)
		h.addBytes(image.Data)
	}
	h.add("")
}

func (h reasoningHistory) key() [32]byte {
	var key [32]byte
	h.digest.Sum(key[:0])
	return key
}

func (h reasoningHistory) replay(message model.Message) []jsontext.Value {
	h.appendMessage(message)
	if message.Role != "assistant" {
		return nil
	}
	if len(message.ToolCalls) != 0 {
		return collectToolReasoning(message.ToolCalls)
	}
	return decodeReasoningItems(defaultReasoningCache.get(h.key()))
}

func collectToolReasoning(calls []model.ToolCall) []jsontext.Value {
	var out []jsontext.Value
	seen := make(map[string]bool)
	for _, call := range calls {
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

func (c *reasoningCache) get(key [32]byte) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem := c.entries[key]
	if elem == nil {
		return ""
	}
	c.order.MoveToFront(elem)
	return elem.Value.(reasoningCacheEntry).value
}

func (c *reasoningCache) put(key [32]byte, signature string) {
	if c.limit <= 0 || signature == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		elem.Value = reasoningCacheEntry{key: key, value: signature}
		c.order.MoveToFront(elem)
		return
	}
	if c.order.Len() >= c.limit {
		back := c.order.Back()
		delete(c.entries, back.Value.(reasoningCacheEntry).key)
		c.order.Remove(back)
	}
	c.entries[key] = c.order.PushFront(reasoningCacheEntry{key: key, value: signature})
}
