package rpcserver

import (
	"encoding/json/jsontext"
	"log/slog"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type argsStore struct {
	data   map[string]string
	loaded []string
}

func (s *argsStore) load(ref *event.BlobRef) ([]byte, error) {
	s.loaded = append(s.loaded, ref.Blob)
	return []byte(s.data[ref.Blob]), nil
}

func commandTurn(started event.ToolStarted) []event.Seqd {
	var records []event.Seqd
	records = appendRecord(records, event.SessionCreated{ID: "t1", Cwd: "/session"})
	records = appendRecord(records, event.TurnStarted{TurnID: "turn-1", StartedAt: blobEpoch})
	records = appendRecord(records, started)
	records = appendRecord(records, event.ToolCompleted{CallID: "c1", OK: true, Output: "ok", Recovered: "none"})
	return appendRecord(records, event.TurnCompleted{TurnID: "turn-1", Status: "completed"})
}

func commandItem(t *testing.T, store *argsStore, deferred bool, started event.ToolStarted) (rpc.Item, fieldBlobs) {
	t.Helper()
	tr := newTracker("t1", store.load, nil, nil, slog.New(slog.DiscardHandler))
	tr.deferred = deferred
	turns, kept := tr.collectSourced(commandTurn(started))
	for _, turn := range turns {
		for _, it := range turn.Items {
			if it.ID == "c1" {
				return it, kept[it.ID]
			}
		}
	}
	t.Fatalf("no command item in %+v", turns)
	return rpc.Item{}, nil
}

func TestNativeCommandItemUsesJournaledCommandLine(t *testing.T) {
	t.Parallel()
	store := &argsStore{data: map[string]string{"args": `{"command":"go test ./...","cwd":"/w"}`}}
	started := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec", ArgsBlob: blobRef("args"), Command: "go test ./...", Cwd: "/w"}
	it, kept := commandItem(t, store, true, started)
	if it.Command != "go test ./..." || it.Cwd != "/w" || len(it.Arguments) != 0 {
		t.Fatalf("command item = %+v, want the journaled command line and no inline arguments", it)
	}
	if len(store.loaded) != 0 {
		t.Fatalf("native history loaded blobs %v, want the arguments left as a reference", store.loaded)
	}
	if ref := kept[fieldArguments]; ref == nil || ref.Blob != "args" {
		t.Fatalf("kept blobs = %v, want the arguments blob reference", kept)
	}
}

func TestNativeCommandItemDefaultsCwdToTheSession(t *testing.T) {
	t.Parallel()
	store := &argsStore{}
	started := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec", ArgsBlob: blobRef("args"), Command: "ls"}
	it, _ := commandItem(t, store, true, started)
	if it.Command != "ls" || it.Cwd != "/session" || len(store.loaded) != 0 {
		t.Fatalf("command item = %+v, loaded %v; want command ls in the session cwd without a blob load", it, store.loaded)
	}
}

func TestNativeCommandItemDerivesAnOlderRecordFromItsArguments(t *testing.T) {
	t.Parallel()
	store := &argsStore{data: map[string]string{"args": `{"command":"make check","cwd":"/old"}`}}
	started := event.ToolStarted{CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec", ArgsBlob: blobRef("args")}
	it, kept := commandItem(t, store, true, started)
	if it.Command != "make check" || it.Cwd != "/old" {
		t.Fatalf("command item = %+v, want the command line read from the arguments blob", it)
	}
	if len(store.loaded) != 1 || kept[fieldArguments] == nil || len(it.Arguments) != 0 {
		t.Fatalf("loaded %v, kept %v, arguments %s; want one load and the arguments left as a reference", store.loaded, kept, it.Arguments)
	}
}

func TestThreadReadCommandItemKeepsTheFullCommand(t *testing.T) {
	t.Parallel()
	full := strings.Repeat("x", event.MaxCommandBytes+10)
	args, err := jsontext.AppendQuote([]byte(`{"command":`), full)
	if err != nil {
		t.Fatal(err)
	}
	store := &argsStore{data: map[string]string{"args": string(append(args, '}'))}}
	started := event.ToolStarted{
		CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec", ArgsBlob: blobRef("args"),
		Command: event.CutText(full, event.MaxCommandBytes),
	}
	it, _ := commandItem(t, store, false, started)
	if it.Command != full || it.Cwd != "/session" {
		t.Fatalf("thread/read command = %d bytes in %q, want the full %d-byte command", len(it.Command), it.Cwd, len(full))
	}
}
