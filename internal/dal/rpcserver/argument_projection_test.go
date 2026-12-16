package rpcserver

import (
	"encoding/json/jsontext"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const argumentProbe = `{"notes":["sample-abcdefgh",{"sample-\u0069jklmnop":"sample-\u0061bcdefgh"}],"safe":9007199254740993,"flag":false}`

func requireProjectedArguments(t *testing.T, data jsontext.Value) {
	t.Helper()
	if !data.IsValid() || strings.Contains(string(data), "sample-") || strings.Count(string(data), "{{secret:") != 3 {
		t.Error("decoded argument names and values were not all masked")
	}
	if !strings.Contains(string(data), `"safe":9007199254740993`) || !strings.Contains(string(data), `"flag":false`) {
		t.Error("masking lost exact public values")
	}
}

func TestToolArgumentsMaskDecodedNamesAndValuesOnBothTransports(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`sample-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"reader", "fixture__reader"} {
		for _, deferred := range []bool{false, true} {
			tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
			tr.pathMasker, tr.deferred = store, deferred
			sink := &nestedSink{}
			tr.sink = sink
			args := jsontext.Value(argumentProbe)
			tr.apply(1, event.TurnStarted{TurnID: "turn"})
			tr.apply(2, event.AssistantMessage{TurnID: "turn", ToolCalls: []event.ToolCall{{ID: "c", Name: tool, Args: args}}})
			tr.apply(3, event.ApprovalRequested{RequestID: "r", CallID: "c"})
			tr.apply(4, event.ToolStarted{TurnID: "turn", CallID: "c", Tool: tool, Args: args})
			tr.apply(5, event.ToolCompleted{CallID: "c", OK: true})
			requireProjectedArguments(t, sink.starts[0].Arguments)
			requireProjectedArguments(t, sink.completes[0].Arguments)
			if string(args) != argumentProbe {
				t.Fatal("projection rewrote the stored argument bytes")
			}
		}
	}
}

func TestToolArgumentsWithholdUnsafeJSONWithoutErasingTheCall(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	store, err := auth.NewWithPatterns(home, []string{`"sensitive":"[^"]+"`, `sample-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.pathMasker = store
	requireUnavailableArguments(t, tr, `{"sensitive":"raw-marker"}`)
	requireUnavailableArguments(t, tr, `{"x":"raw-marker"} "trailing"`)
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireUnavailableArguments(t, tr, `{"x":"sample-abcdefgh"}`)
}

func requireUnavailableArguments(t *testing.T, tr *tracker, args string) {
	t.Helper()
	it := tr.toolItem(event.ToolCall{ID: "a", Name: "fixture", Args: jsontext.Value(args)}, "read", nil, commandLine{})
	if it.ID != "a" || !it.Arguments.IsValid() || !strings.Contains(string(it.Arguments), "unavailable") || strings.Contains(string(it.Arguments), "raw-marker") || strings.Contains(string(it.Arguments), "sample-") {
		t.Errorf("unsafe projection was not withheld: %q", it.Arguments)
	}
}

func TestNativeCommandNeverDisplaysACutSecretPrefix(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("x", event.MaxCommandBytes-22) + "/"
	raw := prefix + "AKIA" + strings.Repeat("P", 16) + "/public"
	line := event.CutText(raw, event.MaxCommandBytes)
	started := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec", Command: line, Cwd: line}
	started.Args = jsontext.Value(`{"command":"` + raw + `","cwd":"` + raw + `"}`)
	it, _ := commandItem(t, &argsStore{}, true, started)
	for _, text := range []string{it.Command, it.Cwd} {
		if !strings.HasPrefix(text, prefix) || strings.Contains(text, "AKIA") {
			t.Error("used a cut command or directory instead of masking the complete source")
		}
	}
	started.Args, started.ArgsBlob = nil, &event.BlobRef{Blob: "large", Bytes: 8 << 20}
	for _, legacy := range []string{line, ""} {
		started.Command, started.Cwd = legacy, legacy
		store := &argsStore{}
		it, _ = commandItem(t, store, true, started)
		if len(store.loaded) != 0 || !strings.Contains(it.Command, "unavailable") || !strings.Contains(it.Cwd, "unavailable") {
			t.Error("unavailable source loaded an oversized blob or published a partial field")
		}
	}
}

