//go:build gui

package shell

import (
	json "encoding/json/v2"
	"os"
	"testing"

	"github.com/gosuda/dalgona/internal/uilanguage"
)

func TestItemTagCoversWireStatusesWithoutLeakingIdentifiers(t *testing.T) {
	want := map[string]uilanguage.State{
		"active": uilanguage.Working, "inProgress": uilanguage.Working, "completed": uilanguage.Done, "failed": uilanguage.Failed,
		"declined": uilanguage.Declined, "interrupted": uilanguage.Stopped, "timedOut": uilanguage.TimedOut,
		"awaitingApproval": uilanguage.Waiting, "waitingOnRequest": uilanguage.Waiting, "idle": uilanguage.Ready,
		"notLoaded": uilanguage.Ready, "systemError": uilanguage.Failed, "disconnected": uilanguage.Offline,
	}
	data, err := os.ReadFile("../../../dal/rpc/testdata/codex-schema/codex_app_server_protocol.v2.schemas.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Definitions map[string]struct {
			Enum []string `json:"enum"`
		} `json:"definitions"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CommandExecutionStatus", "PatchApplyStatus", "McpToolCallStatus", "DynamicToolCallStatus", "CollabAgentToolCallStatus"} {
		values := schema.Definitions[name].Enum
		if len(values) == 0 {
			t.Fatalf("missing item statuses for %s", name)
		}
		for _, status := range values {
			if _, ok := want[status]; !ok {
				t.Errorf("%s has no specified word for %q", name, status)
			}
		}
	}
	for status, word := range want {
		if got := ItemTag(status); got.Word != word {
			t.Errorf("%q rendered as %q, want %q", status, got.Name(), word.Label().Word)
		}
	}
}
