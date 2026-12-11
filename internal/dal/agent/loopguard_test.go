package agent

import (
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLoopGuardDeclinesInterleavedRepeats(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.write("a", "x\n")
	h.write("b", "y\n")
	for i := range 4 {
		h.model.push(calls(
			call{id: fmt.Sprintf("a%d", i+1), name: "read", args: `{"path":"a"}`},
			call{id: fmt.Sprintf("b%d", i+1), name: "read", args: `{"path":"b"}`},
		))
	}
	h.model.push(calls(call{id: "a5", name: "read", args: `{"path":"a"}`}))
	h.model.push(text("stopping"))
	thread := h.start()
	h.submit(thread, "loop")
	h.waitIdle(thread)
	checkInterleavedGuard(t, h, thread)
}

func checkInterleavedGuard(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"a1", "b1", "a2", "b2", "a3", "b3", "a4", "b4"} {
		if !outputs[id].OK {
			t.Fatalf("%s = %+v", id, outputs[id])
		}
	}
	if fifth := outputs["a5"]; fifth.OK || fifth.Output != loopGuardMessage {
		t.Fatalf("fifth interleaved a-call ran; four earlier a-starts exist: %+v", fifth)
	}
}

func TestLoopGuardAllowsRetestAfterEdit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "v1\n")
	h.model.push(
		calls(call{id: "e1", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"a.txt","old":"v1","new":"v2"}]}`}),
		calls(call{id: "e2", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "e3", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "e4", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "e5", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "e6", name: "exec", args: `{"command":"echo hi"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "retest")
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5"} {
		if !outputs[id].OK {
			t.Fatalf("%s declined: %+v", id, outputs[id])
		}
	}
	if sixth := outputs["e6"]; sixth.OK || sixth.Output != loopGuardMessage {
		t.Fatalf("sixth exec after edit ran: %+v", sixth)
	}
}

func TestLoopGuardSuccessExecResets(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a", "x\n")
	for i := range 4 {
		h.model.push(calls(call{id: fmt.Sprintf("r%d", i+1), name: "read", args: `{"path":"a"}`}))
	}
	h.model.push(
		calls(call{id: "e1", name: "exec", args: `{"command":"echo hi"}`}),
		calls(call{id: "r5", name: "read", args: `{"path":"a"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "exec resets guard")
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	if !outputs["e1"].OK {
		t.Fatalf("exec failed: %+v", outputs["e1"])
	}
	if !outputs["r5"].OK {
		t.Fatalf("successful exec did not reset the loop guard: %+v", outputs["r5"])
	}
}

func TestLoopGuardFailedPatchDoesNotReset(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a", "x\n")
	for i := range 4 {
		h.model.push(calls(call{id: fmt.Sprintf("r%d", i+1), name: "read", args: `{"path":"a"}`}))
	}
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"a","old":"missing","new":"y"}]}`}),
		calls(call{id: "r5", name: "read", args: `{"path":"a"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "failed patch keeps guard")
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	if outputs["p1"].OK {
		t.Fatalf("patch unexpectedly succeeded: %+v", outputs["p1"])
	}
	if fifth := outputs["r5"]; fifth.OK || fifth.Output != loopGuardMessage {
		t.Fatalf("failed patch reset the loop guard: %+v", fifth)
	}
}

func TestLoopGuardAllowsRepeatedBackgroundExecPolls(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		calls(call{id: "start", name: "exec", args: `{"command":"sleep 30","background":true,"job_id":"poll-me","lease_ms":60000}`}),
		calls(call{id: "p1", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "p2", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "p3", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "p4", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "p5", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "p6", name: "exec", args: `{"action":"poll","job_id":"poll-me"}`}),
		calls(call{id: "stop", name: "exec", args: `{"action":"stop","job_id":"poll-me"}`}),
		calls(call{id: "s1", name: "exec", args: `{"command":"echo same"}`}),
		calls(call{id: "s2", name: "exec", args: `{"command":"echo same"}`}),
		calls(call{id: "s3", name: "exec", args: `{"command":"echo same"}`}),
		calls(call{id: "s4", name: "exec", args: `{"command":"echo same"}`}),
		calls(call{id: "s5", name: "exec", args: `{"command":"echo same"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "poll bg then repeat exec")
	h.waitIdle(thread)

	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"start", "p1", "p2", "p3", "p4", "p5", "p6", "stop", "s1", "s2", "s3", "s4"} {
		if !outputs[id].OK {
			t.Fatalf("%s failed: %+v", id, outputs[id])
		}
	}
	if fifth := outputs["s5"]; fifth.OK || fifth.Output != loopGuardMessage {
		t.Fatalf("fifth identical non-poll exec was not blocked: %+v", fifth)
	}
}
