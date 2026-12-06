package tui

import (
	"encoding/json/jsontext"
	"testing"
)

func TestDeltaDecoderIgnoresUnknownMembers(t *testing.T) {
	cases := map[string]string{
		"scalar before":  `{"future":7,"threadId":"t1","turnId":"u1","itemId":"i1","delta":"hé\n"}`,
		"object before":  `{"threadId":"t1","extra":{"delta":"wrong","n":[1,2]},"turnId":"u1","itemId":"i1","delta":"hé\n"}`,
		"array before":   `{"threadId":"t1","turnId":"u1","itemId":"i1","extra":[{"delta":"wrong"},null,"x"],"delta":"hé\n"}`,
		"scalar after":   `{"threadId":"t1","turnId":"u1","itemId":"i1","delta":"hé\n","future":null}`,
		"object after":   `{"threadId":"t1","turnId":"u1","itemId":"i1","delta":"hé\n","extra":{"a":{"b":true}}}`,
		"array after":    `{"threadId":"t1","turnId":"u1","itemId":"i1","delta":"hé\n","extra":[[],{},false]}`,
		"string unknown": `{"threadId":"t1","turnId":"u1","itemId":"i1","delta":"hé\n","itemIdx":"i2"}`,
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			var d deltaDecoder
			if err := d.decode(jsontext.Value(params)); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if d.threadID != "t1" || d.turnID != "u1" || d.itemID != "i1" || string(d.text) != "hé\n" {
				t.Fatalf("decoded thread=%q turn=%q item=%q text=%q", d.threadID, d.turnID, d.itemID, d.text)
			}
		})
	}
}

func TestDecodeParamsIgnoresUnknownMembers(t *testing.T) {
	params := jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"i1","future":{"x":[1]},"command":"ls","cwd":"/tmp","reason":"why","extra":3}`)
	got, err := decodeApproval("item/commandExecution/requestApproval", params)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.threadID != "t1" || got.turnID != "u1" || got.itemID != "i1" || got.reason != "why" {
		t.Fatalf("decoded %+v", got)
	}
}
