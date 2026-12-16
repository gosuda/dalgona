package tui

import (
	json "encoding/json/v2"
	"strings"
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
	var live liveItem
	live.Type, live.ID = rpc.KindFileChange, "p"
	item = live.settle(item)
	m := newTestModel(nil, Options{})
	m.screen.width = 80
	const reason = "declined by decider judge: outside scope"
	folded := strings.TrimSpace(stripANSI(settledText(&m, item)))
	assertContains(t, folded, "Declined", "2 files", "notes.md", reason)
	if strings.Contains(folded, "\n") || strings.Contains(folded, "next.md") {
		t.Errorf("expected one folded row with only the first target, got %q", folded)
	}
	full := wrappedText(settledEntry(t, item, verbosityMedium))
	assertContains(t, full, "Declined notes.md: "+reason, "Declined next.md: "+reason)
}
