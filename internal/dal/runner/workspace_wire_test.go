package runner

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"testing"
	"time"
)

func TestShimRootsPreserveWireEscapes(t *testing.T) {
	for _, roots := range [][]string{nil, {}, {"\x00\n\t\"\\<>&雪", "a:b"}} {
		want, err := json.Marshal(roots)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := encodeRoots(roots)
		if err != nil || raw != string(want) {
			t.Fatalf("roots %q, want %q: %v", raw, want, err)
		}
		got, err := splitRoots(raw)
		if err != nil || !reflect.DeepEqual(got, append([]string{}, roots...)) {
			t.Fatalf("roots %#v: %v", got, err)
		}
	}
	for _, bad := range []string{`[] []`, `[1]`, `["a",]`} {
		if _, err := splitRoots(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestWorkspaceWirePreservesOrderEscapesAndZeroFields(t *testing.T) {
	s := "a\n\x00\"\\<>&雪"
	entry := WorkspaceEntry{Name: s, Kind: "file", Size: 1<<55 + 1, ModTime: time.Date(2026, 3, 4, 5, 6, 7, 123, time.UTC), Revision: s, Readable: true, Writable: true}
	for _, req := range []WorkspaceRequest{{}, {Data: []byte{}}, {Op: WorkspaceStage, Root: s, Token: s, Path: s, To: s, Staging: s, Expected: s, Offset: -1, Limit: 1<<56 + 1, Data: []byte{0, 255}, Recursive: true, Replace: true}} {
		checkWorkspaceWire(t, req, encodeWorkspaceRequest, decodeWorkspaceRequest)
	}
	for _, result := range []WorkspaceResult{{}, {Entries: []WorkspaceEntry{}, Data: []byte{}}, {Root: s, Entry: entry, Entries: []WorkspaceEntry{entry, {}}, Revision: s, Total: 1<<55 + 1, Data: []byte{255}, Staging: s}} {
		checkWorkspaceWire(t, result, encodeWorkspaceResult, decodeWorkspaceResult)
	}
	checkWorkspaceWire(t, workspaceOpenParams{Root: s}, encodeWorkspaceOpen, decodeWorkspaceOpen)
	checkWorkspaceWire(t, workspaceTokenParams{Token: s}, encodeWorkspaceToken, decodeWorkspaceToken)
	checkWorkspaceWire(t, workspaceOpened{Token: s, Root: s}, encodeWorkspaceOpened, decodeWorkspaceOpened)
	want, err := json.Marshal(emptyObject())
	if err != nil || !bytes.Equal(emptyObject(), want) {
		t.Fatalf("empty reply %s: %v", want, err)
	}
}

func checkWorkspaceWire[T any](t *testing.T, value T, encode func(T) (jsontext.Value, error), decode func(jsontext.Value) (T, error)) {
	t.Helper()
	want, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := encode(value)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("%T encoded %s, want %s: %v", value, raw, want, err)
	}
	got, err := decode(want)
	if err != nil || !reflect.DeepEqual(got, value) {
		t.Fatalf("decoded %#v, want %#v: %v", got, value, err)
	}
	if _, err := decode(append(want, ' ', '0')); err == nil {
		t.Errorf("%T accepted trailing value", value)
	}
}

func TestWorkspaceWireRejectsMalformedFields(t *testing.T) {
	for _, raw := range []string{`{"path":42}`, `{"offset":1.5}`, `{"recursive":0}`, `{"op":"a","op":"b"}`, `{"dataBase64":"abc"}`} {
		if _, err := decodeWorkspaceRequest(jsontext.Value(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{"entry":{"modTime":"bad"}}`, `{"entries":[{"size":false}]}`, `{"entries":{}}`, `{"dataBase64":"abc"}`} {
		if _, err := decodeWorkspaceResult(jsontext.Value(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
