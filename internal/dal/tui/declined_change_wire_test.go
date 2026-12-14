package tui

import (
	json "encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeclinedEditWireShowsEveryTargetAndReason(t *testing.T) {
	t.Parallel()
	const raw = `{"type":"fileChange","id":"p","changes":[],"status":"declined","arguments":{"paths":["notes.md","next.md"]},"aggregatedOutput":"declined by decider judge: outside scope"}`
	var item rpc.Item
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	m := newTestModel(nil, Options{})
	m.screen.width = 80
	live := liveItem{Item: rpc.Item{Type: rpc.KindFileChange, ID: "p"}}
	assertContains(t, stripANSI(settledText(&m, live.settle(item))), "Declined notes.md: declined by decider judge: outside scope", "Declined next.md: declined by decider judge: outside scope")
}
