package tui

import (
	"context"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type policyCaller struct {
	fakeCaller
	policy  string
	sandbox string
}

func (f *policyCaller) Call(ctx context.Context, method string, params, result any) error {
	if out, ok := result.(*rpc.ThreadResumeResponse); ok {
		f.calls = append(f.calls, callRecord{method: method, params: params})
		out.ApprovalPolicy = f.policy
		out.Sandbox.Type = f.sandbox
		out.Thread = rpc.Thread{ID: "t1", Name: "resumed"}
		return nil
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func bandItem(m model, id string) string {
	left, right := m.bandSegments()
	for _, segment := range append(left, right...) {
		if segment.id == id {
			return segment.text
		}
	}
	return ""
}

func TestNewThreadLeavesApprovalToConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, policy string }{
		{"", ""},
		{"ask", "untrusted"},
		{"auto", "on-request"},
		{"yolo", "never"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := newTestModel(caller, Options{Approval: tc.mode})
			m.startThread()()
			params, ok := caller.calls[0].params.(rpc.ThreadStartParams)
			if !ok || params.ApprovalPolicy != tc.policy {
				t.Fatalf("thread/start approvalPolicy = %q, want %q for mode %q", params.ApprovalPolicy, tc.policy, tc.mode)
			}
		})
	}
}

func TestNewThreadShowsServerApproval(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{ApprovalPolicy: "untrusted", Thread: rpc.Thread{ID: "t1"}}})
	if got := bandItem(m, "approval"); got != "?" {
		t.Fatalf("approval item = %q, want ? for the configured ask mode", got)
	}
}

func TestResumedThreadShowsServerApproval(t *testing.T) {
	t.Parallel()
	m := newTestModel(&policyCaller{policy: "never"}, Options{})
	m, _ = drive(t, m, m.resumeThread("t1")())
	if got := bandItem(m, "approval"); got != "!" {
		t.Fatalf("approval item = %q, want ! for the configured yolo mode", got)
	}
}

func TestResumedThreadShowsServerSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ option, server, want string }{
		{"workspace-write", "dangerFullAccess", "\u2298"},
		{"off", "workspaceWrite", "\u22a1"},
		{"off", "", "\u2298"},
	} {
		m := newTestModel(&policyCaller{sandbox: tc.server}, Options{Sandbox: tc.option})
		m, _ = drive(t, m, m.resumeThread("t1")())
		if got := bandItem(m, "sandbox"); got != tc.want {
			t.Fatalf("sandbox item = %q after a resume that reports %q over option %q, want %q", got, tc.server, tc.option, tc.want)
		}
	}
}