func TestArgumentBlobsServeOnlyMaskedBytesAndDigests(t *testing.T) {
	t.Setenv("DISPLAY_ONE_TOKEN", "sample-abcdefgh")
	t.Setenv("DISPLAY_TWO_TOKEN", "sample-ijklmnop")
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	id := c.startThread(r)
	thread, err := r.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	input := `{"pad":"` + strings.Repeat("x", event.MaxInlineBytes) + `","args":` + argumentProbe + `}`
	blob, err := thread.PutBlob([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	started := event.ToolStarted{TurnID: "turn-1", CallID: "c1", Tool: "fixture__read", Class: "remote", ArgsBlob: &blob}
	tr := (&server{host: r.host, log: r.cfg.Logger}).newTracker(id)
	requireProjectedArguments(t, tr.replayAll(commandTurn(started))[0].Items[0].Arguments)
	err = thread.Append(t.Context(), event.TurnStarted{TurnID: "turn-1"}, started,
		event.ToolCompleted{CallID: "c1", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "turn-1", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	completed := c.awaitEvent("item/completed", func(ev rpc.Event) bool { return eventItem(t, ev).ID == "c1" })
	for _, header := range []rpc.ItemHeader{eventItem(t, completed), pageItemHeader(t, c, id, rpc.KindMCP)} {
		checkMaskedArgumentField(t, c, header, blob)
	}
	retained, err := thread.Blob(blob)
	if err != nil || string(retained) != input {
		t.Fatalf("reading the projected field changed the underlying argument blob: %v", err)
	}
}

func checkMaskedArgumentField(t *testing.T, c *nativeClient, header rpc.ItemHeader, blob event.BlobRef) {
	t.Helper()
	ref, ok := contentField(header, fieldArguments)
	if !ok {
		t.Fatal("native argument reference missing")
	}
	if ref.Digest == blob.Blob {
		t.Error("native reference points at the original argument blob")
	}
	data := c.readContent(ref)
	requireProjectedArguments(t, data)
	if ref.Digest != sha256Hex(string(data)) || ref.Total != strconv.Itoa(len(data)) {
		t.Fatal("native argument digest and length do not describe the bytes served")
	}
}

func TestToolArgumentsOmitUnboundedBlobsBeforeReading(t *testing.T) {
	s := pagingServer(t)
	blob := &event.BlobRef{Blob: strings.Repeat("a", 64), Bytes: 8 << 20}
	started := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "read", Class: "read", ArgsBlob: blob}
	records := commandTurn(started)
	store := &argsStore{}
	tr := newTracker("t1", store.load, nil, nil, slog.New(slog.DiscardHandler))
	it := tr.replayAll(records)[0].Items[0]
	if len(store.loaded) != 0 || !strings.Contains(string(it.Arguments), "unavailable") {
		t.Error("standard replay loaded an unbounded blob or treated an omission as empty")
	}
	snap := &historySnapshot{id: "h", threadID: "t1"}
	snap.indexRecords(records, uint64(len(records)))
	page, _, err := s.turnPage(snap, historyCursor{}, historyPageBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := contentField(page.Items[0], fieldArguments)
	if !ok || ref.Digest == blob.Blob || ref.Total == strconv.FormatInt(blob.Bytes, 10) {
		t.Fatal("native header did not replace the unbounded blob with an omission")
	}
}

func TestToolArgumentsDoNotCertifyChangedSourceBytes(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	s := &server{host: r.host, log: r.cfg.Logger}
	raw := []byte(`{"text":"original"}`)
	sha, err := r.cfg.Journal.PutBlob(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.home, "blobs", sha), []byte(`{"text":"switched"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	blob := &event.BlobRef{Blob: sha, Bytes: int64(len(raw))}
	start := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "reader", Class: "read", ArgsBlob: blob}
	args := s.newTracker("t1").replayAll(commandTurn(start))[0].Items[0].Arguments
	if !strings.Contains(string(args), "unavailable") || strings.Contains(string(args), "switched") {
		t.Error("standard projection accepted a different blob under the old name")
	}
	field := s.blobField(fieldArguments, blob)
	if !strings.Contains(string(field.data), "unavailable") || strings.Contains(string(field.data), "switched") {
		t.Error("native projection certified a different blob under the old name")
	}
}

type projectionPair struct {
	thread   *agent.Thread
	standard *wireClient
	native   *nativeClient
}

func projectionClients(t *testing.T) projectionPair {
	t.Helper()
	r := newRig(t, config.ApprovalAsk)
	native := r.connectNative(ServeOptions{})
	id := native.startThread(r)
	standard := r.connect()
	standard.ok("thread/resume", map[string]string{"threadId": id}, nil)
	thread, err := r.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return projectionPair{thread: thread, standard: standard, native: native}
}

func (p projectionPair) arguments(t *testing.T, kind string) []jsontext.Value {
	t.Helper()
	live := itemOf(t, p.standard.await(methodItemCompleted, nil))
	var read rpc.ThreadReadResponse
	p.standard.ok("thread/read", map[string]any{"threadId": p.thread.ID(), "includeTurns": true}, &read)
	stored := findItem(read.Thread.Turns[0].Items, live.ID)
	if live.Type != kind || stored.Type != kind {
		t.Fatalf("live and stored item types = %q and %q, want %q", live.Type, stored.Type, kind)
	}
	values := []jsontext.Value{live.Arguments, stored.Arguments}
	completed := p.native.awaitEvent(methodItemCompleted, nil)
	for _, header := range []rpc.ItemHeader{eventItem(t, completed), pageItemHeader(t, p.native, p.thread.ID(), kind)} {
		ref, ok := contentField(header, fieldArguments)
		if !ok || header.ID != live.ID {
			t.Fatalf("native %s item %q did not retain projected arguments for %q", kind, header.ID, live.ID)
		}
		values = append(values, p.native.readContent(ref))
	}
	return values
}
