package agent

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
)

func TestExportContextFreeformMasksTextAndPreservesArgumentTypes(t *testing.T) {
	t.Parallel()
	const marker = "violet-patch-57291"
	const input = `*** Begin Patch
*** Add File: ` + marker + `.txt
+key="` + marker + `"
+path="C:\temp\new"
*** End Patch
`
	const object = `{"path": "` + marker + `.txt", "limit": 2}`
	h := newHarness(t, withCatalog(t), withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{patch.New("apply_patch")}
	})
	h.model.push(
		customCall("p1", "apply_patch", input),
		calls(call{id: "r1", name: "read", args: object}),
		customCall("p2", "apply_patch", object),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "add and inspect the file")
	h.waitIdle(thread)
	if !strings.Contains(h.journalBytes(thread.ID()), marker) {
		t.Fatal("secret was not journaled before registration")
	}
	if err := h.cfg.Auth.SetAPIKey("stub", marker); err != nil {
		t.Fatal(err)
	}
	content, _, err := thread.ExportContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(content, []byte(marker)) {
		t.Fatal("export leaked the later-registered secret")
	}
	got := decodeContextExportCalls(t, content)
	const mask = "{{secret:auth:stub}}"
	want := map[string]contextExportCall{
		"p1": {ID: "p1", Name: "apply_patch", Freeform: true, Args: strings.ReplaceAll(input, marker, mask)},
		"r1": {ID: "r1", Name: "read", Freeform: false, Args: map[string]any{"path": mask + ".txt", "limit": float64(2)}},
		"p2": {ID: "p2", Name: "apply_patch", Freeform: true, Args: strings.ReplaceAll(object, marker, mask)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("exported tool calls = %#v, want %#v", got, want)
	}
}

type contextExportCall struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Freeform bool   `json:"freeform"`
	Args     any    `json:"args"`
}

func decodeContextExportCalls(t *testing.T, content []byte) map[string]contextExportCall {
	t.Helper()
	var exported struct {
		Messages []struct {
			ToolCalls []contextExportCall `json:"toolCalls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(content, &exported); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]contextExportCall, 3)
	for _, message := range exported.Messages {
		for _, c := range message.ToolCalls {
			if _, exists := got[c.ID]; exists {
				t.Fatalf("duplicate exported call %q", c.ID)
			}
			got[c.ID] = c
		}
	}
	return got
}
