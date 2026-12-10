package agent

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/webfetch"
)

func TestStagnationCircuitBreakerTripsOnThreeIdenticalFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		calls(call{id: "e1", name: "exec", args: `{"command":"echo same-boom && exit 1"}`}),
		calls(call{id: "e2", name: "exec", args: `{"command":"echo same-boom && exit 2"}`}),
		calls(call{id: "e3", name: "exec", args: `{"command":"echo same-boom && exit 3"}`}),
		calls(call{id: "e4", name: "exec", args: `{"command":"echo same-boom && exit 4"}`}),
		text("changing approach"),
	)
	thread := h.start()
	h.submit(thread, "retry broken command")
	h.waitIdle(thread)

	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"e1", "e2", "e3"} {
		if outputs[id].OK || !strings.Contains(outputs[id].Output, "same-boom") {
			t.Fatalf("%s = %+v, want failing same-boom", id, outputs[id])
		}
	}
	if fourth := outputs["e4"]; fourth.OK || fourth.Output != stagnationMessage {
		t.Fatalf("e4 = %+v, want stagnation circuit breaker", fourth)
	}
}

func TestStandaloneDalLoadsSkillsTemplatesAndOffersWebSearch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Product = config.ProductDal
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dal", "skills", "triage", "SKILL.md"), "---\nname: triage\ndescription: Triage bugs\n---\nSteps.\n")
	mustWriteDisk(t, filepath.Join(h.home, "prompts", "fix.md"), "Fix $ARGUMENTS")

	thread := h.start()
	h.submit(thread, "hi")
	h.waitIdle(thread)

	req := h.model.request(0)
	tools := requestToolNames(req)
	if !slices.Contains(tools, webfetch.SearchName) || !slices.Contains(tools, recallBlockToolName) || !slices.Contains(tools, threadSearchToolName) {
		t.Fatalf("dal tools = %v, want websearch, recall_block, thread_search", tools)
	}
	if inst, _ := req["instructions"].(string); !strings.Contains(inst, "triage: Triage bugs") {
		t.Fatalf("dal instructions missing standalone skill: %q", inst)
	}
	templates, err := h.host.PromptTemplates(h.cwd)
	if err != nil || len(templates) != 1 || templates[0].Name != "fix" {
		t.Fatalf("PromptTemplates = (%+v, %v)", templates, err)
	}
}

func TestDalgonaAutoLoadsProjectMemoryMD(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "always check invariants")
	thread := h.start()
	h.submit(thread, "hi")
	h.waitIdle(thread)
	if inst, _ := h.model.request(0)["instructions"].(string); !strings.Contains(inst, "always check invariants") {
		t.Fatalf("instructions missing project MEMORY.md: %q", inst)
	}
}

func TestThreadCloseStopsBackgroundExecJobs(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		calls(call{id: "bg-close", name: "exec", args: `{"command":"sleep 30","background":true,"job_id":"close-me","lease_ms":60000}`}),
		text("started"),
	)
	thread := h.start()
	h.submit(thread, "start bg")
	h.waitIdle(thread)

	execTool := thread.currentTools().byName["exec"]
	if execTool == nil {
		t.Fatal("missing exec tool")
	}
	if err := thread.Close(); err != nil {
		t.Fatalf("thread.Close: %v", err)
	}
	res, err := execTool.Run(t.Context(), tool.Call{ID: "after-close", Args: jsontext.Value(`{"action":"list"}`)}, tool.Env{Runner: thread.runner})
	if err != nil {
		t.Fatalf("list after close: %v", err)
	}
	if !strings.Contains(string(res.Output), "no active background jobs") {
		t.Fatalf("list after close = %q, want no active background jobs", res.Output)
	}
}

func mustWriteDisk(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
