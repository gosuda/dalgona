package devin

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
)

const signatureCacheLimit = 256

type thoughtSignature struct {
	Signature string
	Type      string
	ModelUID  string
}

func encodeThoughtSignature(sig, sigType, modelUID string) string {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("signature", sig)
	enc.StringKey("type", sigType)
	enc.StringKey("modelUid", modelUID)
	enc.EndObject()
	return buf.String()
}

type signatureFields struct {
	value    thoughtSignature
	hasSig   bool
	hasType  bool
	hasModel bool
}

func decodeThoughtSignature(raw string) (thoughtSignature, bool) {
	if raw == "" {
		return thoughtSignature{}, false
	}
	if !strings.HasPrefix(raw, "{") {
		return thoughtSignature{Signature: raw}, true
	}
	var fields signatureFields
	dec := jsontext.NewDecoder(bytes.NewReader([]byte(raw)))
	err := model.ReadObjectFields(dec, func(key string) error {
		return readSignatureField(dec, key, &fields)
	})
	if err != nil || model.RequireJSONEOF(dec) != nil {
		return thoughtSignature{}, false
	}
	if !fields.hasSig || fields.value.Signature == "" || !fields.hasType || !fields.hasModel {
		return thoughtSignature{}, false
	}
	return fields.value, true
}

func readSignatureField(dec *jsontext.Decoder, key string, fields *signatureFields) error {
	switch key {
	case "signature":
		val, err := model.ReadString(dec)
		fields.value.Signature, fields.hasSig = val, err == nil
		return err
	case "type":
		val, err := model.ReadString(dec)
		fields.value.Type, fields.hasType = val, err == nil
		return err
	case "modelUid":
		val, err := model.ReadString(dec)
		fields.value.ModelUID, fields.hasModel = val, err == nil
		return err
	default:
		return dec.SkipValue()
	}
}

type signatureCache struct {
	mu    sync.Mutex
	items map[[32]byte]string
	order [][32]byte
}

func (c *signatureCache) put(modelID, reasoning, text, envelope string) {
	if envelope == "" {
		return
	}
	key := signatureCacheKey(modelID, reasoning, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[[32]byte]string, 16)
	}
	if _, exists := c.items[key]; !exists {
		if len(c.order) >= signatureCacheLimit {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.items, evict)
		}
		c.order = append(c.order, key)
	}
	c.items[key] = envelope
}

func (c *signatureCache) get(modelID, reasoning, text string) string {
	key := signatureCacheKey(modelID, reasoning, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.items[key]
}

func signatureCacheKey(modelID, reasoning, text string) [32]byte {
	var h [32]byte
	raw := make([]byte, 0, len(modelID)+len(reasoning)+len(text)+2)
	raw = append(raw, modelID...)
	raw = append(raw, 0)
	raw = append(raw, reasoning...)
	raw = append(raw, 0)
	raw = append(raw, text...)
	h = sha256.Sum256(raw)
	return h
}
