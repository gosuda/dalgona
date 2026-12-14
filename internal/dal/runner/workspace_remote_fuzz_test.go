package runner

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"testing"
	"time"
)

func FuzzWorkspaceDecode(f *testing.F) {
	for _, raw := range []string{
		`null`, `{}`, `{} 0`, `{"root":"a\n\u0000\"\\<>&雪","token":"pin"}`,
		`{"op":"stage","root":"/tmp","path":"a","to":"b","expectedRevision":"r","staging":"upload","offset":-1,"limit":72057594037927937,"dataBase64":"AP8=","recursive":true,"replace":false}`,
		`{"entry":{"name":"a","kind":"file","size":36028797018963969,"modTime":"2026-03-04T05:06:07.000000123Z","revision":"r","readable":true,"writable":false},"entries":[{},null],"total":3,"revision":"v"}`,
		`{"entries":[],"dataBase64":""}`, `{"entries":[{"size":false}]}`, `{"entry":{"modTime":"bad"}}`,
		`{"offset":9223372036854775808}`, `{"limit":-9223372036854775809}`, `{"offset":1.5}`, `{"recursive":0}`, `{"op":"a","op":"b"}`, `{"dataBase64":"abc"}`, `{"path":42}`,
	} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		compareWorkspaceDecode(t, raw, decodeWorkspaceOpen)
		compareWorkspaceDecode(t, raw, decodeWorkspaceToken)
		compareWorkspaceDecode(t, raw, decodeWorkspaceOpened)
		req := compareWorkspaceDecode(t, raw, decodeWorkspaceRequest)
		res := compareWorkspaceDecode(t, raw, decodeWorkspaceResult)
		if cap(req.Data) > len(raw) || cap(res.Data) > len(raw) || cap(res.Entries) > len(raw) {
			t.Fatalf("%d wire bytes allocated capacities %d, %d, %d", len(raw), cap(req.Data), cap(res.Data), cap(res.Entries))
		}
	})
}

func compareWorkspaceDecode[T any](t *testing.T, raw []byte, decode func(jsontext.Value) (T, error)) T {
	t.Helper()
	var want T
	refErr := json.Unmarshal(raw, &want)
	got, err := decode(raw)
	if (err == nil) != (refErr == nil) || (err == nil && !reflect.DeepEqual(got, want)) {
		t.Fatalf("%T from %q: got %#v (%v), v2 %#v (%v)", want, raw, got, err, want, refErr)
	}
	return got
}

func FuzzWorkspaceRoundTrip(f *testing.F) {
	f.Add("", "", []byte{}, int64(0), int64(0), false, false)
	f.Add("a\n\x00\"\\<>&雪", "pin", []byte{0, 255}, int64(-1), int64(1<<56+1), true, false)
	f.Add("dir", "file", []byte("data"), int64(1<<63-1), int64(-1<<63), false, true)
	f.Fuzz(func(t *testing.T, root, path string, data []byte, offset, limit int64, recursive, replace bool) {
		stamp := time.Unix(0, offset).UTC()
		entry := WorkspaceEntry{Name: path, Kind: "file", Size: limit, ModTime: stamp, Revision: root, Readable: recursive, Writable: replace}
		req := WorkspaceRequest{Op: WorkspaceOp(path), Root: root, Token: path, Path: path, To: root, Staging: root, Expected: path, Offset: offset, Limit: limit, Data: data, Recursive: recursive, Replace: replace}
		res := WorkspaceResult{Root: root, Entry: entry, Entries: []WorkspaceEntry{entry, {}}, Revision: path, Total: offset, Data: data, Staging: root}
		checkWorkspaceRoundTrip(t, req, encodeWorkspaceRequest, decodeWorkspaceRequest)
		checkWorkspaceRoundTrip(t, res, encodeWorkspaceResult, decodeWorkspaceResult)
		checkWorkspaceRoundTrip(t, workspaceOpenParams{Root: root}, encodeWorkspaceOpen, decodeWorkspaceOpen)
		checkWorkspaceRoundTrip(t, workspaceTokenParams{Token: path}, encodeWorkspaceToken, decodeWorkspaceToken)
		checkWorkspaceRoundTrip(t, workspaceOpened{Root: root, Token: path}, encodeWorkspaceOpened, decodeWorkspaceOpened)
	})
}

func checkWorkspaceRoundTrip[T any](t *testing.T, want T, encode func(T) (jsontext.Value, error), decode func(jsontext.Value) (T, error)) {
	t.Helper()
	raw, err := encode(want)
	if err != nil {
		if _, refErr := json.Marshal(want); refErr == nil {
			t.Fatalf("%T rejected valid value: %v", want, err)
		}
		return
	}
	got, err := decode(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%T via %q: got %#v (%v), want %#v", want, raw, got, err, want)
	}
}
