package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"log/slog"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/todo"
)

var itemKinds = []string{rpc.KindUser, rpc.KindAgent, rpc.KindReasoning, rpc.KindCommand, rpc.KindFileChange, rpc.KindMCP, rpc.KindCompaction, rpc.KindDynamic}

func randomText(r *rand.Rand) string {
	alphabet := []string{"a", "b", " ", "\n", "\"", "\\", "é", "\x1b", "<", "{"}
	var b strings.Builder
	for range r.IntN(12) {
		b.WriteString(alphabet[r.IntN(len(alphabet))])
	}
	return b.String()
}

func randomItem(r *rand.Rand) rpc.Item {
	it := rpc.Item{Type: itemKinds[r.IntN(len(itemKinds))], ID: "item-" + randomText(r) + "x"}
	statuses := []string{rpc.StatusInProgress, rpc.StatusCompleted, rpc.StatusFailed, rpc.StatusDeclined}
	switch it.Type {
	case rpc.KindUser, rpc.KindAgent, rpc.KindReasoning:
		it.Text = randomText(r)
	case rpc.KindCommand:
		code := r.IntN(3) - 1
		it.Command, it.Cwd, it.Status, it.ExitCode = randomText(r), "/w", statuses[r.IntN(4)], &code
		if it.Status != rpc.StatusInProgress {
			it.Output = randomText(r)
		}
	case rpc.KindFileChange:
		it.Status = statuses[r.IntN(4)]
		for range r.IntN(3) {
			it.Changes = append(it.Changes, rpc.FileChange{Path: "f" + randomText(r), Kind: []string{rpc.KindAdd, rpc.KindUpdate, rpc.KindDelete}[r.IntN(3)], Diff: randomText(r)})
		}
	case rpc.KindMCP, rpc.KindDynamic:
		it.Tool, it.Status, it.Arguments = "srv__"+strings.ReplaceAll(randomText(r), "_", ""), statuses[r.IntN(3)], jsontext.Value(`{"k":1}`)
		if it.Status != rpc.StatusInProgress {
			it.Output = randomText(r)
		}
	}
	return it
}

func TestItemCodecRoundTripsAndValidates(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	for i := range 400 {
		original := randomItem(r)
		if original.Type == rpc.KindMCP {
			original.Server, original.Tool, _ = strings.Cut(original.Tool, "__")
		}
		raw, err := rpc.Marshal(rpc.ItemCompletedNotification{ThreadID: "t", TurnID: "u", CompletedAtMs: 1, Item: original})
		if err != nil {
			t.Fatal(err)
		}
		validateLine(t, "v2/ItemCompletedNotification.json", raw)
		var decoded rpc.ItemCompletedNotification
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("case %d: decode %s: %v", i, raw, err)
		}
		want := original
		if want.Status == rpc.StatusDeclined && (want.Type == rpc.KindMCP || want.Type == rpc.KindDynamic) {
			want.Status = rpc.StatusFailed
		}
		if !reflect.DeepEqual(normalize(decoded.Item), normalize(want)) {
			t.Fatalf("case %d: %s\ndecoded %+v\nwant    %+v", i, raw, decoded.Item, want)
		}
	}
}

func normalize(it rpc.Item) rpc.Item {
	if len(it.Changes) == 0 {
		it.Changes = nil
	}
	if len(it.Arguments) == 0 || string(it.Arguments) == "null" {
		it.Arguments = nil
	}
	return it
}

type planSink struct {
	items   []string
	methods []string
	notes   []func() rpc.Encoder
}

func (s *planSink) turn(string, rpc.Turn) {}

func (s *planSink) item(method, _ string, it *rpc.Item) {
	if method == methodItemStarted {
		s.items = append(s.items, it.ID+" "+it.Type)
	}
}

func (s *planSink) notify(method string, build func() rpc.Encoder) {
	s.methods = append(s.methods, method)
	s.notes = append(s.notes, build)
}

