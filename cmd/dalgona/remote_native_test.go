package main

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/remote"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/fake"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
)

const methodTestProgress = "test/remote/progress"

type progressClient struct {
	progress chan string
}

func (c progressClient) Notification(method string, params jsontext.Value) {
	if method == "dalgona/remote/progress" {
		c.progress <- string(params)
	}
}

func (progressClient) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, errors.New("the progress test answers no server requests")
}

func progressPeer(t *testing.T, store *journal.Store, runners map[string]config.RunnerSpec) (*rpc.Conn, progressClient) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona})
	if err != nil {
		t.Fatalf("app host: %v", err)
	}
	services := registry.New(registry.Options{Build: func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) {
		return fake.New(), nil
	}})
	daemon := &battery.Daemon{Remote: remote.Options{Config: config.Config{Home: home, Runners: runners}, Journal: store, Services: services}}
	extensions := remoteExtensions(daemon)
	extensions[methodTestProgress] = func(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
		sink := progressSink(ctx, "op-7")
		total := uint64(3)
		sink(client.ProgressConnecting, 0, nil)
		sink(client.ProgressReading, 0, nil)
		sink(client.ProgressMerging, 0, &total)
		sink(client.ProgressPublishing, 3, &total)
		sink(client.ProgressFinished, 0, new(uint64))
		return jsontext.Value("{}"), nil
	}
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rpcserver.ServeWith(t.Context(), serverConn, host, rpcserver.ServeOptions{Extensions: extensions})
		_ = closeHost()
	}()
	handler := progressClient{progress: make(chan string, 16)}
	peer := rpc.Dial(t.Context(), clientConn, handler)
	t.Cleanup(func() {
		_ = peer.Close()
		_ = clientConn.Close()
		<-done
	})
	params := rpc.InitializeParams{
		ClientInfo:   rpc.ClientInfo{Name: "progress-test"},
		Capabilities: &rpc.InitializeCapabilities{DalgonaNative: &rpc.NativeCapability{Version: rpc.NativeVersion, Delivery: rpc.NativeDelivery}},
	}
	var result rpc.InitializeResult
	if err := peer.Initialize(t.Context(), params, &result); err != nil {
		t.Fatal(err)
	}
	return peer, handler
}

