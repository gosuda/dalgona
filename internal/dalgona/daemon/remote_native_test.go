package daemon

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
)

const methodTestProgress = "test/remote/progress"

type progressClient struct {
	progress chan string
}

func (c progressClient) Notification(method string, params jsontext.Value) {
	if method == rpc.MethodRemoteProgress {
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
		return sandboxsvc.NewFake(), nil
	}})
	batteries := &battery.Daemon{Remote: remote.Options{Config: config.Config{Home: home, Runners: runners}, Journal: store, Services: services}}
	extensions := remoteExtensions(batteries)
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

func requireFailedPull(t *testing.T, peer *rpc.Conn, call rpc.RemotePullParams) {
	t.Helper()
	var pulled struct {
		ExitCode     *int      `json:"exitCode"`
		ChangedPaths *[]string `json:"changedPaths"`
	}
	if err := peer.Call(t.Context(), rpc.MethodRemotePull, call, &pulled); err != nil {
		t.Fatalf("pull %+v: %v", call, err)
	}
	if pulled.ExitCode == nil || *pulled.ExitCode != 1 || pulled.ChangedPaths == nil || len(*pulled.ChangedPaths) != 0 {
		t.Fatalf("pull %+v result = %+v, want exit code 1 and no changed paths", call, pulled)
	}
}

