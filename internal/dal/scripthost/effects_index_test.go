package scripthost

import (
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func indexTestRecords(filler int) []event.Seqd {
	records := []event.Seqd{{Seq: 1, Event: event.ScriptStarted{RunID: "r"}}}
	seq := uint64(2)
	for i := range filler {
		records = append(records, event.Seqd{Seq: seq, Event: event.ToolStarted{CallID: fmt.Sprintf("other/%d", i)}})
		seq++
	}
	records = append(records,
		event.Seqd{Seq: seq, Event: event.ScriptEffect{RunID: "r", N: 1, Op: "time"}},
		event.Seqd{Seq: seq + 1, Event: event.ToolStarted{CallID: "r/2", Tool: "read"}},
		event.Seqd{Seq: seq + 2, Event: event.ToolCompleted{CallID: "r/2", OK: true, Output: "data"}},
	)
	return records
}

func TestEffectCacheIndexesOnlyNewSuffix(t *testing.T) {
	base := []event.Seqd{
		{Seq: 1, Event: event.TurnStarted{TurnID: "t1"}},
		{Seq: 2, Event: event.ScriptStarted{RunID: "r"}},
		{Seq: 3, Event: event.ToolStarted{CallID: "r/1", Tool: "read"}},
	}
	cached := newEffectCache()
	first := cached.trace(base, "r", 1)
	if first.started == nil || first.started.Tool != "read" || first.completed != nil {
		t.Fatalf("initial trace = %+v, want started read without completion", first)
	}
	grown := append([]event.Seqd(nil), base...)
	grown[2] = event.Seqd{Seq: 3, Event: event.ToolStarted{CallID: "r/1", Tool: "mutated"}}
	grown = append(grown, event.Seqd{Seq: 4, Event: event.ToolCompleted{CallID: "r/1", OK: true, Output: "fresh"}})
	second := cached.trace(grown, "r", 1)
	if second.started == nil || second.started.Tool != "read" {
		t.Fatalf("cache rescanned prefix: started = %+v, want original read", second.started)
	}
	if second.completed == nil || second.completed.Output != "fresh" {
		t.Fatalf("cache missed appended suffix: completed = %+v, want fresh", second.completed)
	}
	grown = append(grown, event.Seqd{Seq: 5, Event: event.TurnStarted{TurnID: "t2"}})
	if _, ok := cached.start(grown, "r"); ok {
		t.Fatal("cache kept prior-turn script start across new turn")
	}
}

func BenchmarkTraceFullScan(b *testing.B) {
	records := indexTestRecords(2000)
	b.ResetTimer()
	for b.Loop() {
		trace := traceEffect(records, "r", 2)
		if trace.started == nil || trace.completed == nil {
			b.Fatalf("missing trace %+v", trace)
		}
	}
}

func BenchmarkTraceCachedIndex(b *testing.B) {
	records := indexTestRecords(2000)
	cached := newEffectCache()
	cached.trace(records, "r", 2)
	b.ResetTimer()
	for b.Loop() {
		trace := cached.trace(records, "r", 2)
		if trace.started == nil || trace.completed == nil {
			b.Fatalf("missing trace %+v", trace)
		}
	}
}

func traceEffect(records []event.Seqd, run string, n int) effectTrace {
	id := callID(run, n)
	index := effectIndex(n)
	var trace effectTrace
	for _, item := range scopedRecords(records) {
		switch value := item.Event.(type) {
		case event.ScriptEffect:
			if value.RunID == run && value.N == index {
				trace.effect = &value
			}
		case event.ToolStarted:
			if value.CallID == id {
				trace.started = &value
			}
		case event.ToolCompleted:
			if value.CallID == id {
				trace.completed = &value
			}
		}
	}
	return trace
}