func boundThread(t *testing.T, store *journal.Store, id, boxID string, more ...event.Event) {
	t.Helper()
	created := event.SessionCreated{ID: id, Cwd: t.TempDir(), Runner: "box", Model: "test/model", Approval: "auto", Sandbox: "workspace-write", CreatedAt: time.Unix(1, 0).UTC()}
	bound := event.RunnerBound{Runner: "box", Service: "fake", BoxID: boxID, Baseline: "baseline-1"}
	raws := make([][]byte, 0, 2+len(more))
	for _, e := range append([]event.Event{created, bound}, more...) {
		raw, err := event.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := store.Append(t.Context(), id, raws...); err != nil {
		t.Fatal(err)
	}
}

func requireFailedPull(t *testing.T, peer *rpc.Conn, call remoteCall) {
	t.Helper()
	var pulled struct {
		ExitCode     *int      `json:"exitCode"`
		ChangedPaths *[]string `json:"changedPaths"`
	}
	if err := peer.Call(t.Context(), methodRemotePull, call, &pulled); err != nil {
		t.Fatalf("pull %+v: %v", call, err)
	}
	if pulled.ExitCode == nil || *pulled.ExitCode != 1 || pulled.ChangedPaths == nil || len(*pulled.ChangedPaths) != 0 {
		t.Fatalf("pull %+v result = %+v, want exit code 1 and no changed paths", call, pulled)
	}
}

func receiveProgress(t *testing.T, handler progressClient, count int) []string {
	t.Helper()
	got := make([]string, 0, count)
	for range count {
		select {
		case params := <-handler.progress:
			got = append(got, params)
		case <-time.After(10 * time.Second):
			t.Fatalf("received %d progress notifications %q, want %d", len(got), got, count)
		}
	}
	return got
}

func TestNativePullProgressIsOrderedAndKeyedByOperation(t *testing.T) {
	store := openRemoteJournal(t)
	boundThread(t, store, "thread-a", "box-gone")
	peer, handler := progressPeer(t, store, nil)

	operation := rpc.NewOperationID()
	requireFailedPull(t, peer, remoteCall{ThreadID: "thread-a"})
	requireFailedPull(t, peer, remoteCall{ThreadID: "thread-a", OperationID: operation})
	start := time.Now()
	if err := peer.Call(t.Context(), methodTestProgress, nil, nil); err != nil {
		t.Fatalf("scripted progress: %v", err)
	}
	elapsed := time.Since(start)

	want := []string{
		`{"operationId":"` + operation + `","phase":"connecting","completed":"0"}`,
		`{"operationId":"op-7","phase":"connecting","completed":"0"}`,
		`{"operationId":"op-7","phase":"reading","completed":"0"}`,
		`{"operationId":"op-7","phase":"merging","completed":"0","total":"3"}`,
		`{"operationId":"op-7","phase":"publishing","completed":"3","total":"3"}`,
		`{"operationId":"op-7","phase":"finished","completed":"0","total":"0"}`,
	}
	if got := receiveProgress(t, handler, len(want)); !slices.Equal(got, want) {
		t.Fatalf("progress notifications = %q, want %q", got, want)
	}
	if elapsed < time.Second {
		t.Fatalf("five notifications took %v, want at least one second at four per second", elapsed)
	}
}

func TestProgressSinkNeedsAnOperationIdentifier(t *testing.T) {
	if sink := progressSink(t.Context(), ""); sink != nil {
		t.Fatal("progressSink returned a sink without an operation identifier")
	}
}

func openRemoteJournal(t *testing.T) *journal.Store {
	t.Helper()
	store, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func requireRemoteKind(t *testing.T, peer *rpc.Conn, method string, call remoteCall, kind rpc.ErrorKind) rpc.ErrorData {
	t.Helper()
	err := peer.Call(t.Context(), method, call, nil)
	data, native := rpc.ErrorDataOf(err)
	if !native || data.Kind != kind {
		t.Fatalf("%s %+v error = %v, want native kind %s", method, call, err, kind)
	}
	return data
}

type statusWire struct {
	Runners []struct {
		Name string `json:"name"`
	} `json:"runners"`
	Bindings []struct {
		ThreadID string `json:"threadId"`
		State    string `json:"state"`
	} `json:"bindings"`
	LedgerRevision string `json:"ledgerRevision"`
	NextCursor     string `json:"nextCursor"`
}

func (s statusWire) names() []string {
	names := make([]string, 0, len(s.Runners)+len(s.Bindings))
	for _, r := range s.Runners {
		names = append(names, r.Name)
	}
	for _, b := range s.Bindings {
		names = append(names, b.ThreadID+"="+b.State)
	}
	return names
}

func remoteStatus(t *testing.T, peer *rpc.Conn, call remoteCall) statusWire {
	t.Helper()
	var got statusWire
	if err := peer.Call(t.Context(), methodRemoteStatus, call, &got); err != nil {
		t.Fatalf("status %+v: %v", call, err)
	}
	return got
}

func statusInventory(t *testing.T) (*rpc.Conn, *journal.Store, []string) {
	t.Helper()
	store := openRemoteJournal(t)
	boundThread(t, store, "thread-a", "box-a")
	runners := map[string]config.RunnerSpec{}
	inventory := []string{"local"}
	for i := range 101 {
		name := fmt.Sprintf("r%03d", i)
		runners[name] = config.RunnerSpec{Service: "fake"}
		inventory = append(inventory, name)
	}
	peer, _ := progressPeer(t, store, runners)
	return peer, store, append(inventory, "thread-a=bound")
}

func TestNativeStatusPagesBothCollectionsWithinTheLimits(t *testing.T) {
	peer, _, inventory := statusInventory(t)
	first := remoteStatus(t, peer, remoteCall{})
	if !slices.Equal(first.names(), inventory[:100]) || first.NextCursor == "" {
		t.Fatalf("default page = %d records %q, cursor %q; want the first 100 records and a cursor", len(first.names()), first.names(), first.NextCursor)
	}
	rest := remoteStatus(t, peer, remoteCall{Cursor: first.NextCursor})
	if !slices.Equal(rest.names(), []string{"r099", "r100", "thread-a=bound"}) || rest.NextCursor != "" {
		t.Fatalf("second page = %q, cursor %q; want the last two runners, the binding and no cursor", rest.names(), rest.NextCursor)
	}
	whole := remoteStatus(t, peer, remoteCall{Limit: 500})
	if !slices.Equal(whole.names(), inventory) || whole.NextCursor != "" {
		t.Fatalf("limit 500 page = %d records, cursor %q; want all 103 records and no cursor", len(whole.names()), whole.NextCursor)
	}
	for _, limit := range []int{501, -1} {
		requireRemoteKind(t, peer, methodRemoteStatus, remoteCall{Limit: limit}, rpc.ErrorInvalidParams)
	}
	requireRemoteKind(t, peer, methodRemoteStatus, remoteCall{ThreadID: "thread-none"}, rpc.ErrorNotFound)
}

func TestNativeStatusRefusesACursorFromAnotherLedgerRevision(t *testing.T) {
	peer, store, _ := statusInventory(t)
	first := remoteStatus(t, peer, remoteCall{})
	boundThread(t, store, "thread-b", "box-b", event.ThreadArchived{Archived: true})
	current := remoteStatus(t, peer, remoteCall{Limit: 1})
	if first.LedgerRevision == "" || current.LedgerRevision == first.LedgerRevision {
		t.Fatalf("ledger revision went from %q to %q after a box became a candidate, want two distinct revisions", first.LedgerRevision, current.LedgerRevision)
	}
	stale := requireRemoteKind(t, peer, methodRemoteStatus, remoteCall{Cursor: first.NextCursor}, rpc.ErrorStaleRevision)
	if stale.CurrentRevision != current.LedgerRevision {
		t.Fatalf("stale cursor reported revision %q, want %q", stale.CurrentRevision, current.LedgerRevision)
	}
}

func TestStatusOffsetReadsOnlyACursorOfTheCurrentRevision(t *testing.T) {
	tests := []struct {
		cursor      string
		wantOffset  int
		wantKind    rpc.ErrorKind
		wantCurrent string
	}{
		{cursor: ""},
		{cursor: "0.rev"},
		{cursor: "7.rev", wantOffset: 7},
		{cursor: "7.other", wantKind: rpc.ErrorStaleRevision, wantCurrent: "rev"},
		{cursor: "7.", wantKind: rpc.ErrorStaleRevision, wantCurrent: "rev"},
		{cursor: "7", wantKind: rpc.ErrorInvalidParams},
		{cursor: "-1.rev", wantKind: rpc.ErrorInvalidParams},
		{cursor: "x.rev", wantKind: rpc.ErrorInvalidParams},
		{cursor: ".rev", wantKind: rpc.ErrorInvalidParams},
		{cursor: "99999999999999999999.rev", wantKind: rpc.ErrorInvalidParams},
	}
	for _, test := range tests {
		offset, err := statusOffset(test.cursor, "rev")
		data, _ := rpc.ErrorDataOf(err)
		if offset != test.wantOffset || data.Kind != test.wantKind || data.CurrentRevision != test.wantCurrent || (err == nil) != (test.wantKind == "") {
			t.Errorf("statusOffset(%q) = %d, %v; want offset %d, kind %q, current revision %q", test.cursor, offset, err, test.wantOffset, test.wantKind, test.wantCurrent)
		}
	}
}

func pageNames(page remoteStatusResult) ([]string, []string) {
	runners := []string{}
	for _, r := range page.Runners {
		runners = append(runners, r.Name)
	}
	bindings := []string{}
	for _, b := range page.Bindings {
		bindings = append(bindings, b.ThreadID)
	}
	return runners, bindings
}

func TestStatusPageCutsAcrossRunnersAndBindings(t *testing.T) {
	status := remote.Status{
		Runners:        []remote.RunnerStatus{{Name: "local"}, {Name: "box"}},
		Bindings:       []remote.BindingStatus{{ThreadID: "t1"}, {ThreadID: "t2"}, {ThreadID: "t3"}},
		LedgerRevision: "rev",
	}
	tests := []struct {
		offset, limit int
		wantRunners   []string
		wantBindings  []string
		wantCursor    string
	}{
		{offset: 0, limit: 2, wantRunners: []string{"local", "box"}, wantBindings: []string{}, wantCursor: "2.rev"},
		{offset: 1, limit: 3, wantRunners: []string{"box"}, wantBindings: []string{"t1", "t2"}, wantCursor: "4.rev"},
		{offset: 4, limit: 1, wantRunners: []string{}, wantBindings: []string{"t3"}},
		{offset: 0, limit: 5, wantRunners: []string{"local", "box"}, wantBindings: []string{"t1", "t2", "t3"}},
		{offset: 5, limit: 100, wantRunners: []string{}, wantBindings: []string{}},
		{offset: 9, limit: 100, wantRunners: []string{}, wantBindings: []string{}},
	}
	for _, test := range tests {
		page := statusPage(status, test.offset, test.limit)
		runners, bindings := pageNames(page)
		if !slices.Equal(runners, test.wantRunners) || !slices.Equal(bindings, test.wantBindings) || page.NextCursor != test.wantCursor || page.LedgerRevision != "rev" {
			t.Errorf("statusPage(offset %d, limit %d) = runners %q, bindings %q, cursor %q; want %q, %q, %q", test.offset, test.limit, runners, bindings, page.NextCursor, test.wantRunners, test.wantBindings, test.wantCursor)
		}
		if page.Runners == nil || page.Bindings == nil {
			t.Errorf("statusPage(offset %d, limit %d) holds a nil collection, want empty arrays on the wire", test.offset, test.limit)
		}
	}
}

type gcWire struct {
	Candidates []struct {
		BoxID     string   `json:"boxId"`
		Service   string   `json:"service"`
		ThreadIDs []string `json:"threadIds"`
	} `json:"candidates"`
	Destroyed       []string `json:"destroyed"`
	PreviewRevision string   `json:"previewRevision"`
}

func requireGCPreview(t *testing.T, peer *rpc.Conn) gcWire {
	t.Helper()
	var preview gcWire
	if err := peer.Call(t.Context(), methodRemoteGC, remoteCall{}, &preview); err != nil {
		t.Fatalf("gc preview: %v", err)
	}
	if len(preview.Candidates) != 1 || preview.Candidates[0].BoxID != "box-b" || preview.Candidates[0].Service != "fake" ||
		!slices.Equal(preview.Candidates[0].ThreadIDs, []string{"thread-b"}) || len(preview.Destroyed) != 0 || preview.PreviewRevision == "" {
		t.Fatalf("gc preview = %+v, want candidate box-b of thread-b, nothing destroyed and a revision", preview)
	}
	return preview
}

func TestNativeGCRefusesAStalePreviewRevisionBeforeDestruction(t *testing.T) {
	store := openRemoteJournal(t)
	boundThread(t, store, "thread-b", "box-b", event.ThreadArchived{Archived: true})
	peer, _ := progressPeer(t, store, map[string]config.RunnerSpec{"box": {Service: "fake"}})

	preview := requireGCPreview(t, peer)
	stale := requireRemoteKind(t, peer, methodRemoteGC, remoteCall{Yes: true, PreviewRevision: "0000"}, rpc.ErrorStaleRevision)
	if stale.CurrentRevision != preview.PreviewRevision {
		t.Fatalf("stale confirmation reported revision %q, want the preview revision %q", stale.CurrentRevision, preview.PreviewRevision)
	}
	if again := requireGCPreview(t, peer); again.PreviewRevision != preview.PreviewRevision {
		t.Fatalf("refused confirmation moved the revision from %q to %q", preview.PreviewRevision, again.PreviewRevision)
	}
}

func TestBoundedPathsKeepsAtMostOneThousandEntries(t *testing.T) {
	paths := make([]string, 1001)
	for i := range paths {
		paths[i] = fmt.Sprintf("p%04d", i)
	}
	for _, test := range []struct {
		count    int
		wantLen  int
		wantLast string
		wantCut  bool
	}{
		{count: 1, wantLen: 1, wantLast: "p0000"},
		{count: 1000, wantLen: 1000, wantLast: "p0999"},
		{count: 1001, wantLen: 1000, wantLast: "p0999", wantCut: true},
	} {
		got, cut := boundedPaths(paths[:test.count])
		if len(got) != test.wantLen || got[len(got)-1] != test.wantLast || cut != test.wantCut {
			t.Errorf("boundedPaths(%d paths) = %d paths ending %q, truncated %v; want %d ending %q, truncated %v", test.count, len(got), got[len(got)-1], cut, test.wantLen, test.wantLast, test.wantCut)
		}
	}
	if got, cut := boundedPaths(nil); got == nil || len(got) != 0 || cut {
		t.Errorf("boundedPaths(nil) = %v, truncated %v; want an empty list that is not truncated", got, cut)
	}
}

func TestBoundedOutputKeepsAtMostSixtyFourKibibytesOfValidText(t *testing.T) {
	const limit = 65536
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "short", input: "ok", want: "ok"},
		{name: "at the limit", input: strings.Repeat("x", limit), want: strings.Repeat("x", limit)},
		{name: "one byte over", input: strings.Repeat("x", limit+1), want: strings.Repeat("x", limit)},
		{name: "rune across the limit", input: strings.Repeat("x", limit-1) + "éz", want: strings.Repeat("x", limit-1)},
	} {
		if got := boundedOutput(test.input); got != test.want {
			t.Errorf("%s: boundedOutput kept %d bytes ending %q, want %d bytes", test.name, len(got), got[max(len(got)-4, 0):], len(test.want))
		}
	}
}
