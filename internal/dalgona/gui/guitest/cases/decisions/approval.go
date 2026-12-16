//go:build gui

package decisions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	commandMethod = "item/commandExecution/requestApproval"
	detailsMethod = "dalgona/request/details/read"
	workspace     = "/workspace/dalgona"
)

func hostPrompt(q rpc.ToolRequestUserInputQuestion) rpc.ToolRequestUserInputParams {
	return rpc.ToolRequestUserInputParams{ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: itemID, IsBlocking: true, Questions: []rpc.ToolRequestUserInputQuestion{q}}
}

func approvals() []cases.Case {
	command := rpc.CommandExecutionRequestApprovalParams{
		ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: itemID, StartedAtMs: guitest.BaseUnix * 1000,
		Command: "just  desktop-check-static && just desktop-build", Cwd: workspace, Reason: "Check the native desktop build.",
	}
	approve := card{
		component: 15, name: "command", method: commandMethod, title: "Run this command?", params: command,
		actions: []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"},
	}
	escalated := approve
	command.Escalated = true
	escalated.name, escalated.params = "escalated-command", command
	file := card{
		component: 15, name: "file-change", method: fileMethod, title: "Apply these changes?",
		actions: approve.actions, blocked: []string{"Accept", "Accept for thread"},
		params: rpc.FileChangeRequestApprovalParams{ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: itemID, StartedAtMs: guitest.BaseUnix * 1000, Reason: "Adjust the chrome highlight."},
	}
	trust := card{
		component: 15, name: "workspace-trust", method: commandMethod, title: "Trust this workspace?",
		actions: []string{"Trust workspace", "Decline", "Not now"}, params: rpc.CommandExecutionRequestApprovalParams{
			ThreadID: guitest.ThreadID, TurnID: turnID, StartedAtMs: guitest.BaseUnix * 1000, Cwd: workspace,
			Command: "docs: docs-mcp --stdio DOCS_PATH=<redacted>", Reason: "Start this workspace's documentation server?",
		},
	}
	permission := card{
		component: 15, name: "workspace-permission", method: "dalgona/workspace/requestPermission", title: "Allow workspace access?",
		actions: []string{"Allow once", "Decline"}, params: map[string]any{
			"threadId": guitest.ThreadID, "runnerId": "local", "bindingRevision": "binding-1", "root": workspace,
			"rights": []string{"read", "terminal"}, "reason": "Browse the workspace and open a terminal.",
		},
	}
	sandbox := card{
		component: 15, name: "sandbox-choice", method: questionMethod, title: "Run commands without a sandbox?",
		actions: []string{"Accept", "Dangerously accept", "Cancel"}, params: hostPrompt(rpc.ToolRequestUserInputQuestion{
			ID: "q1", Kind: "sandbox_choice", Header: "Sandbox", Question: "The runner has no sandbox. How should commands run?",
			Options: []rpc.ToolRequestUserInputOption{
				{ID: "dangerously_accept", Label: "Dangerously accept", Description: "Use the thread approval policy."},
				{ID: "accept", Label: "Accept", Description: "Ask before every command."},
			},
		}),
	}
	root := card{
		component: 15, name: "directory-grant", method: questionMethod, title: "Allow access to this directory?",
		actions: []string{"Allow once", "Allow for thread", "Deny", "Cancel"}, params: hostPrompt(rpc.ToolRequestUserInputQuestion{
			ID: "q1", Kind: "sandbox_root_grant", Header: "Directory", Question: "Allow writing to /workspace/reports?",
			Options: []rpc.ToolRequestUserInputOption{
				{ID: "deny", Label: "Deny", Description: "Reject this write."},
				{ID: "grant_thread", Label: "Allow for thread", Description: "Add the reports directory for this thread."},
				{ID: "grant_once", Label: "Allow once", Description: "Permit only this write."},
			},
		}),
	}
	return []cases.Case{
		approve.scene("arrival", nil), escalated.scene("arrival", nil),
		approve.scene("declined", shortcut("N", `{"decision":"decline"}`)),
		details(approve, "loading"), details(approve, "digest-mismatch"),
		details(approve, "retried"),
		file.scene("awaiting-patch", nil), file.scene("patch-arrived", patchArrived),
		file.scene("cancelled", shortcut(key.NameEscape, `{"decision":"cancel"}`)),
		trust.scene("arrival", nil), trust.scene("not-now", shortcut(key.NameEscape, `{"decision":"cancel"}`)),
		permission.scene("arrival", nil), permission.scene("declined", shortcut(key.NameEscape, `{"decision":"decline"}`)),
		sandbox.scene("arrival", nil), sandbox.scene("cancelled", shortcut(key.NameEscape, `{"answers":{}}`)),
		root.scene("arrival", nil), root.scene("denied", denyDirectory),
	}
}