func receiveProgress(t *testing.T, handler progressClient, count int) []string {
	t.Helper()
	got := make([]string, 0, count)
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for range count {
		select {
		case params := <-handler.progress:
			got = append(got, params)
			timeout.Reset(10 * time.Second)
		case <-timeout.C:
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
	requireFailedPull(t, peer, rpc.RemotePullParams{ThreadID: "thread-a"})
	requireFailedPull(t, peer, rpc.RemotePullParams{ThreadID: "thread-a", OperationID: operation})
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

func openRemoteJournal(t *testing.T) *journal.Store {
	t.Helper()
	store, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func requireRemoteKind(t *testing.T, peer *rpc.Conn, method string, call any, kind rpc.ErrorKind) rpc.ErrorData {
	t.Helper()
	err := peer.Call(t.Context(), method, call, nil)
	data, native := rpc.ErrorDataOf(err)
	if !native || data.Kind != kind {
		t.Fatalf("%s %+v error = %v, want native kind %s", method, call, err, kind)
	}
	return data
}

func statusNames(s rpc.RemoteStatusResult) []string {
	names := make([]string, 0, len(s.Runners)+len(s.Bindings))
	for _, r := range s.Runners {
		names = append(names, r.Name)
	}
	for _, b := range s.Bindings {
		names = append(names, b.ThreadID+"="+b.State)
	}
	return names
}

func remoteStatus(t *testing.T, peer *rpc.Conn, call rpc.RemoteStatusParams) rpc.RemoteStatusResult {
	t.Helper()
	var got rpc.RemoteStatusResult
	if err := peer.Call(t.Context(), rpc.MethodRemoteStatus, call, &got); err != nil {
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
	first := remoteStatus(t, peer, rpc.RemoteStatusParams{})
	if !slices.Equal(statusNames(first), inventory[:100]) || first.NextCursor == "" {
		t.Fatalf("default page = %d records %q, cursor %q; want the first 100 records and a cursor", len(statusNames(first)), statusNames(first), first.NextCursor)
	}
	rest := remoteStatus(t, peer, rpc.RemoteStatusParams{Cursor: first.NextCursor})
	if !slices.Equal(statusNames(rest), []string{"r099", "r100", "thread-a=bound"}) || rest.NextCursor != "" {
		t.Fatalf("second page = %q, cursor %q; want the last two runners, the binding and no cursor", statusNames(rest), rest.NextCursor)
	}
	whole := remoteStatus(t, peer, rpc.RemoteStatusParams{Limit: 500})
	if !slices.Equal(statusNames(whole), inventory) || whole.NextCursor != "" {
		t.Fatalf("limit 500 page = %d records, cursor %q; want all 103 records and no cursor", len(statusNames(whole)), whole.NextCursor)
	}
	for _, limit := range []int{501, -1} {
		requireRemoteKind(t, peer, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{Limit: limit}, rpc.ErrorInvalidParams)
	}
	requireRemoteKind(t, peer, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{ThreadID: "thread-none"}, rpc.ErrorNotFound)
}

func TestNativeStatusRefusesACursorFromAnotherLedgerRevision(t *testing.T) {
	peer, store, _ := statusInventory(t)
	first := remoteStatus(t, peer, rpc.RemoteStatusParams{})
	boundThread(t, store, "thread-b", "box-b", event.ThreadArchived{Archived: true})
	current := remoteStatus(t, peer, rpc.RemoteStatusParams{Limit: 1})
	if first.LedgerRevision == "" || current.LedgerRevision == first.LedgerRevision {
		t.Fatalf("ledger revision went from %q to %q after a box became a candidate, want two distinct revisions", first.LedgerRevision, current.LedgerRevision)
	}
	stale := requireRemoteKind(t, peer, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{Cursor: first.NextCursor}, rpc.ErrorStaleRevision)
	if stale.CurrentRevision != current.LedgerRevision {
		t.Fatalf("stale cursor reported revision %q, want %q", stale.CurrentRevision, current.LedgerRevision)
	}
}

func TestStatusOffsetReadsOnlyACursorOfTheCurrentRevision(t *testing.T) {
	store := openRemoteJournal(t)
	peer, _ := progressPeer(t, store, map[string]config.RunnerSpec{"box": {Service: "fake"}})
	current := remoteStatus(t, peer, rpc.RemoteStatusParams{Limit: 1})
	rev := current.LedgerRevision
	for _, cursor := range []string{"7", "-1." + rev, "x." + rev, "." + rev, "99999999999999999999." + rev} {
		requireRemoteKind(t, peer, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{Cursor: cursor}, rpc.ErrorInvalidParams)
	}
	stale := requireRemoteKind(t, peer, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{Cursor: "7."}, rpc.ErrorStaleRevision)
	if stale.CurrentRevision != rev {
		t.Fatalf("missing-revision cursor reported %q, want %q", stale.CurrentRevision, rev)
	}
	first := remoteStatus(t, peer, rpc.RemoteStatusParams{Cursor: "0." + rev, Limit: 1})
	if len(first.Runners) != 1 || first.LedgerRevision != rev {
		t.Fatalf("cursor 0.%s = %+v, want first page at rev %q", rev, first, rev)
	}
}

func pageNames(page rpc.RemoteStatusResult) ([]string, []string) {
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

func rawRemoteStatus(t *testing.T, peer *rpc.Conn, params rpc.RemoteStatusParams) rpc.RemoteStatusResult {
	t.Helper()
	var raw map[string]jsontext.Value
	if err := peer.Call(t.Context(), rpc.MethodRemoteStatus, params, &raw); err != nil {
		t.Fatalf("remote status %+v: %v", params, err)
	}
	for _, key := range []string{"runners", "bindings"} {
		if len(raw[key]) == 0 || raw[key][0] != '[' {
			t.Fatalf("remote status %+v encoded %s as %s, want JSON array", params, key, raw[key])
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var page rpc.RemoteStatusResult
	if err := json.Unmarshal(encoded, &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestStatusPageCutsAcrossRunnersAndBindings(t *testing.T) {
	store := openRemoteJournal(t)
	for _, id := range []string{"t1", "t2", "t3"} {
		boundThread(t, store, id, "box-"+id)
	}
	peer, _ := progressPeer(t, store, map[string]config.RunnerSpec{"box": {Service: "fake"}})
	var allRunners, allBindings []string
	cursor, rev := "", ""
	for range 10 {
		page := rawRemoteStatus(t, peer, rpc.RemoteStatusParams{Cursor: cursor, Limit: 2})
		rev = page.LedgerRevision
		r, b := pageNames(page)
		allRunners, allBindings = append(allRunners, r...), append(allBindings, b...)
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if !slices.Equal(allRunners, []string{"local", "box"}) || !slices.Equal(allBindings, []string{"t1", "t2", "t3"}) || cursor != "" {
		t.Fatalf("walked runners=%q bindings=%q cursor=%q", allRunners, allBindings, cursor)
	}
	assertStatusPageBoundaries(t, peer, rev)
}

func assertStatusPageBoundaries(t *testing.T, peer *rpc.Conn, rev string) {
	t.Helper()
	full := rawRemoteStatus(t, peer, rpc.RemoteStatusParams{Limit: 5})
	rFull, bFull := pageNames(full)
	if !slices.Equal(rFull, []string{"local", "box"}) || !slices.Equal(bFull, []string{"t1", "t2", "t3"}) || full.NextCursor != "" {
		t.Fatalf("exact-end page = runners:%q bindings:%q cursor:%q", rFull, bFull, full.NextCursor)
	}
	assertStatusStraddleAndPastEnd(t, peer, rev)
}

func assertStatusStraddleAndPastEnd(t *testing.T, peer *rpc.Conn, rev string) {
	t.Helper()
	first := rawRemoteStatus(t, peer, rpc.RemoteStatusParams{Limit: 1})
	straddle := rawRemoteStatus(t, peer, rpc.RemoteStatusParams{Cursor: first.NextCursor, Limit: 3})
	rMid, bMid := pageNames(straddle)
	if !slices.Equal(rMid, []string{"box"}) || !slices.Equal(bMid, []string{"t1", "t2"}) || straddle.NextCursor == "" {
		t.Fatalf("straddle page = runners:%q bindings:%q cursor:%q", rMid, bMid, straddle.NextCursor)
	}
	pastEnd := rawRemoteStatus(t, peer, rpc.RemoteStatusParams{Cursor: "9." + rev, Limit: 100})
	if len(pastEnd.Runners) != 0 || len(pastEnd.Bindings) != 0 || pastEnd.NextCursor != "" {
		t.Fatalf("past-end page = %+v, want empty arrays and no cursor", pastEnd)
	}
}

func requireGCPreview(t *testing.T, peer *rpc.Conn) rpc.RemoteGCResult {
	t.Helper()
	var preview rpc.RemoteGCResult
	if err := peer.Call(t.Context(), rpc.MethodRemoteGC, rpc.RemoteGCParams{}, &preview); err != nil {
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
	stale := requireRemoteKind(t, peer, rpc.MethodRemoteGC, rpc.RemoteGCParams{Yes: true, PreviewRevision: "0000"}, rpc.ErrorStaleRevision)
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

func callNativePull(t *testing.T, peer *rpc.Conn, threadID string) rpc.RemotePullResult {
	t.Helper()
	var got rpc.RemotePullResult
	if err := peer.Call(t.Context(), rpc.MethodRemotePull, rpc.RemotePullParams{ThreadID: threadID}, &got); err != nil {
		t.Fatalf("native pull %d bytes: %v", len(threadID), err)
	}
	return got
}

func TestBoundedOutputKeepsAtMostSixtyFourKibibytesOfValidText(t *testing.T) {
	const limit = 65536
	store := openRemoteJournal(t)
	peer, _ := progressPeer(t, store, nil)
	short := callNativePull(t, peer, "short-thread")
	if !strings.Contains(short.Output, "short-thread") || len(short.Output) >= limit {
		t.Fatalf("short pull output = %q, want short thread ID preserved under %d bytes", short.Output, limit)
	}
	overASCII := callNativePull(t, peer, strings.Repeat("x", limit+1))
	if len(overASCII.Output) != limit {
		t.Fatalf("oversize ASCII output = %d bytes, want %d", len(overASCII.Output), limit)
	}
	prefixLen := strings.Index(overASCII.Output, strings.Repeat("x", 32))
	if prefixLen < 0 || prefixLen >= limit-4 {
		t.Fatalf("oversize output prefixLen = %d, want thread ID near start of output", prefixLen)
	}
	straddle := callNativePull(t, peer, strings.Repeat("x", limit-prefixLen-1)+"éz")
	if len(straddle.Output) != limit-1 || !utf8.ValidString(straddle.Output) || strings.ContainsRune(straddle.Output, utf8.RuneError) {
		t.Fatalf("straddle output len=%d valid=%v, want %d valid UTF-8 without replacement rune", len(straddle.Output), utf8.ValidString(straddle.Output), limit-1)
	}
}