func newPlanTracker(sink *planSink) *tracker {
	tr := newTracker("t1", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.sink = sink
	return tr
}

func TestNestedCallWireKindAndID(t *testing.T) {
	t.Parallel()
	sink := &planSink{}
	tr := newPlanTracker(sink)
	tr.apply(1, event.ToolStarted{CallID: "e1", TurnID: "turn-1", Tool: "eval", Class: "script", Args: jsontext.Value(`{"code":"1"}`)})
	tr.apply(2, event.ToolStarted{CallID: "e1/1", TurnID: "turn-1", Tool: "read", Class: "read", Args: jsontext.Value(`{"path":"a.go"}`)})
	tr.apply(3, event.ToolStarted{CallID: "e1/5", TurnID: "turn-1", Tool: "exec", Class: "exec", Args: jsontext.Value(`{"command":"ls"}`)})
	want := []string{"e1 dynamicToolCall", "e1/1 dynamicToolCall", "e1/5 commandExecution"}
	if !slices.Equal(sink.items, want) {
		t.Fatalf("items = %v, want %v", sink.items, want)
	}
}

func TestNestedTodoEmitsPlanUpdate(t *testing.T) {
	t.Parallel()
	sink := &planSink{}
	tr := newPlanTracker(sink)
	tr.apply(1, event.ToolStarted{CallID: "e1/2", TurnID: "turn-1", Tool: "todo", Class: "read", Args: jsontext.Value(`{"items":[{"text":"read the test","status":"in_progress"}]}`)})
	tr.apply(2, event.ToolCompleted{CallID: "e1/2", OK: true})
	index := slices.Index(sink.methods, "turn/plan/updated")
	if index < 0 {
		t.Fatalf("notifications = %v, want turn/plan/updated", sink.methods)
	}
	plan, ok := sink.notes[index]().(rpc.TurnPlanUpdatedNotification)
	if !ok || len(plan.Plan) != 1 || plan.Plan[0].Status != rpc.StatusInProgress {
		t.Fatalf("plan notification = %#v, want one inProgress step", plan)
	}
}

func TestNestedTodoProjectsMaskedNormalizedResultsWhenArgumentsAreOmitted(t *testing.T) {
	t.Setenv("PLAN_PROBE_TOKEN", "plan-mask-value")
	pair := projectionClients(t)
	args := jsontext.Value(`{"items":[{"text":"` + strings.Repeat(" ", 300<<10) + `review plan-mask-value  ","status":"in_progress"},{"text":" verify ","status":"done"}]}`)
	call := tool.Call{ID: "run/1", Name: "todo", Args: args}
	result, err := todo.New().Run(t.Context(), call, tool.Env{})
	if err != nil {
		t.Fatal(err)
	}
	output, err := pair.thread.MaskBytes(result.Output)
	if err != nil {
		t.Fatal(err)
	}
	_, blob, err := pair.thread.StoreRaw(args)
	if err != nil {
		t.Fatal(err)
	}
	err = pair.thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn"},
		event.ToolStarted{TurnID: "turn", CallID: call.ID, Tool: call.Name, Class: "read", ArgsBlob: blob},
		event.ToolCompleted{CallID: call.ID, OK: result.OK, Output: string(output), Meta: result.Meta, Recovered: "none"},
		event.TurnCompleted{TurnID: "turn", Status: rpc.StatusCompleted},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range pair.arguments(t, rpc.KindDynamic) {
		if fields := handMap(t, string(raw)); len(fields) != 1 || fields["omitted"] == nil || strings.Contains(string(raw), "review") {
			t.Error("oversized todo input escaped generic argument suppression")
		}
	}
	pair.requireNormalizedPlan(t)
}

func (p projectionPair) requireNormalizedPlan(t *testing.T) {
	t.Helper()
	const method = "turn/plan/updated"
	notes := p.standard.collect()
	events := p.native.eventsUntil(methodTurnCompleted)
	i := slices.IndexFunc(notes, func(n message) bool { return n.Method == method })
	j := slices.IndexFunc(events, func(e rpc.Event) bool { return e.Method == method })
	if i < 0 || j < 0 {
		t.Fatalf("missing plan after successful todo: standard index %d, native index %d", i, j)
	}
	want := []rpc.TurnPlanStep{{Step: "review {{secret:PLAN_PROBE_TOKEN}}", Status: rpc.StatusInProgress}, {Step: "verify", Status: rpc.StatusCompleted}}
	for _, raw := range []jsontext.Value{notes[i].Params, events[j].Params} {
		var got rpc.TurnPlanUpdatedNotification
		mustUnmarshal(t, raw, &got)
		if got.ThreadID != p.thread.ID() || got.TurnID != "turn" || !slices.Equal(got.Plan, want) {
			t.Error("plan lost its turn, normalized text, masking, or status")
		}
	}
}

func TestTodoPlanWithUnreadableArgumentsRequiresSuccessfulMetadata(t *testing.T) {
	t.Parallel()
	for _, deferred := range []bool{false, true} {
		tr, sink := emissionTracker(t, func(*event.BlobRef) ([]byte, error) {
			return []byte(`{"items":[{"text":"unverified","status":"done"}]}`), os.ErrNotExist
		})
		tr.deferred = deferred
		tr.apply(1, event.TurnStarted{TurnID: "turn"})
		empty := jsontext.Value(`{"items":[]}`)
		seq := uint64(2)
		for _, done := range []event.ToolCompleted{
			{CallID: "lost", OK: true},
			{CallID: "failed", Meta: empty},
			{CallID: "clear", OK: true, Meta: empty},
		} {
			tr.apply(seq, event.ToolStarted{TurnID: "turn", CallID: done.CallID, Tool: "todo", Class: "read", ArgsBlob: blobRef("missing")})
			tr.apply(seq+1, done)
			seq += 2
		}
		const method = "turn/plan/updated"
		last := len(sink.out) - 1
		if slices.Contains(methodsOf(sink.out[:last]), method) {
			t.Error("unreadable arguments or failed result changed the plan")
		}
		requireEmission(t, sink.out[last], method, `{"threadId":"t1","turnId":"turn","plan":[]}`)
	}
}

func TestTodoPlanRequiresEveryMetadataStepOnBothTransports(t *testing.T) {
	t.Setenv("PLAN_PROBE_TOKEN", "plan-mask-value")
	pair := projectionClients(t)
	const proposal = `{"items":[{"text":"original","status":"done"}]}`
	blob, err := pair.thread.PutBlob([]byte(proposal))
	if err != nil {
		t.Fatal(err)
	}
	records := []event.Event{event.TurnStarted{TurnID: "turn"}}
	for i, meta := range []string{
		`{"items":[{"text":"first","status":"done"},{"text":"wrong","status":"completed"}]}`,
		`null`, `{}`, `{"items":null}`, `{"items":{}}`, `{"items":[null]}`, `{"items":[{}]}`,
		`{"items":[{"text":"incomplete"}]}`, `{"items":[{"status":"pending"}]}`,
		`{"items":[{"text":" \t\u2003","status":"pending"}]}`,
		`{"items":[{"text":null,"status":"done"}]}`, `{"items":[{"text":"bad","status":null}]}`,
		`{"items":[{"text":false,"status":"done"}]}`, `{"items":[{"text":"bad","status":1}]}`,
		"", `{"items":[{"text":"  check plan-mask-value  ","status":"pending"}]}`, `{"items":[]}`,
	} {
		id := "run/" + strconv.Itoa(i+1)
		records = append(records,
			event.ToolStarted{TurnID: "turn", CallID: id, Tool: "todo", Class: "read", ArgsBlob: &blob},
			event.ToolCompleted{CallID: id, OK: true, Meta: jsontext.Value(meta), Recovered: "none"},
		)
	}
	records = append(records, event.TurnCompleted{TurnID: "turn", Status: rpc.StatusCompleted})
	if err := pair.thread.Append(t.Context(), records...); err != nil {
		t.Fatal(err)
	}
	want := handMap(t, proposal)
	for _, raw := range pair.arguments(t, rpc.KindDynamic) {
		if !reflect.DeepEqual(handMap(t, string(raw)), want) {
			t.Error("malformed metadata replaced the completed todo's original arguments")
		}
	}
	pair.requirePlanSequence(t, [][]rpc.TurnPlanStep{
		{{Step: "original", Status: rpc.StatusCompleted}},
		{{Step: "check {{secret:PLAN_PROBE_TOKEN}}", Status: "pending"}},
		{},
	})
}

func (p projectionPair) requirePlanSequence(t *testing.T, want [][]rpc.TurnPlanStep) {
	t.Helper()
	const method = "turn/plan/updated"
	var standard, native [][]rpc.TurnPlanStep
	plan := func(raw jsontext.Value) []rpc.TurnPlanStep {
		var got rpc.TurnPlanUpdatedNotification
		mustUnmarshal(t, raw, &got)
		if got.ThreadID != p.thread.ID() || got.TurnID != "turn" {
			t.Error("plan update routed to the wrong turn")
		}
		return got.Plan
	}
	for _, note := range p.standard.collect() {
		if note.Method == method {
			standard = append(standard, plan(note.Params))
		}
	}
	for _, ev := range p.native.eventsUntil(methodTurnCompleted) {
		if ev.Method == method {
			native = append(native, plan(ev.Params))
		}
	}
	if !reflect.DeepEqual(standard, want) || !reflect.DeepEqual(native, want) {
		t.Errorf("expected just the legacy plan, normalized update and explicit clear; standard %v, native %v", standard, native)
	}
}

type nestedSink struct {
	starts    []rpc.Item
	completes []rpc.Item
	notes     []string
	children  []rpc.ChildSpawnedNotification
}

func (s *nestedSink) turn(string, rpc.Turn) {}

func (s *nestedSink) item(method, _ string, it *rpc.Item) {
	switch method {
	case methodItemStarted:
		s.starts = append(s.starts, *it)
	case methodItemCompleted:
		s.completes = append(s.completes, *it)
	}
}

func (s *nestedSink) notify(method string, build func() rpc.Encoder) {
	s.notes = append(s.notes, method)
	if method == "dalgona/thread/childSpawned" {
		if n, ok := build().(rpc.ChildSpawnedNotification); ok {
			s.children = append(s.children, n)
		}
	}
}

func startsOf(items []rpc.Item, callID string) []*rpc.Item {
	var found []*rpc.Item
	for i := range items {
		if items[i].ID == callID {
			found = append(found, &items[i])
		}
	}
	return found
}

func requireOnlyNestedStart(t *testing.T, started *rpc.Item) {
	t.Helper()
	if started.Tool != "task" || started.Type != rpc.KindDynamic || started.Status != rpc.StatusInProgress {
		t.Fatalf("nested start = %+v, want task dynamicToolCall inProgress", started)
	}
}

func requireNestedSpawn(t *testing.T, sink *nestedSink, tr *tracker) {
	t.Helper()
	if len(sink.children) != 1 || sink.children[0].ChildID != "child-1" {
		t.Fatalf("childSpawned notifications = %+v, want child-1", sink.children)
	}
	working := tr.items["run/1"]
	if working == nil || working.Tool != "task" || working.Status != rpc.StatusInProgress {
		t.Fatalf("child working item = %+v, want open task", working)
	}
	if tr.items["run"] == nil {
		t.Fatal("parent eval item closed before its child completed")
	}
}

func requireNestedCompletion(t *testing.T, sink *nestedSink) {
	t.Helper()
	done := startsOf(sink.completes, "run/1")
	if len(done) != 1 || done[0].Tool != "task" || done[0].Status != rpc.StatusCompleted || done[0].Output != "There are 5 files." {
		t.Fatalf("nested completion = %+v, want completed task with output", done)
	}
}

func requireDeclinedNestedResult(t *testing.T, sink *nestedSink) {
	t.Helper()
	if declined := startsOf(sink.starts, "run/2"); len(declined) != 0 {
		t.Fatalf("declined nested call started %+v", declined[0])
	}
	failed := startsOf(sink.completes, "run/2")
	if len(failed) != 1 || failed[0].Status != rpc.StatusFailed {
		t.Fatalf("declined nested result = %+v, want one failed completion", failed)
	}
}

func TestNestedApprovalOpensFullItemBeforeChildSpawn(t *testing.T) {
	t.Parallel()
	sink := &nestedSink{}
	tr := newTracker("t1", nil, func(string) string { return "" }, nil, slog.New(slog.DiscardHandler))
	tr.sink = sink
	tr.apply(1, event.TurnStarted{TurnID: "turn-1"})
	tr.apply(2, event.ToolStarted{CallID: "run", TurnID: "turn-1", Tool: "eval", Class: "script", Args: jsontext.Value(`{"code":"1"}`)})
	tr.apply(3, event.ApprovalRequested{RequestID: "req-1", CallID: "run/1", Class: "agent", Summary: "helper task: count files"})
	if thin := startsOf(sink.starts, "run/1"); len(thin) != 0 {
		t.Fatalf("approval without call metadata started %+v", thin[0])
	}
	tr.apply(4, event.ToolStarted{CallID: "run/1", TurnID: "turn-1", Tool: "task", Class: "agent", Args: jsontext.Value(`{"prompt":"helper task: count files"}`)})
	tr.apply(5, event.ChildSpawned{CallID: "run/1", ChildID: "child-1", Runner: "local"})
	started := startsOf(sink.starts, "run/1")
	if len(started) != 1 {
		t.Fatalf("nested call started %d times, want once", len(started))
	}
	requireOnlyNestedStart(t, started[0])
	requireNestedSpawn(t, sink, tr)
	tr.apply(6, event.ToolCompleted{CallID: "run/1", OK: true, Output: "There are 5 files."})
	requireNestedCompletion(t, sink)

	tr.apply(7, event.ApprovalRequested{RequestID: "req-2", CallID: "run/2", Class: "agent", Summary: "helper task"})
	tr.apply(8, event.ApprovalResolved{RequestID: "req-2", Decision: "decline", By: "mode:yolo"})
	tr.apply(9, event.ToolCompleted{CallID: "run/2", OK: false})
	requireDeclinedNestedResult(t, sink)
}