func shortcut(name key.Name, reply string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		require(t, r.Key(name, 0))
		sent(t, r, reply)
	}
}

func denyDirectory(t *testing.T, r *guitest.Rig) {
	r.Access.Request(t, r.Access.Find(t, "Deny", platform.RoleButton), platform.ActionActivate)
	sent(t, r, `{"answers":{"q1":{"answers":["deny"]}}}`)
}

func patchArrived(t *testing.T, r *guitest.Rig) {
	const path = "internal/dalgona/gui/chrome/surface.go"
	const diff = "--- a/" + path + "\n+++ b/" + path + "\n@@ -124 +124 @@\n-return 0\n+return height - 1\n"
	changes := []rpc.FileChange{{Path: path, Kind: rpc.KindUpdate, Diff: diff, Additions: 1, Deletions: 1}}
	require(t, r.Fixture.Notify("item/fileChange/patchUpdated", map[string]any{
		"threadId": guitest.ThreadID, "turnId": turnID, "itemId": itemID, "changes": changes,
	}))
	require(t, r.Until("verified patch attached to file approval", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && hasPatch(v, changes[0])
	}))
	if r.Access.Find(t, "Accept", platform.RoleButton).Disabled || r.Access.Find(t, "Accept for thread", platform.RoleButton).Disabled || !r.HasLabel(path) {
		t.Fatal("patch did not reveal the approved file and both grant choices")
	}
	unanswered(t, r)
}

func hasPatch(v *state.ThreadView, change rpc.FileChange) bool {
	for _, turn := range v.Turns {
		if turn.ID != turnID {
			continue
		}
		for _, item := range turn.Items {
			if item.Key.Item == itemID && len(item.Changes) == 1 && item.Changes[0].Path == change.Path && item.Changes[0].Diff == change.Diff {
				return true
			}
		}
	}
	return false
}

func checkDetailsRead(raw jsontext.Value) error {
	var args struct {
		RequestID string `json:"requestId"`
		Offset    string `json:"offset"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	if args.RequestID != requestID || args.Offset != "0" {
		return fmt.Errorf("unexpected details read: %s", raw)
	}
	return nil
}

func (c card) detailSource(step string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if err := c.history(f); err != nil {
			return err
		}
		corrupt := true
		f.Handlers[detailsMethod] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			if err := checkDetailsRead(raw); err != nil {
				return nil, err
			}
			if step == "loading" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			body := f.Contents[requestID]
			sum := sha256.Sum256(body)
			total := rpc.FormatDecimal(uint64(len(body)))
			if corrupt {
				body = bytes.Replace(body, []byte("desktop"), []byte("monitor"), 1)
				corrupt = false
			}
			return rpc.ContentChunk{
				Offset: "0", Next: total, Total: total, Digest: hex.EncodeToString(sum[:]),
				DataBase64: base64.StdEncoding.EncodeToString(body),
			}, nil
		}
		return nil
	}
}

func (c card) unverifiedDetails(t *testing.T, r *guitest.Rig, step string) state.RequestView {
	t.Helper()
	require(t, r.Fixture.Request(requestID, c.method, c.params))
	req := waitFor(t, r, step, func(q state.RequestView) bool {
		return q.Loading == (step == "loading") && (q.Err != nil) == (step != "loading")
	})
	if req.Method != c.method || req.Actionable || req.Params != nil {
		t.Fatalf("unverified details escaped the gate: %+v", req)
	}
	if req.Err != nil && req.Err.Error() != "referenced content does not match its summary" {
		t.Fatalf("wrong details failure: %v", req.Err)
	}
	unanswered(t, r)
	return req
}

func details(c card, step string) cases.Case {
	c.blocked = c.actions
	sc := guitest.Scene{Setup: c.detailSource(step)}
	return cases.Case{Component: 15, Route: "approval", State: "details", Step: step, Scene: sc, Exercise: func(t *testing.T, r *guitest.Rig) {
		req := c.unverifiedDetails(t, r, step)
		target := c.stage(t, r)
		if step != "loading" {
			retry := r.Access.Find(t, "Retry", platform.RoleButton)
			if retry.Disabled || retry.Bounds.Empty() {
				t.Fatalf("digest mismatch did not expose a retry: %+v, %v", retry, req.Err)
			}
			if step == "retried" {
				r.Access.Request(t, retry, platform.ActionActivate)
				waitFor(t, r, "verified retry", func(q state.RequestView) bool {
					return q.Actionable && q.Err == nil && bytes.Equal(q.Params, r.Fixture.Contents[requestID])
				})
				ready := c
				ready.blocked = nil
				ready.inspect(t, r)
				unanswered(t, r)
			}
		}
		c.finish(t, r, target, step)
	}}
}
